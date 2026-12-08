package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// StarTarget is one catalogue entry to look up on GitHub.
type StarTarget struct {
	ID      string
	RepoURL string // https://github.com/<owner>/<repo>
}

// ghRepo is a parsed target: the entry id plus its GitHub owner/repo.
type ghRepo struct{ id, owner, repo string }

// RepoFromURL extracts the owner and repository from a GitHub URL. It accepts
// a trailing path, a .git suffix and a trailing slash; it returns ok = false
// for any non-github.com URL or one without both segments.
func RepoFromURL(raw string) (owner, repo string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], strings.TrimSuffix(parts[1], ".git"), true
}

// starClient builds an HTTP client pinned to the SSRF guard (api.github.com
// is public, so the guard admits it) with the GitHub headers set per request.
func starClient(g *netguard.Guard) *http.Client {
	return &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 25 * time.Second}
}

func starHeaders(req *http.Request, token string) {
	req.Header.Set("User-Agent", "Exorails-Catalog/1")
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
}

// FetchStars resolves the star counts of the targets. With a token it batches
// through the GraphQL API (up to 100 per request); without one it falls back
// to the REST API one repo at a time and stops the batch on a rate limit.
//
// The returned map holds one entry per target that was resolved: a non-nil
// pointer is the star count, a nil pointer means the repository no longer
// exists (so the caller stamps it and stops retrying). A target that was not
// reached (rate limit, or an unparseable URL) is absent from the map. The
// bool reports whether a GitHub rate limit was hit.
func FetchStars(ctx context.Context, g *netguard.Guard, token string, targets []StarTarget) (map[string]*int, bool) {
	out := make(map[string]*int, len(targets))
	// Keep only targets with a parseable github.com repo.
	var repos []ghRepo
	for _, t := range targets {
		owner, repo, ok := RepoFromURL(t.RepoURL)
		if !ok {
			continue
		}
		repos = append(repos, ghRepo{t.ID, owner, repo})
	}
	if len(repos) == 0 {
		return out, false
	}
	c := starClient(g)
	if token != "" {
		rateLimited := false
		for i := 0; i < len(repos); i += 100 {
			end := i + 100
			if end > len(repos) {
				end = len(repos)
			}
			counts, limited, err := graphqlStars(ctx, c, token, repos[i:end])
			if limited {
				rateLimited = true
				break
			}
			if err != nil {
				break
			}
			for _, p := range repos[i:end] {
				out[p.id] = counts[p.id] // present (value or nil for a missing repo)
			}
		}
		return out, rateLimited
	}
	// Unauthenticated REST: one repo at a time, stop on a rate limit.
	for _, p := range repos {
		stars, status := restStars(ctx, c, p.owner, p.repo)
		if status == http.StatusForbidden || status == http.StatusTooManyRequests {
			return out, true
		}
		if status == http.StatusNotFound {
			out[p.id] = nil
			continue
		}
		if status == http.StatusOK {
			out[p.id] = stars
		}
		// Any other transient status leaves the target unresolved (retried).
	}
	return out, false
}

// graphqlStars fetches up to 100 repositories in one request. It returns a map
// (nil pointer = repository missing), whether a rate limit was hit, and any
// hard error.
func graphqlStars(ctx context.Context, c *http.Client, token string, repos []ghRepo) (map[string]*int, bool, error) {
	// Build aliased query: r0: repository(owner:"o", name:"n"){ stargazerCount }
	alias := make(map[string]string, len(repos)) // aliasName -> entry id
	var b strings.Builder
	b.WriteString("query {")
	for i, p := range repos {
		a := "r" + strconv.Itoa(i)
		alias[a] = p.id
		ownerJSON, _ := json.Marshal(p.owner)
		nameJSON, _ := json.Marshal(p.repo)
		fmt.Fprintf(&b, " %s: repository(owner: %s, name: %s){ stargazerCount }", a, ownerJSON, nameJSON)
	}
	b.WriteString(" }")
	body, _ := json.Marshal(map[string]string{"query": b.String()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/graphql", strings.NewReader(string(body)))
	if err != nil {
		return nil, false, err
	}
	starHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests {
		return nil, true, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("graphql: %d", res.StatusCode)
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	var parsed struct {
		Data map[string]*struct {
			StargazerCount int `json:"stargazerCount"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false, err
	}
	out := make(map[string]*int, len(repos))
	for a, id := range alias {
		node, ok := parsed.Data[a]
		if !ok || node == nil {
			out[id] = nil // repository not found / not accessible
			continue
		}
		n := node.StargazerCount
		out[id] = &n
	}
	return out, false, nil
}

// restStars fetches one repository's star count over the REST API.
func restStars(ctx context.Context, c *http.Client, owner, repo string) (*int, int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repo), nil)
	if err != nil {
		return nil, 0
	}
	starHeaders(req, "")
	res, err := c.Do(req)
	if err != nil {
		return nil, 0
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, res.StatusCode
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		StargazersCount int `json:"stargazers_count"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, 0
	}
	n := out.StargazersCount
	return &n, http.StatusOK
}
