package httpapi

import (
	"context"
	"testing"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestSaaSConnectorFromCatalogue covers a Google Workspace connector taken
// from the catalogue: it is an OAuth source (no secret, authorize after
// creation), the catalogue says whether it can be authorized here, and the
// deployment's Google client registers itself as the app for it.
func TestSaaSConnectorFromCatalogue(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}
	ctx := context.Background()

	// A previous run may have left the deployment's app behind.
	if cur, err := st.OAuthAppByIssuer(ctx, connectors.GoogleIssuer); err == nil {
		_ = st.DeleteOAuthApp(ctx, cur.ID)
	}
	t.Cleanup(func() {
		if cur, err := st.OAuthAppByIssuer(context.Background(), connectors.GoogleIssuer); err == nil {
			_ = st.DeleteOAuthApp(context.Background(), cur.ID)
		}
	})

	// Without a Google app, the catalogue offers Gmail as a connector that
	// cannot be authorized here yet (the customer's own app still can).
	code, out := c.do("GET", "/v1/catalog", nil)
	if code != 200 {
		t.Fatalf("catalog: %d", code)
	}
	gmail := catalogEntry(t, out, "gmail")
	if gmail["kind"] != model.KindConnector || gmail["authMode"] != "oauth" || gmail["oauthReady"] != false {
		t.Fatalf("gmail before app: kind=%v auth=%v ready=%v", gmail["kind"], gmail["authMode"], gmail["oauthReady"])
	}
	spec := gmail["connectorSpec"].(map[string]any)
	if spec["secretKind"] != connectors.SecretKindOAuth || spec["type"] != "gmail" {
		t.Fatalf("gmail spec: %v", spec)
	}

	// The API start registers the configured Google client as the app.
	cfg.GoogleClientID, cfg.GoogleClientSecret = "exorails.apps.googleusercontent.com", "GOCSPX-test"
	if err := svc.SyncOAuthApps(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncOAuthApps(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
	apps, _ := st.OAuthApps(ctx)
	n := 0
	for _, a := range apps {
		if a.Issuer == connectors.GoogleIssuer {
			n++
			if a.ClientID != "exorails.apps.googleusercontent.com" || len(a.ClientSecretEnc) == 0 || a.TokenAuth != "post" {
				t.Fatalf("synced app: %+v", a)
			}
		}
	}
	if n != 1 {
		t.Fatalf("expected one Google app, got %d", n)
	}
	_, out = c.do("GET", "/v1/catalog", nil)
	if catalogEntry(t, out, "gmail")["oauthReady"] != true || catalogEntry(t, out, "gdrive")["oauthReady"] != true || catalogEntry(t, out, "outlook")["oauthReady"] != false {
		t.Fatal("readiness should follow the registered apps")
	}

	// Adding it from the catalogue creates an OAuth connector waiting for
	// its authorization: no secret, options kept, nothing probed yet.
	if code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "ada@acme.dev", "name": "Ada", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d", code)
	}
	_, me := c.do("GET", "/v1/me", nil)
	c.org = me["orgs"].([]any)[0].(map[string]any)["id"].(string)
	code, out = c.do("POST", "/v1/environments", map[string]any{"name": "Support"})
	if code != 201 {
		t.Fatalf("env: %d %v", code, out)
	}
	slug := out["environment"].(map[string]any)["slug"].(string)
	code, out = c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"catalogId": "gmail", "connectorConfig": map[string]any{"readOnly": false, "maxResults": 10}})
	if code != 201 {
		t.Fatalf("add gmail: %d %v", code, out)
	}
	tool := out["tool"].(map[string]any)
	if tool["kind"] != model.KindConnector || tool["connector"] != "gmail" || tool["authMode"] != model.AuthOAuth || tool["status"] != model.ToolStatusNeedsAuth || tool["secretId"] != nil || tool["alias"] != "gmail" {
		t.Fatalf("gmail tool: %v", tool)
	}
	// Its tools are listed before the authorization (write ones included,
	// since read-only is off).
	if tool["toolCount"].(float64) != 5 {
		t.Fatalf("gmail tools before authorization: %v", tool["toolNames"])
	}
	if opts := tool["connectorConfig"].(map[string]any); opts["readOnly"] != false || opts["maxResults"].(float64) != 10 {
		t.Fatalf("options: %v", opts)
	}
	_, secrets := c.do("GET", "/v1/environments/"+slug+"/secrets", nil)
	if n := len(secrets["secrets"].([]any)); n != 0 {
		t.Fatalf("an OAuth connector stores no secret, got %d", n)
	}
	// Mail is read with each person's own account: nobody has connected
	// theirs yet, the admin included.
	if tool["grantMode"] != model.GrantPersonal || tool["people"].(float64) != 0 || tool["mine"].(map[string]any)["status"] != "missing" {
		t.Fatalf("gmail accounts: mode=%v people=%v mine=%v", tool["grantMode"], tool["people"], tool["mine"])
	}
	// A probe before any authorization says what is missing and keeps the
	// status; it does not fail the row.
	toolID := tool["id"].(string)
	code, out = c.do("POST", "/v1/environments/"+slug+"/tools/"+toolID+"/probe", nil)
	if code != 200 || out["status"] != model.ToolStatusNeedsAuth || out["reason"] != "each person connects their own account" {
		t.Fatalf("probe: %d %v", code, out)
	}
	// The person's own accounts on the gateway.
	code, out = c.do("GET", "/v1/environments/"+slug+"/connections", nil)
	if code != 200 || len(out["accounts"].([]any)) != 1 {
		t.Fatalf("connections: %d %v", code, out)
	}
	if acct := out["accounts"].([]any)[0].(map[string]any); acct["toolId"] != toolID || acct["status"] != "missing" || acct["label"] != "Gmail" || acct["account"] != nil {
		t.Fatalf("account: %v", acct)
	}
	// The environment's list of what a person may talk to is gone.
	if code, _ := c.do("GET", "/v1/assistants", nil); code != 404 {
		t.Fatalf("/v1/assistants: %d", code)
	}
	// Disconnecting what was never connected is harmless.
	if code, out := c.do("DELETE", "/v1/environments/"+slug+"/connections/"+toolID, nil); code != 200 {
		t.Fatalf("disconnect: %d %v", code, out)
	}
	// An admin may choose one shared account instead; the source then has
	// no personal connections, and a person cannot connect their own.
	code, out = c.do("PATCH", "/v1/environments/"+slug+"/tools/"+toolID, map[string]any{"grantMode": "shared"})
	if code != 200 || out["tool"].(map[string]any)["grantMode"] != model.GrantShared || out["tool"].(map[string]any)["mine"] != nil {
		t.Fatalf("to shared: %d %v", code, out)
	}
	if code, out := c.do("POST", "/v1/environments/"+slug+"/connections/"+toolID, map[string]any{}); code != 400 || out["error"].(map[string]any)["code"] != "not_personal" {
		t.Fatalf("connect a shared source: %d %v", code, out)
	}
	if code, out := c.do("PATCH", "/v1/environments/"+slug+"/tools/"+toolID, map[string]any{"grantMode": "everyone"}); code != 400 || out["error"].(map[string]any)["field"] != "grantMode" {
		t.Fatalf("unknown mode: %d %v", code, out)
	}
	code, out = c.do("PATCH", "/v1/environments/"+slug+"/tools/"+toolID, map[string]any{"grantMode": "personal"})
	if code != 200 || out["tool"].(map[string]any)["grantMode"] != model.GrantPersonal || out["tool"].(map[string]any)["statusReason"] != "each person connects their own account" {
		t.Fatalf("back to personal: %d %v", code, out)
	}
	// The other connectors still need their pasted credential.
	if code, out := c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"catalogId": "postgres"}); code != 400 || out["error"].(map[string]any)["field"] != "secretValue" {
		t.Fatalf("postgres without secret: %d %v", code, out)
	}
	// Only an OAuth source has accounts to share or not.
	if code, out := c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"catalogId": "postgres", "secretValue": "postgres://x", "grantMode": "personal"}); code != 400 || out["error"].(map[string]any)["field"] != "grantMode" {
		t.Fatalf("personal postgres: %d %v", code, out)
	}
	// Drive stays one account for everyone unless asked.
	code, out = c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"catalogId": "gdrive"})
	if code != 201 || out["tool"].(map[string]any)["grantMode"] != model.GrantShared {
		t.Fatalf("gdrive: %d %v", code, out)
	}
}

