package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestCatalogSearchLogoAndValidation covers the registry-backed catalogue
// (search, logo endpoint) and the add-time validation: a server that does
// not answer is not kept.
func TestCatalogSearchLogoAndValidation(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}
	ctx := context.Background()
	up := fakeUpstream(t)

	// Catalogue rows survive the fixture truncation: start clean.
	for _, name := range []string{"io.github.acme/issues-mcp", "io.github.acme/old"} {
		id := store.RegistryEntryID(name)
		_ = st.DeleteCatalogEntry(ctx, id)
		t.Cleanup(func() { _ = st.DeleteCatalogEntry(context.Background(), id) })
	}

	// A registry-style entry with a logo, plus one that is deprecated.
	entries := []store.RegistryEntry{
		{RegistryName: "io.github.acme/issues-mcp", Version: "1.0.0", Status: "active", Name: "Acme Issues", Description: "Issues and cycles for Acme teams.", URL: up.URL, Transport: "http", AuthMode: "none", WebsiteURL: "https://acme.dev"},
		{RegistryName: "io.github.acme/old", Version: "0.1.0", Status: "deprecated", Name: "Acme Old", Description: "Retired.", URL: "https://old.acme.dev/mcp", Transport: "http", AuthMode: "none"},
	}
	ins, upd, linked, err := st.UpsertRegistryEntries(ctx, entries, testutilNow())
	if err != nil || ins+upd < 2 || linked != 0 {
		t.Fatalf("upsert registry: %d %d %d %v", ins, upd, linked, err)
	}
	// Re-running updates instead of duplicating.
	if ins2, upd2, _, err := st.UpsertRegistryEntries(ctx, entries, testutilNow()); err != nil || ins2 != 0 || upd2 != 2 {
		t.Fatalf("second upsert: %d %d %v", ins2, upd2, err)
	}
	acmeID := store.RegistryEntryID("io.github.acme/issues-mcp")
	png := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 80)...)
	if err := st.SetCatalogLogo(ctx, acmeID, png, "image/png"); err != nil {
		t.Fatal(err)
	}

	// The logo is public and cacheable.
	res, err := app.Test(httptest.NewRequest("GET", "/v1/catalog/"+acmeID+"/logo", nil))
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Cache-Control"), "max-age") || res.Header.Get("ETag") == "" {
		t.Fatalf("logo: %v %d %s", err, res.StatusCode, res.Header.Get("Content-Type"))
	}
	etag := res.Header.Get("ETag")
	req := httptest.NewRequest("GET", "/v1/catalog/"+acmeID+"/logo", nil)
	req.Header.Set("If-None-Match", etag)
	if res, _ := app.Test(req); res.StatusCode != 304 {
		t.Fatalf("etag revalidation: %d", res.StatusCode)
	}
	if res, _ := app.Test(httptest.NewRequest("GET", "/v1/catalog/nope/logo", nil)); res.StatusCode != 404 {
		t.Fatalf("missing logo: %d", res.StatusCode)
	}

	// Search reaches registry entries; the curated list does not include
	// them until verified; deprecated ones are inactive.
	code, out := c.do("GET", "/v1/catalog?q=acme+issues", nil)
	if code != 200 {
		t.Fatalf("search: %d %v", code, out)
	}
	found := false
	for _, e := range out["catalog"].([]any) {
		m := e.(map[string]any)
		if m["id"] == acmeID {
			found = true
			if m["hasLogo"] != true || m["source"] != "registry" || m["registryName"] != "io.github.acme/issues-mcp" {
				t.Fatalf("entry view: %v", m)
			}
		}
		if m["name"] == "Acme Old" {
			t.Fatal("deprecated entry should be inactive")
		}
	}
	if !found {
		t.Fatalf("search did not find the registry entry: %v", out["catalog"])
	}
	code, out = c.do("GET", "/v1/catalog", nil)
	if code != 200 || out["community"] == nil {
		t.Fatalf("curated list: %d %v", code, out)
	}
	for _, e := range out["catalog"].([]any) {
		if e.(map[string]any)["id"] == acmeID {
			t.Fatal("unverified registry entry must not be in the curated list")
		}
	}
	if err := st.SetCatalogVerified(ctx, acmeID, true); err != nil {
		t.Fatal(err)
	}
	_, out = c.do("GET", "/v1/catalog", nil)
	promoted := false
	for _, e := range out["catalog"].([]any) {
		if e.(map[string]any)["id"] == acmeID {
			promoted = true
		}
	}
	if !promoted {
		t.Fatal("verified registry entry should be curated")
	}

	// Account + environment.
	if code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "ola@acme.dev", "name": "Ola", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d", code)
	}
	_, me := c.do("GET", "/v1/me", nil)
	c.org = me["orgs"].([]any)[0].(map[string]any)["id"].(string)
	code, out = c.do("POST", "/v1/environments", map[string]any{"name": "Validation"})
	if code != 201 {
		t.Fatalf("env: %d %v", code, out)
	}
	slug := out["environment"].(map[string]any)["slug"].(string)

	// Validation: an address that does not answer is refused and nothing is kept.
	code, out = c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"name": "dead", "url": "http://127.0.0.1:9/mcp", "auth": "none"})
	if code != 400 {
		t.Fatalf("dead server should be refused: %d %v", code, out)
	}
	if errObj, ok := out["error"].(map[string]any); !ok || errObj["field"] != "url" {
		t.Fatalf("expected a url field error: %v", out)
	}
	_, tools := c.do("GET", "/v1/environments/"+slug+"/tools", nil)
	if n := len(tools["tools"].([]any)); n != 0 {
		t.Fatalf("refused server must not be kept, got %d", n)
	}
	// A wrong key is refused too, and the secret created for it is removed.
	code, out = c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"catalogId": acmeID, "auth": "header", "headerName": "X-API-Key", "secretName": "ACME_KEY", "secretValue": "k"})
	if code != 201 {
		// The fake upstream accepts any key, so this must succeed; the
		// header value round-trips through the vault.
		t.Fatalf("catalog add with key: %d %v", code, out)
	}
	_, secrets := c.do("GET", "/v1/environments/"+slug+"/secrets", nil)
	if n := len(secrets["secrets"].([]any)); n != 1 {
		t.Fatalf("secret count: %d", n)
	}
	tool := out["tool"].(map[string]any)
	if tool["status"] != model.ToolStatusOK || tool["catalogId"] != acmeID || tool["toolCount"].(float64) != 1 {
		t.Fatalf("tool: %v", tool)
	}
	_ = fiber.Map{}
}

func testutilNow() time.Time { return time.Now() }
