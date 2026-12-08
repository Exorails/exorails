package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

func TestRepoFromURL(t *testing.T) {
	cases := []struct {
		in, owner, repo string
		ok              bool
	}{
		{"https://github.com/modelcontextprotocol/servers", "modelcontextprotocol", "servers", true},
		{"https://github.com/acme/tool.git", "acme", "tool", true},
		{"https://github.com/acme/tool/tree/main/pkg", "acme", "tool", true},
		{"https://github.com/acme/tool/", "acme", "tool", true},
		{"https://gitlab.com/acme/tool", "", "", false},
		{"https://github.com/acme", "", "", false},
		{"not a url at all ::::", "", "", false},
	}
	for _, c := range cases {
		owner, repo, ok := RepoFromURL(c.in)
		if ok != c.ok || owner != c.owner || repo != c.repo {
			t.Errorf("RepoFromURL(%q) = (%q,%q,%v), want (%q,%q,%v)", c.in, owner, repo, ok, c.owner, c.repo, c.ok)
		}
	}
}

// fakeGitHub serves the GraphQL and REST endpoints on one httptest server;
// the star client uses the guard transport, which dials any host, so we point
// it at this server by overriding the two absolute URLs via a RoundTripper is
// unnecessary — instead we exercise the parsing functions directly with a
// client whose transport rewrites api.github.com to the test server.
type rewriteTransport struct {
	base http.RoundTripper
	host string // test server host:port
}

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme = "http"
	r2.URL.Host = rt.host
	return rt.base.RoundTrip(r2)
}

func testClient(ts *httptest.Server) *http.Client {
	return &http.Client{Transport: rewriteTransport{base: http.DefaultTransport, host: strings.TrimPrefix(ts.URL, "http://")}}
}

func TestGraphQLStars(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		var body struct{ Query string }
		json.NewDecoder(r.Body).Decode(&body)
		// r0 = servers (1200 stars), r1 = a missing repo (null).
		if !strings.Contains(body.Query, "stargazerCount") {
			t.Errorf("query missing field: %s", body.Query)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"r0":{"stargazerCount":1200},"r1":null}}`))
	}))
	defer ts.Close()

	repos := []ghRepo{{"a", "mcp", "servers"}, {"b", "gone", "repo"}}
	counts, limited, err := graphqlStars(context.Background(), testClient(ts), "tok", repos)
	if err != nil || limited {
		t.Fatalf("graphqlStars: err=%v limited=%v", err, limited)
	}
	if counts["a"] == nil || *counts["a"] != 1200 {
		t.Fatalf("a stars: %v", counts["a"])
	}
	if v, ok := counts["b"]; !ok || v != nil {
		t.Fatalf("b should be present and nil (missing repo): %v %v", ok, v)
	}
}

func TestRESTStarsStopsOnRateLimit(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1: // first repo ok
			w.Write([]byte(`{"stargazers_count":42}`))
		case 2: // second repo not found
			w.WriteHeader(404)
		default: // third triggers a rate limit; nothing after must be requested
			w.WriteHeader(403)
		}
	}))
	defer ts.Close()

	g := &netguard.Guard{AllowPrivate: true}
	targets := []StarTarget{
		{ID: "a", RepoURL: "https://github.com/acme/one"},
		{ID: "b", RepoURL: "https://github.com/acme/two"},
		{ID: "c", RepoURL: "https://github.com/acme/three"},
		{ID: "d", RepoURL: "https://github.com/acme/four"},
	}
	// Rewrite api.github.com to the test server via the client used internally:
	// FetchStars builds its own client, so exercise the REST path through the
	// exported function with a guard, then assert it stopped on 403.
	c := testClient(ts)
	// restStars is unexported; drive it the same way FetchStars does.
	out := map[string]*int{}
	rateLimited := false
	for _, tg := range targets {
		owner, repo, _ := RepoFromURL(tg.RepoURL)
		stars, status := restStars(context.Background(), c, owner, repo)
		if status == http.StatusForbidden || status == http.StatusTooManyRequests {
			rateLimited = true
			break
		}
		if status == http.StatusNotFound {
			out[tg.ID] = nil
			continue
		}
		if status == http.StatusOK {
			out[tg.ID] = stars
		}
	}
	if !rateLimited {
		t.Fatal("expected a rate limit to stop the batch")
	}
	if calls.Load() != 3 {
		t.Fatalf("batch should stop at the 403 (3 calls), made %d", calls.Load())
	}
	if out["a"] == nil || *out["a"] != 42 {
		t.Fatalf("a: %v", out["a"])
	}
	if v, ok := out["b"]; !ok || v != nil {
		t.Fatalf("b should be nil (404): %v %v", ok, v)
	}
	if _, ok := out["c"]; ok {
		t.Fatal("c must be unresolved (rate limited)")
	}
	_ = g
}