// TestSafeReturn keeps an authorization's way back inside the console.
func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"/envs?connect=42":              "/envs?connect=42",
		"/envs/support/tools":           "/envs/support/tools",
		"/gateways":                     "/gateways",
		"/gateways/support/connect":     "/gateways/support/connect",
		"/gatewaysx":                    "",
		"/gateways/../billing":          "",
		"":                              "",
		"https://evil.example/envs":     "",
		"//evil.example/envs":           "",
		"/\\evil.example":               "",
		"/billing":                      "",
		"/envsx":                        "",
		"/assistant?a=support":          "",
		"javascript:alert(1)":           "",
		"/envs\r\nSet-Cookie: x=1":      "",
		"/envs/../../billing?x=1":       "",
		"/envs/s/tools\r\nLocation: /x": "",
	} {
		if got := safeReturn(in); got != want {
			t.Errorf("safeReturn(%q) = %q, want %q", in, got, want)
		}
	}
	if got := withParam("/envs/s/tools?a=1", "connected", "Gmail & co"); got != "/envs/s/tools?a=1&connected=Gmail+%26+co" {
		t.Fatalf("withParam: %s", got)
	}
}

func catalogEntry(t *testing.T, out map[string]any, id string) map[string]any {
	t.Helper()
	for _, e := range out["catalog"].([]any) {
		if m := e.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("catalogue entry %s missing", id)
	return nil
}
