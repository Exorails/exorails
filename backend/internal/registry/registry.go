// Package registry reads the official MCP Registry
// (registry.modelcontextprotocol.io) and maps its remote servers onto
// catalogue entries. Only servers with an https remote endpoint are kept;
// stdio-only packages cannot be reached by a hosted gateway.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/store"
)

// DefaultBase is the registry API root.
const DefaultBase = "https://registry.modelcontextprotocol.io/v0/servers"

// Entry is one registry record (server.json + registry metadata).
type Entry struct {
	Server Server `json:"server"`
	Meta   struct {
		Official struct {
			Status    string    `json:"status"`
			UpdatedAt time.Time `json:"updatedAt"`
			IsLatest  bool      `json:"isLatest"`
		} `json:"io.modelcontextprotocol.registry/official"`
	} `json:"_meta"`
}

// Server is the server.json document.
type Server struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Version     string `json:"version"`
	WebsiteURL  string `json:"websiteUrl"`
	Repository  struct {
		URL    string `json:"url"`
		Source string `json:"source"`
	} `json:"repository"`
	Remotes []Remote `json:"remotes"`
	Icons   []Icon   `json:"icons"`
}

// Remote is one hosted transport.
type Remote struct {
	Type    string   `json:"type"`
	URL     string   `json:"url"`
	Headers []Header `json:"headers"`
}

// Header is a header the remote expects (often the credential).
type Header struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	IsRequired  bool   `json:"isRequired"`
	IsSecret    bool   `json:"isSecret"`
	Value       string `json:"value"`
}

// Icon is an advertised icon.
type Icon struct {
	Src      string   `json:"src"`
	MimeType string   `json:"mimeType"`
	Sizes    []string `json:"sizes"`
	Theme    string   `json:"theme"`
}

// Client pages through the registry.
type Client struct {
	Base string
	HTTP *http.Client
}

// NewClient builds a client that dials through the SSRF guard.
func NewClient(g *netguard.Guard) *Client {
	return &Client{Base: DefaultBase, HTTP: &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 60 * time.Second}}
}

type page struct {
	Servers  []Entry `json:"servers"`
	Metadata struct {
		NextCursor string `json:"nextCursor"`
		Count      int    `json:"count"`
	} `json:"metadata"`
}

// Each visits every latest-version entry. updatedSince limits the walk to
// entries changed after that time (zero = everything). It returns how many
// entries were visited and whether the walk reached the end.
func (c *Client) Each(ctx context.Context, updatedSince time.Time, fn func(Entry) error) (int, bool, error) {
	cursor := ""
	total := 0
	for pages := 0; pages < 2000; pages++ {
		q := url.Values{"limit": {"100"}, "version": {"latest"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		if !updatedSince.IsZero() {
			q.Set("updated_since", updatedSince.UTC().Format(time.RFC3339))
		}
		p, err := c.get(ctx, c.Base+"?"+q.Encode())
		if err != nil {
			return total, false, err
		}
		for _, e := range p.Servers {
			total++
			if err := fn(e); err != nil {
				return total, false, err
			}
		}
		if p.Metadata.NextCursor == "" || len(p.Servers) == 0 {
			return total, true, nil
		}
		cursor = p.Metadata.NextCursor
	}
	return total, false, errors.New("registry: too many pages")
}

func (c *Client) get(ctx context.Context, u string) (*page, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "Exorails-Catalog/1 (+https://exorails.net)")
		res, err := c.HTTP.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 20<<20))
		res.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if res.StatusCode != 200 {
			lastErr = fmt.Errorf("registry: %d", res.StatusCode)
			if res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != 429 {
				return nil, lastErr
			}
			continue
		}
		var p page
		if err := json.Unmarshal(body, &p); err != nil {
			lastErr = err
			continue
		}
		return &p, nil
	}
	return nil, lastErr
}

var spaces = regexp.MustCompile(`\s+`)

// Map turns a registry entry into a catalogue entry. It returns false when
// the server has no usable https remote.
func Map(e Entry) (*store.RegistryEntry, bool) {
	s := e.Server
	if s.Name == "" {
		return nil, false
	}
	var remote *Remote
	for i := range s.Remotes {
		r := &s.Remotes[i]
		if !strings.HasPrefix(strings.ToLower(r.URL), "https://") {
			continue
		}
		if remote == nil || (remote.Type != "streamable-http" && r.Type == "streamable-http") {
			remote = r
		}
	}
	if remote == nil {
		return nil, false
	}
	transport := "http"
	if remote.Type == "sse" {
		transport = "sse"
	}
	name := strings.TrimSpace(s.Title)
	if name == "" {
		name = s.Name
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
	}
	name = clip(spaces.ReplaceAllString(name, " "), 60)
	desc := clip(spaces.ReplaceAllString(strings.TrimSpace(s.Description), " "), 240)

	out := &store.RegistryEntry{
		RegistryName: s.Name, Version: s.Version, Status: e.Meta.Official.Status, Name: name, Description: desc, URL: strings.TrimSpace(remote.URL), Transport: transport,
		AuthMode: "none", WebsiteURL: strings.TrimSpace(s.WebsiteURL), RepositoryURL: strings.TrimSpace(s.Repository.URL), IconURL: pickIcon(s.Icons),
	}
	if out.Status == "" {
		out.Status = "active"
	}
	if len(remote.Headers) > 0 {
		hints, _ := json.Marshal(remote.Headers)
		out.HeaderHints = hints
		for _, h := range remote.Headers {
			if strings.EqualFold(h.Name, "Authorization") {
				out.AuthMode = "token"
				out.SecretHint = clip(h.Description, 120)
				break
			}
		}
		if out.AuthMode == "none" {
			for _, h := range remote.Headers {
				if (h.IsSecret || h.IsRequired) && h.Name != "" {
					out.AuthMode = "header"
					out.HeaderName = h.Name
					out.SecretHint = clip(h.Description, 120)
					break
				}
			}
		}
	}
	return out, true
}

func pickIcon(icons []Icon) string {
	best := ""
	bestScore := -1
	for _, ic := range icons {
		src := strings.TrimSpace(ic.Src)
		if !strings.HasPrefix(strings.ToLower(src), "https://") {
			continue
		}
		if ic.Theme == "dark" {
			continue
		}
		score := 1
		switch strings.ToLower(ic.MimeType) {
		case "image/png", "image/webp", "image/jpeg", "image/jpg":
			score = 3
		case "image/svg+xml":
			score = 2
		}
		if score > bestScore {
			best, bestScore = src, score
		}
	}
	return best
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
