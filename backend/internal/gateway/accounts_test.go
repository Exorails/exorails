package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/store"
)

// testDriveType is the connector of these tests: an OAuth connector whose
// search answers with the files of the account the token belongs to.
const testDriveType = "testdrive"

type testDrive struct{}

func (testDrive) Spec() connectors.Spec {
	return connectors.Spec{Type: testDriveType, Name: "Test Drive", SecretKind: connectors.SecretKindOAuth}
}

func (testDrive) Validate(connectors.Config) (connectors.Config, error) {
	return connectors.Config{"readOnly": true}, nil
}

func (testDrive) OAuth(connectors.Config) connectors.OAuthProvider {
	return connectors.OAuthProvider{Issuer: "https://accounts.example.test", Scopes: []string{"drive.read"}}
}

func (testDrive) Tools(connectors.Config) []model.ToolSnapshot {
	ro := json.RawMessage(`{"readOnlyHint":true}`)
	return []model.ToolSnapshot{
		{Name: "search_files", Description: "Search files.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`), Annotations: ro},
		{Name: "read_file", Description: "Read a file.", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`), Annotations: ro},
	}
}

func (testDrive) Open(_ context.Context, _ connectors.Dialer, _ connectors.Config, secret []byte) (connectors.Session, error) {
	if len(secret) == 0 {
		return nil, errors.New("authentication failed: no access token")
	}
	return testDriveSession{}, nil
}

type testDriveSession struct{}

func (testDriveSession) Call(_ context.Context, tool string, _ json.RawMessage) (*connectors.Result, error) {
	switch tool {
	case "search_files":
		return &connectors.Result{Text: "contrat.md"}, nil
	case "read_file":
		return &connectors.Result{Text: "Contrat de maintenance."}, nil
	}
	return nil, connectors.ErrUnknownTool
}
func (testDriveSession) Ping(context.Context) error { return nil }
func (testDriveSession) Facts() map[string]any      { return nil }
func (testDriveSession) Close() error               { return nil }

// oauthFix is an environment with the test drive, authorized with a shared
// grant.
type oauthFix struct {
	t   *testing.T
	ctx context.Context
	gw  *Gateway
	fx  *fixture
	ts  *model.ToolServer
}

func newOAuthFix(t *testing.T) *oauthFix {
	t.Helper()
	t.Cleanup(connectors.RegisterForTest(testDrive{}))
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()
	typ := testDriveType
	ts, err := fx.st.CreateToolServer(ctx, store.NewToolServer{EnvID: fx.env.ID, Alias: "drive", Label: "Test Drive", AuthMode: model.AuthOAuth,
		Kind: model.KindConnector, Connector: &typ, ConnectorConfig: json.RawMessage(`{"readOnly":true}`), GrantMode: model.GrantShared})
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetToolServerProbe(ctx, ts.ID, model.ToolStatusOK, "", testDrive{}.Tools(nil)); err != nil {
		t.Fatal(err)
	}
	k := &oauthFix{t: t, ctx: ctx, gw: gw, fx: fx, ts: ts}
	k.grant(nil, "tok-drive", time.Now().Add(time.Hour), "")
	k.settle()
	return k
}

// grant stores an authorization of the server: the shared one (user nil)
// or a person's.
func (k *oauthFix) grant(userID *string, access string, expiry time.Time, refresh string) *model.OAuthGrant {
	k.t.Helper()
	g := &model.OAuthGrant{ToolServerID: k.ts.ID, EnvID: k.fx.env.ID, UserID: userID, Status: "pending", AuthorizationServer: "http://127.0.0.1:1", ClientID: "exorails"}
	if err := k.fx.st.UpsertGrant(k.ctx, g); err != nil {
		k.t.Fatal(err)
	}
	// A person's grants are several, each its own row; the shared one is
	// the server's, whatever id the insert tried.
	if userID != nil {
		g, _ = k.fx.st.GrantByID(k.ctx, g.ID)
	} else {
		g, _ = k.fx.st.GrantByToolServer(k.ctx, k.ts.ID)
	}
	env, _ := k.fx.st.EnvironmentByIDAdmin(k.ctx, k.fx.env.ID)
	dek, err := k.gw.creds.DEK(env)
	if err != nil {
		k.t.Fatal(err)
	}
	if err := k.gw.creds.StoreTokens(k.ctx, env, g, dek, &oauthclient.Token{AccessToken: access, RefreshToken: refresh, Expiry: expiry}); err != nil {
		k.t.Fatal(err)
	}
	cur, _ := k.fx.st.GrantByID(k.ctx, g.ID)
	return cur
}

// settle makes the gateway read the configuration again.
func (k *oauthFix) settle() {
	k.t.Helper()
	if err := k.fx.st.BumpEnvConfig(k.ctx, k.fx.env.ID); err != nil {
		k.t.Fatal(err)
	}
	settle(k.t, k.gw, k.fx.env.ID)
}

func (k *oauthFix) tools() map[string]*mcp.Tool {
	k.t.Helper()
	sess := connect(k.t, k.fx.url)
	res, err := sess.ListTools(k.ctx, nil)
	if err != nil {
		k.t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		out[tl.Name] = tl
	}
	return out
}

func (k *oauthFix) call(name string, args map[string]any) *mcp.CallToolResult {
	k.t.Helper()
	sess := connect(k.t, k.fx.url)
	res, err := sess.CallTool(k.ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		k.t.Fatal(err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// TestPersonalSourceSeveralAccounts: a person with two accounts on a
// personal server reads both when the call names none (each answer under
// its address), one when the call names it (whatever the case), and is
// told which addresses exist when the call names another; the tools say
// they take the account.
func TestPersonalSourceSeveralAccounts(t *testing.T) {
	k := newOAuthFix(t)
	if err := k.fx.st.SetGrantMode(k.ctx, k.fx.env.ID, k.ts.ID, model.GrantPersonal); err != nil {
		t.Fatal(err)
	}
	mara, _ := k.fx.st.UserByEmail(k.ctx, "mara@lindqvist.dev")
	perso := k.grant(&mara.ID, "tok-perso", time.Now().Add(time.Hour), "")
	pro := k.grant(&mara.ID, "tok-pro", time.Now().Add(time.Hour), "")
	if err := k.fx.st.SetGrantAccount(k.ctx, perso.ID, "mara@perso.fr"); err != nil {
		t.Fatal(err)
	}
	if err := k.fx.st.SetGrantAccount(k.ctx, pro.ID, "mara@pro.fr"); err != nil {
		t.Fatal(err)
	}
	k.settle()

	tl := k.tools()["drive__search_files"]
	if tl == nil {
		t.Fatal("no search tool")
	}
	schema, _ := json.Marshal(tl.InputSchema)
	if !strings.Contains(string(schema), `"account"`) {
		t.Fatalf("the tool does not take the account: %s", schema)
	}

	res := k.call("drive__search_files", map[string]any{"query": "Contrat"})
	got := text(res)
	if res.IsError || !strings.Contains(got, "Account mara@perso.fr:") || !strings.Contains(got, "Account mara@pro.fr:") || strings.Count(got, "contrat.md") < 2 {
		t.Fatalf("both accounts read: %s", got)
	}
	res = k.call("drive__search_files", map[string]any{"query": "Contrat", "account": "MARA@PRO.FR"})
	if got := text(res); res.IsError || strings.Contains(got, "Account ") || !strings.Contains(got, "contrat.md") {
		t.Fatalf("the account named: %s", got)
	}
	res = k.call("drive__search_files", map[string]any{"query": "Contrat", "account": "other@example.com"})
	if got := text(res); !res.IsError || !strings.Contains(got, "mara@perso.fr, mara@pro.fr") {
		t.Fatalf("an address that is not hers: %s", got)
	}
}

// TestScopedOptionIgnored: a connector row that still carries "scoped"
// (the knowledge mode of Clemali) is served live like any other, with its
// own tools, and the call is billed once.
func TestScopedOptionIgnored(t *testing.T) {
	k := newOAuthFix(t)
	if _, err := k.gw.st.Pool().Exec(k.ctx, `update tool_servers set connector_config = connector_config || '{"scoped": true}'::jsonb where id = $1`, k.ts.ID); err != nil {
		t.Fatal(err)
	}
	k.settle()
	tools := k.tools()
	if tools["drive__search_files"] == nil || tools["drive__read_file"] == nil {
		t.Fatalf("the tools of a row carrying scoped: %v", tools)
	}
	res := k.call("drive__read_file", map[string]any{"id": "contrat"})
	if res.IsError || text(res) != "Contrat de maintenance." {
		t.Fatalf("read: %s", text(res))
	}
	if n, _ := k.gw.usage.count(k.ctx, k.fx.org.ID); n != 1 {
		t.Fatalf("billed calls: %d", n)
	}
}

// TestPickAccounts: an action on one of several accounts needs it named;
// a single account needs nothing.
func TestPickAccounts(t *testing.T) {
	a := &model.OAuthGrant{ClientMetadata: json.RawMessage(`{"account":"a@x.fr"}`)}
	b := &model.OAuthGrant{ClientMetadata: json.RawMessage(`{"account":"b@x.fr"}`)}
	if got, refuse := pickAccounts([]*model.OAuthGrant{a, b}, "", false, "Gmail"); got != nil || !strings.Contains(refuse, "name the one to use in account") {
		t.Fatalf("an action on two accounts: %v %q", got, refuse)
	}
	if got, refuse := pickAccounts([]*model.OAuthGrant{a, b}, "b@x.fr", false, "Gmail"); refuse != "" || len(got) != 1 || got[0] != b {
		t.Fatalf("the account named: %v %q", got, refuse)
	}
	if got, refuse := pickAccounts([]*model.OAuthGrant{a}, "", false, "Gmail"); refuse != "" || len(got) != 1 {
		t.Fatalf("one account: %v %q", got, refuse)
	}
	if got, refuse := pickAccounts([]*model.OAuthGrant{a, b}, "", true, "Gmail"); refuse != "" || len(got) != 2 {
		t.Fatalf("a read on two accounts: %v %q", got, refuse)
	}
	args, named := takeAccount(json.RawMessage(`{"query":"x","account":"b@x.fr"}`))
	if named != "b@x.fr" || strings.Contains(string(args), "account") {
		t.Fatalf("takeAccount: %s %q", args, named)
	}
}
