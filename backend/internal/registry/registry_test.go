package registry

import (
	"encoding/json"
	"testing"
)

func TestMap(t *testing.T) {
	raw := `{"server":{"name":"io.github.acme/issues-mcp","description":"  Issues,\n projects and cycles for Acme.  ","version":"1.4.0","websiteUrl":"https://acme.dev",
	  "repository":{"url":"https://github.com/acme/issues-mcp","source":"github"},
	  "remotes":[{"type":"sse","url":"https://mcp.acme.dev/sse"},{"type":"streamable-http","url":"https://mcp.acme.dev/mcp","headers":[{"name":"Authorization","description":"Bearer <token> from Settings → API","isRequired":true,"isSecret":true}]},{"type":"streamable-http","url":"http://insecure.acme.dev/mcp"}],
	  "icons":[{"src":"https://acme.dev/icon.svg","mimeType":"image/svg+xml"},{"src":"https://acme.dev/icon-192.png","mimeType":"image/png","sizes":["192x192"]}]},
	  "_meta":{"io.modelcontextprotocol.registry/official":{"status":"active","isLatest":true}}}`
	var e Entry
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	got, ok := Map(e)
	if !ok {
		t.Fatal("expected a remote entry")
	}
	if got.URL != "https://mcp.acme.dev/mcp" || got.Transport != "http" {
		t.Fatalf("remote: %s %s (streamable-http must win over sse)", got.URL, got.Transport)
	}
	if got.Name != "issues-mcp" || got.Description != "Issues, projects and cycles for Acme." {
		t.Fatalf("name/description: %q %q", got.Name, got.Description)
	}
	if got.AuthMode != "token" || got.SecretHint == "" {
		t.Fatalf("auth: %s %q", got.AuthMode, got.SecretHint)
	}
	if got.IconURL != "https://acme.dev/icon-192.png" {
		t.Fatalf("icon: %s (raster preferred)", got.IconURL)
	}
	if got.WebsiteURL != "https://acme.dev" || got.RepositoryURL != "https://github.com/acme/issues-mcp" || got.Status != "active" {
		t.Fatalf("meta: %+v", got)
	}

	// Title wins over the name segment; custom header → header auth.
	raw2 := `{"server":{"name":"com.acme/search","title":"Acme Search","description":"Search","remotes":[{"type":"streamable-http","url":"https://search.acme.dev/mcp","headers":[{"name":"X-API-Key","isRequired":true}]}]},"_meta":{"io.modelcontextprotocol.registry/official":{"status":"deprecated"}}}`
	e = Entry{}
	_ = json.Unmarshal([]byte(raw2), &e)
	got, _ = Map(e)
	if got.Name != "Acme Search" || got.AuthMode != "header" || got.HeaderName != "X-API-Key" || got.Status != "deprecated" {
		t.Fatalf("second: %+v", got)
	}

	// stdio-only packages are skipped.
	raw3 := `{"server":{"name":"io.github.x/local","packages":[{"registryType":"npm"}]},"_meta":{}}`
	e = Entry{}
	_ = json.Unmarshal([]byte(raw3), &e)
	if _, ok := Map(e); ok {
		t.Fatal("stdio-only entry should be skipped")
	}
}

func TestApexSite(t *testing.T) {
	cases := map[string]string{
		"https://mcp.linear.app/mcp":                "https://linear.app",
		"https://api.githubcopilot.com/mcp/":        "https://githubcopilot.com",
		"https://mcp.context7.com/mcp":              "https://context7.com",
		"https://huggingface.co/mcp":                "https://huggingface.co",
		"https://mcp.acme-tools.workers.dev/mcp":    "",
		"https://server.smithery.ai/@acme/tool/mcp": "",
		"https://bindings.mcp.cloudflare.com/mcp":   "",
		"https://mcp.cloudflare.com/mcp":            "https://cloudflare.com",
		"https://tools.example.co.uk/mcp":           "https://example.co.uk",
	}
	for in, want := range cases {
		if got := apexSite(in); got != want {
			t.Errorf("apexSite(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestGithubOwnerAndImageType(t *testing.T) {
	if o := githubOwner("https://github.com/acme/repo", ""); o != "acme" {
		t.Fatalf("owner from repo: %s", o)
	}
	if o := githubOwner("", "io.github.mara/tool"); o != "mara" {
		t.Fatalf("owner from name: %s", o)
	}
	if o := githubOwner("https://gitlab.com/acme/repo", "com.acme/tool"); o != "" {
		t.Fatalf("no owner expected: %s", o)
	}
	if ImageType([]byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"), "image/svg+xml") != "" {
		t.Fatal("scripted svg must be refused")
	}
	if ImageType([]byte("<svg xmlns='http://www.w3.org/2000/svg'><circle r='4'/></svg>"), "image/svg+xml") != "image/svg+xml" {
		t.Fatal("plain svg accepted")
	}
	png := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 64)...)
	if ImageType(png, "application/octet-stream") != "image/png" {
		t.Fatal("png sniffed")
	}
}
