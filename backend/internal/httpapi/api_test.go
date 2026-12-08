package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

type client struct {
	t      *testing.T
	app    *fiber.App
	cookie string
	org    string
}

func (c *client) do(method, path string, body any) (int, map[string]any) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://app.localhost:3000")
	if c.cookie != "" {
		req.Header.Set("Cookie", service.SessionName+"="+c.cookie)
	}
	if c.org != "" {
		req.Header.Set("X-Org-Id", c.org)
	}
	res, err := c.app.Test(req, fiber.TestConfig{Timeout: 60 * time.Second})
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	for _, ck := range res.Cookies() {
		if ck.Name == service.SessionName {
			c.cookie = ck.Value
		}
	}
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if res.StatusCode >= 400 {
		c.t.Logf("%s %s -> %d %s", method, path, res.StatusCode, raw)
	}
	return res.StatusCode, out
}

func fakeUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	srv.AddTool(&mcp.Tool{Name: "whoami", Description: "Echo auth", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			auth := ""
			if req.Extra != nil {
				auth = req.Extra.Header.Get("X-API-Key")
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "key=" + auth}}}, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestEndToEnd(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}

	// Register + auto session.
	code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": "mara@lindqvist.dev", "name": "Mara", "password": "correct horse"})
	if code != 201 || c.cookie == "" {
		t.Fatalf("register: %d %v", code, out)
	}
	code, out = c.do("GET", "/v1/me", nil)
	if code != 200 {
		t.Fatalf("me: %d", code)
	}
	orgs := out["orgs"].([]any)
	c.org = orgs[0].(map[string]any)["id"].(string)

	// Duplicate email is refused.
	if code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "mara@lindqvist.dev", "name": "x", "password": "correct horse"}); code != 409 {
		t.Fatalf("duplicate register: %d", code)
	}

	// Create an environment; the URL is returned once.
	code, out = c.do("POST", "/v1/environments", map[string]any{"name": "Acme API"})
	if code != 201 {
		t.Fatalf("create env: %d %v", code, out)
	}
	envURL := out["url"].(string)
	envToken := out["token"].(string)
	env := out["environment"].(map[string]any)
	slug := env["slug"].(string)
	// The URL carries neither a token nor the environment name: an opaque
	// public id names it, and new environments refuse the token-in-URL form.
	publicID := env["publicId"].(string)
	if slug != "acme-api" || !strings.HasSuffix(envURL, "/e/"+publicID) || strings.Contains(envURL, slug) || !strings.HasPrefix(envToken, "k_") {
		t.Fatalf("env: %s %s %s", slug, envURL, envToken)
	}

	// Free plan: 2 environments max.
	c.do("POST", "/v1/environments", map[string]any{"name": "Second"})
	if code, _ := c.do("POST", "/v1/environments", map[string]any{"name": "Third"}); code != 402 {
		t.Fatalf("env limit: %d", code)
	}

	// Add a custom tool with a header secret; the probe must succeed.
	up := fakeUpstream(t)
	code, out = c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"name": "fake", "url": up.URL, "auth": "header", "headerName": "X-API-Key", "secretName": "FAKE_KEY", "secretValue": "demo-test-key-000"})
	if code != 201 {
		t.Fatalf("add tool: %d %v", code, out)
	}
	tool := out["tool"].(map[string]any)
	if tool["status"] != "ok" || tool["toolCount"].(float64) != 1 {
		t.Fatalf("probe: %v", tool)
	}

	// Secrets are listed by name only; the value never comes back.
	code, out = c.do("GET", "/v1/environments/"+slug+"/secrets", nil)
	raw, _ := json.Marshal(out)
	if code != 200 || !strings.Contains(string(raw), "FAKE_KEY") || strings.Contains(string(raw), "demo-test-key-000") {
		t.Fatalf("secrets: %d %s", code, raw)
	}
	// Deleting a secret in use is refused.
	secrets := out["secrets"].([]any)
	secretID := secrets[0].(map[string]any)["id"].(string)
	if code, _ := c.do("DELETE", "/v1/environments/"+slug+"/secrets/"+secretID, nil); code != 409 {
		t.Fatalf("delete used secret: %d", code)
	}

	// The gateway serves the environment with the key injected.
	gw := gateway.New(cfg, st, rdb, v, mailer.Log{})
	gctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	gw.Run(gctx)
	gsrv := httptest.NewServer(gw.Routes())
	t.Cleanup(gsrv.Close)
	// A new environment refuses a token in the URL, so the client sends it
	// the way the dashboard now suggests: in the Authorization header.
	mc := mcp.NewClient(&mcp.Implementation{Name: "cursor", Version: "1"}, nil)
	bearer := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("Authorization", "Bearer "+envToken)
		return http.DefaultTransport.RoundTrip(r)
	})}
	sess, err := mc.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: gsrv.URL + "/e/" + publicID, HTTPClient: bearer, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The environment's guide rides along as skill__…; the upstream's own
	// tools are what this test is about.
	var served []string
	for _, tl := range tools.Tools {
		if !strings.HasPrefix(tl.Name, "skill__") {
			served = append(served, tl.Name)
		}
	}
	if len(served) != 1 || served[0] != "whoami" {
		t.Fatalf("tools: %v", served)
	}
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "whoami", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*mcp.TextContent).Text; got != "key=demo-test-key-000" {
		t.Fatalf("injection failed: %q", got)
	}

	// Rotate: old URL dies, new one works.
	code, out = c.do("POST", "/v1/environments/"+slug+"/keys/rotate", nil)
	if code != 200 {
		t.Fatalf("rotate: %d", code)
	}
	newToken := out["token"].(string)
	gw2 := gateway.New(cfg, st, rdb, v, mailer.Log{}) // fresh caches, like a replica after invalidation
	gsrv2 := httptest.NewServer(gw2.Routes())
	t.Cleanup(gsrv2.Close)
	if code := postRPCBearer(t, gsrv2.URL+"/e/"+publicID, envToken); code != 401 {
		t.Fatalf("old token after rotation: %d", code)
	}
	if code := postRPCBearer(t, gsrv2.URL+"/e/"+publicID, newToken); code != 200 {
		t.Fatalf("new token: %d", code)
	}

	// Calls were logged with the agent name.
	time.Sleep(400 * time.Millisecond)
	code, out = c.do("GET", "/v1/environments/"+slug+"/calls", nil)
	calls := out["calls"].([]any)
	if code != 200 || len(calls) == 0 || calls[0].(map[string]any)["agent"] != "Cursor" {
		t.Fatalf("calls: %d %v", code, out)
	}

	// Usage summary works in self-hosted mode.
	if code, _ := c.do("GET", "/v1/usage", nil); code != 200 {
		t.Fatalf("usage: %d", code)
	}

	// Free covers one person: an invite is refused with the plan named.
	// Enforced sign-in stays a Team feature.
	if code, out := c.do("POST", "/v1/team/invites", map[string]any{"email": "bob@acme.dev"}); code != 402 || out["error"].(map[string]any)["code"] != "limit_seats" ||
		!strings.Contains(out["error"].(map[string]any)["message"].(string), "Free plan covers one person") {
		t.Fatalf("invite on free: %d %v", code, out)
	}
	if code, _ := c.do("PUT", "/v1/team/sso-policy", map[string]any{"provider": "google", "domain": "acme.dev"}); code != 402 {
		t.Fatalf("sso policy on free: %d", code)
	}

	// Admin is hidden from non-staff.
	if code, _ := c.do("GET", "/v1/admin/overview", nil); code != 404 {
		t.Fatalf("admin as member: %d", code)
	}

	// CSRF: a cookie mutation from a foreign origin is refused.
	req := httptest.NewRequest("POST", "/v1/environments/"+slug+"/keys/rotate", nil)
	req.Header.Set("Cookie", service.SessionName+"="+c.cookie)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Org-Id", c.org)
	resp, _ := app.Test(req)
	if resp.StatusCode != 403 {
		t.Fatalf("csrf: %d", resp.StatusCode)
	}

	// Logout kills the session.
	c.do("POST", "/v1/auth/logout", nil)
	if code, _ := c.do("GET", "/v1/me", nil); code != 401 {
		t.Fatalf("after logout: %d", code)
	}
}

