package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// Granting an agent access goes through the dashboard, so the consent
// endpoints repeat two checks the gateway already made: the redirect must
// belong to the client, and the resource must name this environment. Both
// were written twice and drifted — a native client's ephemeral loopback
// port was refused here after the gateway had accepted it, and the resource
// was still compared against the slug after the URL moved to a public id.
func TestConsentAcceptsALoopbackPortAndThePublicID(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}
	ctx := context.Background()

	if code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": "consent@lindqvist.dev", "name": "Consent", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}
	_, out := c.do("GET", "/v1/me", nil)
	c.org = out["orgs"].([]any)[0].(map[string]any)["id"].(string)
	code, out := c.do("POST", "/v1/environments", map[string]any{"name": "Consent"})
	if code != 201 {
		t.Fatalf("env: %d %v", code, out)
	}
	env := out["environment"].(map[string]any)
	envID, publicID, slug := env["id"].(string), env["publicId"].(string), env["slug"].(string)

	// A native client registers a loopback redirect without a port.
	if err := st.UpsertOAuthClient(ctx, &model.OAuthClient{
		ID: "https://claude.ai/oauth/claude-code-client-metadata", Name: "Claude Code", Kind: "cimd",
		RedirectURIs: json.RawMessage(`["http://localhost/callback","http://127.0.0.1/callback"]`), Metadata: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	approve := func(redirect, resource string) (int, map[string]any) {
		return c.do("POST", "/v1/oauth/approve", map[string]any{
			"clientId": "https://claude.ai/oauth/claude-code-client-metadata", "redirectUri": redirect,
			"envId": envID, "resource": resource, "state": "xyz",
			"codeChallenge": "dJfCW4_ceiIRE-xPQWjhZX533zeBObep6qaNqrH1X3E", "codeChallengeMethod": "S256",
		})
	}

	// The port the operating system handed the client that run.
	code, out = approve("http://localhost:3118/callback", cfg.PublicMCPURL+"/e/"+publicID)
	if code != 200 {
		t.Fatalf("loopback port refused: %d %v", code, out)
	}
	if red, _ := out["redirect"].(string); !strings.HasPrefix(red, "http://localhost:3118/callback?") || !strings.Contains(red, "code=") {
		t.Fatalf("redirect: %v", out["redirect"])
	}

	// The resource names the environment by its public id, never the slug.
	if code, out = approve("http://localhost:3118/callback", cfg.PublicMCPURL+"/e/"+slug); code != 400 {
		t.Fatalf("resource by slug must be refused: %d %v", code, out)
	}
	// A redirect the client never registered stays refused.
	if code, out = approve("http://evil.example/callback", cfg.PublicMCPURL+"/e/"+publicID); code != 400 {
		t.Fatalf("foreign redirect: %d %v", code, out)
	}
	// Declining answers with the error the client expects, on the same port.
	code, out = c.do("POST", "/v1/oauth/deny", map[string]any{
		"clientId": "https://claude.ai/oauth/claude-code-client-metadata", "redirectUri": "http://127.0.0.1:61234/callback", "state": "xyz",
	})
	if red, _ := out["redirect"].(string); code != 200 || !strings.Contains(red, "error=access_denied") {
		t.Fatalf("deny: %d %v", code, out)
	}
}

// Every address the API hands back must be one the environment accepts:
// returning a token-in-URL to an environment that refuses that form gives
// the user something the gateway answers 401 to. Creation was fixed when
// the default became `header`; the first view and the rotation were not.
func TestReturnedURLFollowsTheAccessPolicy(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	c := &client{t: t, app: New(cfg, st, rdb, svc)}

	if code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": "urls@lindqvist.dev", "name": "Urls", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}
	_, out := c.do("GET", "/v1/me", nil)
	c.org = out["orgs"].([]any)[0].(map[string]any)["id"].(string)
	_, out = c.do("POST", "/v1/environments", map[string]any{"name": "Urls"})
	env := out["environment"].(map[string]any)
	slug, publicID := env["slug"].(string), env["publicId"].(string)
	base := cfg.PublicMCPURL + "/e/" + publicID

	// Default policy is header: no address may carry the token.
	if got := out["url"].(string); got != base {
		t.Fatalf("creation returned %s, want %s", got, base)
	}
	_, out = c.do("POST", "/v1/environments/"+slug+"/keys/rotate", nil)
	if got := out["url"].(string); got != base {
		t.Fatalf("rotation returned %s, want %s", got, base)
	}
	_, out = c.do("GET", "/v1/environments/"+slug, nil)
	if got := out["urlMasked"].(string); got != base {
		t.Fatalf("masked URL returned %s, want %s", got, base)
	}

	// Opting into the URL form brings the token back into the address.
	if code, out := c.do("PATCH", "/v1/environments/"+slug, map[string]any{"authPolicy": "url"}); code != 200 {
		t.Fatalf("policy: %d %v", code, out)
	}
	_, out = c.do("POST", "/v1/environments/"+slug+"/keys/rotate", nil)
	token := out["token"].(string)
	if got := out["url"].(string); got != base+"/"+token {
		t.Fatalf("url policy returned %s, want the token form", got)
	}

	// An omitted policy must not loosen access back to the URL form.
	if code, _ := c.do("PATCH", "/v1/environments/"+slug, map[string]any{"authPolicy": "oauth"}); code != 200 {
		t.Fatal("set oauth")
	}
	if code, _ := c.do("PATCH", "/v1/environments/"+slug, map[string]any{"name": "Urls renamed"}); code != 200 {
		t.Fatal("rename")
	}
	_, out = c.do("GET", "/v1/environments/"+slug, nil)
	if got := out["environment"].(map[string]any)["authPolicy"]; got != "oauth" {
		t.Fatalf("a rename changed the access policy to %v", got)
	}
}

// A sign-in policy has to hold at every door. It was applied at the
// password, magic-link and social doors but not after a password reset or
// an email verification, so a member of an organization that requires a
// provider could walk in through their mailbox. It is enforced where every
// session is created now.
func TestSSOPolicyHoldsAfterAPasswordReset(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	ctx := context.Background()

	// An owner with a policy, and a member subject to it.
	owner := &client{t: t, app: app}
	if code, _ := owner.do("POST", "/v1/auth/register", map[string]any{"email": "owner@lindqvist.dev", "name": "Owner", "password": "correct horse"}); code != 201 {
		t.Fatal("register owner")
	}
	_, out := owner.do("GET", "/v1/me", nil)
	orgID := out["orgs"].([]any)[0].(map[string]any)["id"].(string)
	member, err := st.CreateUser(ctx, "member@lindqvist.dev", "Member", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMember(ctx, orgID, member.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOrgSSOPolicy(ctx, orgID, map[string]string{"provider": "google"}); err != nil {
		t.Fatal(err)
	}

	// The member mints a reset token and walks in through their mailbox.
	token := ids.NewOpaque()
	if err := st.CreateEmailToken(ctx, &member.ID, member.Email, "reset", ids.Hash(token), time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	anon := &client{t: t, app: app}
	code, body := anon.do("POST", "/v1/auth/password/reset/consume", map[string]any{"token": token, "password": "another correct horse"})
	if code == 200 || anon.cookie != "" {
		t.Fatalf("a reset let a member past the organization's sign-in policy: %d %v", code, body)
	}
	if msg, _ := body["error"].(map[string]any)["message"].(string); !strings.Contains(msg, "Google") {
		t.Fatalf("the refusal must name the provider: %v", body)
	}

	// The owner is exempt, so a policy can never lock an organization out.
	ownerToken := ids.NewOpaque()
	ownerUser, err := st.UserByEmail(ctx, "owner@lindqvist.dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateEmailToken(ctx, &ownerUser.ID, ownerUser.Email, "reset", ids.Hash(ownerToken), time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	fresh := &client{t: t, app: app}
	if code, body := fresh.do("POST", "/v1/auth/password/reset/consume", map[string]any{"token": ownerToken, "password": "owner correct horse"}); code != 200 {
		t.Fatalf("the owner must still be able to reset: %d %v", code, body)
	}
}

// A personal token is minted for one organization. Letting a header choose
// another would give a leaked token the reach of every organization its
// owner belongs to. And a token whose scope is read must not write.
func TestPersonalTokenStaysInItsOrganizationAndScope(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	ctx := context.Background()

	c := &client{t: t, app: app}
	if code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "pat@lindqvist.dev", "name": "Pat", "password": "correct horse"}); code != 201 {
		t.Fatal("register")
	}
	_, out := c.do("GET", "/v1/me", nil)
	personal := out["orgs"].([]any)[0].(map[string]any)["id"].(string)
	user, err := st.UserByEmail(ctx, "pat@lindqvist.dev")
	if err != nil {
		t.Fatal(err)
	}
	// A second organization the same person belongs to.
	other, err := st.CreateOrg(ctx, "Other", "team", user.ID)
	if err != nil {
		t.Fatal(err)
	}

	_, manageToken, err := svc.CreatePAT(ctx, user, &model.Org{ID: personal}, "cli", []string{"manage"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, readToken, err := svc.CreatePAT(ctx, user, &model.Org{ID: personal}, "readonly", []string{"read"}, "")
	if err != nil {
		t.Fatal(err)
	}

	call := func(method, path, token, org string, body any) int {
		code, _, _ := raw(t, app, method, path, body, map[string]string{"Authorization": "Bearer " + token, "X-Org-Id": org})
		return code
	}
	// Its own organization, either implicitly or named.
	if code := call("GET", "/v1/environments", manageToken, "", nil); code != 200 {
		t.Fatalf("own org implicitly: %d", code)
	}
	if code := call("GET", "/v1/environments", manageToken, personal, nil); code != 200 {
		t.Fatalf("own org named: %d", code)
	}
	// Another organization of the same owner: refused, and told why.
	if code := call("GET", "/v1/environments", manageToken, other.ID, nil); code != 403 {
		t.Fatalf("a token must not act in another organization: %d", code)
	}
	// A read token looks but does not touch.
	if code := call("GET", "/v1/environments", readToken, "", nil); code != 200 {
		t.Fatalf("read token cannot read: %d", code)
	}
	if code := call("POST", "/v1/environments", readToken, "", map[string]any{"name": "Nope"}); code != 403 {
		t.Fatalf("a read-only token wrote: %d", code)
	}
	if code := call("POST", "/v1/environments", manageToken, "", map[string]any{"name": "Yes"}); code != 201 {
		t.Fatalf("a manage token could not write: %d", code)
	}
}
