package skills

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// Found is one SKILL.md located on GitHub. Stars is nil when the source
// that found it does not carry a count (code search does not): the star
// job fills it in.
type Found struct {
	Owner   string
	Repo    string
	Path    string
	RepoURL string
	Stars   *int
}

// Seeds are repositories always walked: the ecosystem's own collections.
var Seeds = []string{"vercel-labs/agent-skills", "anthropics/skills", "vercel-labs/skills"}

// Topics searched for repositories carrying skills.
var Topics = []string{"agent-skills", "claude-skills", "agent-skill", "skills-sh"}

// RateLimited is returned when GitHub asked us to stop for now.
var RateLimited = errors.New("github: rate limited")

type client struct {
	http  *http.Client
	token string
}

func newClient(g *netguard.Guard, token string) *client {
	return &client{http: &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 25 * time.Second}, token: token}
}

func (c *client) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Exorails-Skills/1")
	req.Header.Set("Accept", "application/vnd.github+json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	switch {
	case res.StatusCode == 403 || res.StatusCode == 429:
		if res.Header.Get("X-RateLimit-Remaining") == "0" || res.StatusCode == 429 {
			return RateLimited
		}
		return fmt.Errorf("github: %d", res.StatusCode)
	case res.StatusCode >= 300:
		return fmt.Errorf("github: %d", res.StatusCode)
	}
	return json.Unmarshal(body, out)
}

// Discover lists SKILL.md files: the seed repositories and the ones found
// under the topics first, walking each tree once — those are the known
// collections, sorted by stars — then, with a token, code search, which
// reaches repositories carrying no topic. It stops at max files or at the
// first rate limit and returns what it has.
func Discover(ctx context.Context, g *netguard.Guard, token string, max int) ([]Found, error) {
	c := newClient(g, token)
	var out []Found
	seen := map[string]bool{}
	add := func(f Found) bool {
		key := f.Owner + "/" + f.Repo + "/" + f.Path
		if seen[key] {
			return len(out) < max
		}
		seen[key] = true
		out = append(out, f)
		return len(out) < max
	}

	type repo struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Stars         int    `json:"stargazers_count"`
		HTMLURL       string `json:"html_url"`
		Fork          bool   `json:"fork"`
	}
	repos := map[string]repo{}
	for _, s := range Seeds {
		var r repo
		if err := c.get(ctx, "https://api.github.com/repos/"+s, &r); err != nil {
			if errors.Is(err, RateLimited) {
				return out, err
			}
			continue
		}
		repos[r.FullName] = r
	}
	for _, topic := range Topics {
		var page struct {
			Items []repo `json:"items"`
		}
		q := url.QueryEscape("topic:" + topic)
		if err := c.get(ctx, "https://api.github.com/search/repositories?q="+q+"&sort=stars&order=desc&per_page=100", &page); err != nil {
			if errors.Is(err, RateLimited) {
				return out, err
			}
			continue
		}
		for _, r := range page.Items {
			if !r.Fork {
				repos[r.FullName] = r
			}
		}
	}

	// Walk each repository tree once, the most starred first, so a run cut
	// short by the cap still carries the collections people use.
	ordered := make([]repo, 0, len(repos))
	for _, r := range repos {
		ordered = append(ordered, r)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Stars > ordered[j].Stars })
	for _, r := range ordered {
		branch := r.DefaultBranch
		if branch == "" {
			branch = "main"
		}
		var tree struct {
			Tree []struct {
				Path string `json:"path"`
				Type string `json:"type"`
			} `json:"tree"`
		}
		if err := c.get(ctx, fmt.Sprintf("https://api.github.com/repos/%s/git/trees/%s?recursive=1", r.FullName, url.PathEscape(branch)), &tree); err != nil {
			if errors.Is(err, RateLimited) {
				return out, err
			}
			continue
		}
		owner, name, _ := strings.Cut(r.FullName, "/")
		for _, t := range tree.Tree {
			if t.Type != "blob" || !plausiblePath(t.Path) {
				continue
			}
			stars := r.Stars
			if !add(Found{Owner: owner, Repo: name, Path: t.Path, RepoURL: r.HTMLURL, Stars: &stars}) {
				return shallowFirst(out), nil
			}
		}
	}
	// Code search, with a token: the files themselves, whatever repository.
	if token != "" {
		for pageNo := 1; pageNo <= 10; pageNo++ {
			var page struct {
				Items []struct {
					Path string `json:"path"`
					Repo repo   `json:"repository"`
				} `json:"items"`
			}
			q := url.QueryEscape("filename:SKILL.md")
			if err := c.get(ctx, fmt.Sprintf("https://api.github.com/search/code?q=%s&per_page=100&page=%d", q, pageNo), &page); err != nil {
				if errors.Is(err, RateLimited) {
					return out, err
				}
				break
			}
			if len(page.Items) == 0 {
				break
			}
			for _, it := range page.Items {
				if !plausiblePath(it.Path) {
					continue
				}
				owner, name, _ := strings.Cut(it.Repo.FullName, "/")
				if !add(Found{Owner: owner, Repo: name, Path: it.Path, RepoURL: it.Repo.HTMLURL}) {
					return shallowFirst(out), nil
				}
			}
		}
	}

	return shallowFirst(out), nil
}