func TestStaffAdminAccess(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}
	code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "staff@exorails.test", "name": "Staff", "password": "correct horse"})
	if code != 201 {
		t.Fatal(code)
	}
	// Staff without TOTP cannot enter the admin.
	if code, out := c.do("GET", "/v1/admin/overview", nil); code != 403 || out["error"].(map[string]any)["code"] != "totp_required" {
		t.Fatalf("admin without totp: %d %v", code, out)
	}
	// Enroll TOTP and confirm with a live code.
	_, out := c.do("POST", "/v1/auth/totp/enroll", nil)
	secret := out["secret"].(string)
	codeNow := totpCode(t, secret)
	if code, out := c.do("POST", "/v1/auth/totp/confirm", map[string]any{"code": codeNow}); code != 200 {
		t.Fatalf("totp confirm: %d %v", code, out)
	}
	if code, out := c.do("GET", "/v1/admin/overview", nil); code != 200 {
		t.Fatalf("admin overview: %d %v", code, out)
	}
	if code, _ := c.do("GET", "/v1/admin/plans", nil); code != 200 {
		t.Fatalf("admin plans: %d", code)
	}
	// Destructive admin actions need sudo.
	if code, out := c.do("PUT", "/v1/admin/plans/pro", map[string]any{"name": "Pro", "baseCentsMonthly": 1500}); code != 403 || out["error"].(map[string]any)["code"] != "sudo_required" {
		t.Fatalf("plan edit without sudo: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/v1/auth/sudo", map[string]any{"code": totpCode(t, secret)}); code != 200 {
		t.Fatalf("sudo: %d", code)
	}
	// plan_definitions outlives the truncation between tests, and the edit
	// below leaves out most fields (its skills limit among them, which
	// would read "no ceiling"): put the plan back for the tests after this.
	before, err := st.Plan(context.Background(), "pro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.UpsertPlan(context.Background(), before); err != nil {
			t.Errorf("restore the pro plan: %v", err)
		}
	})
	if code, out := c.do("PUT", "/v1/admin/plans/pro", map[string]any{"name": "Pro", "tagline": "t", "baseCentsMonthly": 1500, "baseCentsYearly": 15000, "includedCalls": 100000, "blockSize": 100000, "blockCents": 500, "includedSeats": 1, "callLogRetentionHours": 720, "public": true, "sort": 1}); code != 200 {
		t.Fatalf("plan edit: %d %v", code, out)
	}
	code, out = c.do("GET", "/v1/plans", nil)
	raw, _ := json.Marshal(out)
	if code != 200 || !strings.Contains(string(raw), `"baseCentsMonthly":1500`) {
		t.Fatalf("public plans after edit: %s", raw)
	}
}

func postRPC(t *testing.T, url string) int { return postRPCBearer(t, url, "") }

// postRPCBearer sends one JSON-RPC request, with the token in the header
// when given (the form a new environment accepts).
func postRPCBearer(t *testing.T, url, token string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	return res.StatusCode
}

func totpCode(t *testing.T, secret string) string {
	t.Helper()
	code, err := totpGenerate(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(code)
}

// roundTripperFunc adapts a function to http.RoundTripper, to add a header
// to every request an MCP client makes.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
