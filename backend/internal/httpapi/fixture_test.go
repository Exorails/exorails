package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// ---- fixture ----

// mailbox records every email the service sends.
type mailbox struct {
	mu   sync.Mutex
	msgs []mailer.Message
}

func (m *mailbox) Send(_ context.Context, msg mailer.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

// testDriveType is the OAuth connector of these tests: it answers with the
// token it was opened with, so a test sees whose account a call used.
const testDriveType = "testdrive"

type testDrive struct{ issuer string }

func (testDrive) Spec() connectors.Spec {
	return connectors.Spec{Type: testDriveType, Name: "Test Drive", SecretKind: connectors.SecretKindOAuth, SecretLabel: "Test account"}
}

func (testDrive) Validate(connectors.Config) (connectors.Config, error) {
	return connectors.Config{"readOnly": true}, nil
}

func (c testDrive) OAuth(connectors.Config) connectors.OAuthProvider {
	return connectors.OAuthProvider{Issuer: c.issuer, Scopes: []string{"docs.readonly"}}
}

func (testDrive) Tools(connectors.Config) []model.ToolSnapshot {
	ann := json.RawMessage(`{"readOnlyHint":true}`)
	return []model.ToolSnapshot{
		{Name: "search_files", Description: "Search files.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`), Annotations: ann},
		{Name: "read_file", Description: "Read a file.", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`), Annotations: ann},
	}
}

func (testDrive) Open(_ context.Context, _ connectors.Dialer, _ connectors.Config, secret []byte) (connectors.Session, error) {
	if strings.TrimSpace(string(secret)) == "" {
		return nil, errors.New("authentication failed: no access token")
	}
	return testDriveSession{}, nil
}

type testDriveSession struct{}

func (testDriveSession) Call(context.Context, string, json.RawMessage) (*connectors.Result, error) {
	return &connectors.Result{Text: "contrat.md"}, nil
}
func (testDriveSession) Ping(context.Context) error { return nil }
func (testDriveSession) Facts() map[string]any      { return map[string]any{"account": "drive@acme.fr"} }
func (testDriveSession) Close() error               { return nil }

// orgFx is the API over a test database, with the test connector
// registered, an organization (Acme) without environment or tool limits,
// its owner, and one gateway.
type orgFx struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	st   *store.Store
	rdb  *redis.Client
	cfg  *config.Config
	svc  *service.Service
	app  *fiber.App
	mail *mailbox

	owner   *client
	ownerID string
	org     *model.Org
	env     *model.Environment
}

func newOrgFx(t *testing.T) *orgFx {
	t.Helper()
	pool, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	cfg := testutil.Config()
	mail := &mailbox{}
	svc := service.New(cfg, st, rdb, testutil.Vault(t), mail)
	f := &orgFx{t: t, ctx: context.Background(), pool: pool, st: st, rdb: rdb, cfg: cfg, svc: svc, app: New(cfg, st, rdb, svc), mail: mail}
	t.Cleanup(connectors.RegisterForTest(testDrive{issuer: "https://accounts.example.test"}))

	f.owner = &client{t: t, app: f.app}
	if code, out := f.owner.do("POST", "/v1/auth/register", map[string]any{"email": "olivia@acme.fr", "name": "Olivia Owner", "password": "correct horse", "company": "Acme"}); code != 201 {
		t.Fatalf("register owner: %d %v", code, out)
	}
	_, me := f.owner.do("GET", "/v1/me", nil)
	f.owner.org = me["orgs"].([]any)[0].(map[string]any)["id"].(string)
	f.org, _ = st.OrgByID(f.ctx, f.owner.org)
	u, _ := st.UserByEmail(f.ctx, "olivia@acme.fr")
	f.ownerID = u.ID
	for field, v := range map[string]int64{plans.FieldMaxEnvs: -1, plans.FieldMaxTools: -1, plans.FieldSeats: -1} {
		f.override(f.org.ID, field, v)
	}
	f.env = f.newEnv("Payroll")
	return f
}

func (f *orgFx) override(orgID, field string, v int64) {
	f.t.Helper()
	if err := f.st.SetLimitOverride(f.ctx, orgID, field, &v, nil, "test", nil, f.ownerID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *orgFx) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *orgFx) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// newEnv creates a gateway as the owner.
func (f *orgFx) newEnv(name string) *model.Environment {
	f.t.Helper()
	code, out := f.owner.do("POST", "/v1/environments", map[string]any{"name": name})
	if code != 201 {
		f.t.Fatalf("create env: %d %v", code, out)
	}
	env, err := f.st.EnvironmentBySlug(f.ctx, f.org.ID, out["environment"].(map[string]any)["slug"].(string))
	if err != nil {
		f.t.Fatal(err)
	}
	return env
}

// person registers someone and adds them to the organization with a role.
func (f *orgFx) person(email, name, role string) (*client, string) {
	f.t.Helper()
	c := &client{t: f.t, app: f.app}
	if code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": email, "name": name, "password": "correct horse"}); code != 201 {
		f.t.Fatalf("register %s: %d %v", email, code, out)
	}
	u, err := f.st.UserByEmail(f.ctx, email)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.AddMember(f.ctx, f.org.ID, u.ID, role); err != nil {
		f.t.Fatal(err)
	}
	c.org = f.org.ID
	return c, u.ID
}

func base(env *model.Environment) string { return "/v1/environments/" + env.Slug }

// addDrive adds a server of the test connector to a gateway, as the
// console's form would.
func (f *orgFx) addDrive(env *model.Environment, name string) *model.ToolServer {
	f.t.Helper()
	code, out := f.owner.do("POST", base(env)+"/tools", map[string]any{"connector": testDriveType, "name": name})
	if code != 201 {
		f.t.Fatalf("add drive: %d %v", code, out)
	}
	ts, err := f.st.ToolServerByID(f.ctx, env.ID, out["tool"].(map[string]any)["id"].(string))
	if err != nil {
		f.t.Fatal(err)
	}
	return ts
}

// connect gives a server a working shared authorization, as the OAuth
// callback would, authorized by actor.
func (f *orgFx) connect(ts *model.ToolServer, actor, token, issuer string) {
	f.t.Helper()
	env, err := f.st.EnvironmentByIDAdmin(f.ctx, ts.EnvID)
	if err != nil {
		f.t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"actor": actor, "kind": "dcr", "token_auth": "none"})
	g := &model.OAuthGrant{ToolServerID: ts.ID, EnvID: env.ID, ClientID: "client-1", AuthorizationServer: issuer, ClientMetadata: meta, Status: "pending", Scopes: "docs.readonly"}
	if cur, err := f.st.GrantByToolServer(f.ctx, ts.ID); err == nil {
		g.ID = cur.ID
	}
	if err := f.st.UpsertGrant(f.ctx, g); err != nil {
		f.t.Fatal(err)
	}
	g, _ = f.st.GrantByToolServer(f.ctx, ts.ID)
	dek, err := f.svc.Creds.DEK(env)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.svc.Creds.StoreTokens(f.ctx, env, g, dek, &oauthclient.Token{AccessToken: token, RefreshToken: "refresh-" + token, Expiry: time.Now().Add(time.Hour)}); err != nil {
		f.t.Fatal(err)
	}
	fresh, _ := f.st.ToolServerByID(f.ctx, env.ID, ts.ID)
	if status, reason, _ := f.svc.ProbeToolServer(f.ctx, env, fresh); status != model.ToolStatusOK {
		f.t.Fatalf("probe after connect: %s %s", status, reason)
	}
}

func errOf(out map[string]any) (code, reason string) {
	e, _ := out["error"].(map[string]any)
	code, _ = e["code"].(string)
	reason, _ = e["reason"].(string)
	return code, reason
}

// authServer is an authorization server for the test connector:
// discovery, and a token endpoint that issues next's access token. It is
// registered as the connector's issuer, with a pre-registered app.
type authServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	next string
}

func (a *authServer) issue(tok string) {
	a.mu.Lock()
	a.next = tok
	a.mu.Unlock()
}

func (f *orgFx) authServer() *authServer {
	f.t.Helper()
	as := &authServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": as.srv.URL, "authorization_endpoint": as.srv.URL + "/authorize", "token_endpoint": as.srv.URL + "/token",
			"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		as.mu.Lock()
		tok := as.next
		as.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "refresh_token": "r-" + tok, "expires_in": 3600, "token_type": "Bearer"})
	})
	as.srv = httptest.NewServer(mux)
	f.t.Cleanup(as.srv.Close)
	app := &model.OAuthApp{ID: ids.NewString(), Issuer: as.srv.URL, Name: "Test provider", ClientID: "app-1", TokenAuth: oauthclient.TokenAuthNone}
	if err := f.st.UpsertOAuthApp(f.ctx, app); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = f.st.DeleteOAuthApp(context.Background(), app.ID) })
	f.t.Cleanup(connectors.RegisterForTest(testDrive{issuer: as.srv.URL}))
	return as
}

// callback sends the provider's redirect back for an authorize URL, as the
// browser of c would.
func (f *orgFx) callback(c *client, authorizeURL, code string) int {
	f.t.Helper()
	u, err := url.Parse(authorizeURL)
	if err != nil {
		f.t.Fatal(err)
	}
	status, _, _ := raw(f.t, f.app, "GET", "/v1/oauth/upstream/callback?state="+url.QueryEscape(u.Query().Get("state"))+"&code="+code, nil,
		map[string]string{"Cookie": service.SessionName + "=" + c.cookie})
	return status
}

// staff signs in the staff account, with its second factor and sudo.
func (f *orgFx) staff() *client {
	f.t.Helper()
	c := &client{t: f.t, app: f.app}
	if code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": "staff@exorails.test", "name": "Staff", "password": "correct horse"}); code != 201 {
		f.t.Fatalf("register staff: %d %v", code, out)
	}
	_, out := c.do("POST", "/v1/auth/totp/enroll", nil)
	secret := out["secret"].(string)
	if code, out := c.do("POST", "/v1/auth/totp/confirm", map[string]any{"code": totpCode(f.t, secret)}); code != 200 {
		f.t.Fatalf("totp: %d %v", code, out)
	}
	if code, out := c.do("POST", "/v1/auth/sudo", map[string]any{"code": totpCode(f.t, secret)}); code != 200 {
		f.t.Fatalf("sudo: %d %v", code, out)
	}
	return c
}