// shallowFirst orders the files of a repository by depth, so when the same
// skill sits at two paths the canonical one is read first and the copy is
// refused by the catalogue's uniqueness on (repository, name).
func shallowFirst(list []Found) []Found {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].RepoURL != list[j].RepoURL {
			return list[i].RepoURL < list[j].RepoURL
		}
		di, dj := strings.Count(list[i].Path, "/"), strings.Count(list[j].Path, "/")
		if di != dj {
			return di < dj
		}
		return list[i].Path < list[j].Path
	})
	return list
}

// plausiblePath keeps SKILL.md files at most three directories deep, the
// same containers the skills CLI looks in. Deeper ones are vendored copies
// and test fixtures.
func plausiblePath(p string) bool {
	if !strings.HasSuffix(p, "/SKILL.md") && p != "SKILL.md" {
		return false
	}
	if strings.Contains(p, "node_modules/") || strings.Contains(p, "/test") || strings.Contains(p, "/fixtures/") {
		return false
	}
	return strings.Count(p, "/") <= 3
}

// Fetch reads one SKILL.md through the contents API, which also returns the
// file's git object id — the pin a refresh compares against later.
func Fetch(ctx context.Context, g *netguard.Guard, token string, f Found) (Doc, string, error) {
	c := newClient(g, token)
	var file struct {
		SHA      string `json:"sha"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		Size     int    `json:"size"`
	}
	u := fmt.Sprintf("https://api.github.com/repos/%s/%s/contents/%s", url.PathEscape(f.Owner), url.PathEscape(f.Repo), escapePath(f.Path))
	if err := c.get(ctx, u, &file); err != nil {
		return Doc{}, "", err
	}
	if file.Size > BodyMax*2 {
		return Doc{}, "", fmt.Errorf("github: %s is %d bytes", f.Path, file.Size)
	}
	raw := file.Content
	if file.Encoding == "base64" {
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(raw, "\n", ""))
		if err != nil {
			return Doc{}, "", err
		}
		raw = string(b)
	}
	doc, err := Parse(raw)
	if err != nil {
		return Doc{}, "", err
	}
	if len(doc.Description) > DescriptionMax {
		doc.Description = strings.TrimSpace(doc.Description[:DescriptionMax-1]) + "…"
	}
	if len(doc.Body) > BodyMax {
		return Doc{}, "", fmt.Errorf("github: %s body is %d bytes, the limit is %d", f.Path, len(doc.Body), BodyMax)
	}
	return doc, file.SHA, nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// RepoParts splits a GitHub repository URL into owner and name.
func RepoParts(repoURL string) (owner, name string, ok bool) {
	u, err := url.Parse(repoURL)
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], strings.TrimSuffix(parts[1], ".git"), true
}
