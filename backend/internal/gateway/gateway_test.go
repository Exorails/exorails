package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// fakeUpstream is an MCP server that echoes the Authorization header it
// receives, so a test can prove the vault injected the credential.
func fakeUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-github", Version: "1"}, nil)
	srv.AddTool(&mcp.Tool{Name: "echo_auth", Description: "Echo the Authorization header", InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			auth := ""
			if req.Extra != nil {
				auth = req.Extra.Header.Get("Authorization")
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "auth=" + auth}}}, nil
		})
	srv.AddTool(&mcp.Tool{Name: "fail", Description: "Always errors", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "boom"}}}, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

type fixture struct {
	st    *store.Store
	env   *model.Environment
	org   *model.Org
	token string
	url   string
}

func setup(t *testing.T, upstreamURL string) (*Gateway, *httptest.Server, *fixture) {
	t.Helper()
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	ctx := context.Background()

	user, err := st.CreateUser(ctx, "mara@lindqvist.dev", "Mara", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Mara", "personal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The DEK is bound to the env id, so the id is chosen up front.
	envID := ids.NewString()
	wrapped, ver, err := v.NewDEK(envID)
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.InsertEnvironment(ctx, envID, org.ID, "Acme API", "acme-api", wrapped, ver)
	if err != nil {
		t.Fatal(err)
	}
	// New environments refuse a token in the URL; most tests here exercise
	// that form, so the fixture opts in explicitly. policy_test.go changes it.
	if err := st.UpdateEnvironment(ctx, env.ID, store.EnvSettings{Name: env.Name, ToolPrefixMode: env.ToolPrefixMode, CallTimeoutMs: env.CallTimeoutMs,
		LogArguments: env.LogArguments, AuthPolicy: model.AuthPolicyURL, KeyTTLDays: env.KeyTTLDays}); err != nil {
		t.Fatal(err)
	}
	env.AuthPolicy = model.AuthPolicyURL
	dek, _ := v.UnwrapDEK(env.ID, env.DEKWrapped, env.KeyVersion)
	ct, _ := vault.EncryptSecret(dek, env.ID, "GITHUB_TOKEN", []byte("ghp_supersecret123"))
	sec, err := st.CreateSecret(ctx, env.ID, "GITHUB_TOKEN", ct, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := st.CreateToolServer(ctx, store.NewToolServer{EnvID: env.ID, Alias: "github", Label: "GitHub", URL: upstreamURL, Transport: "http", AuthMode: model.AuthBearer, SecretID: &sec.ID})
	if err != nil {
		t.Fatal(err)
	}
	snap := []model.ToolSnapshot{
		{Name: "echo_auth", Description: "Echo the Authorization header", InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
		{Name: "fail", Description: "Always errors", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	if err := st.SetToolServerProbe(ctx, ts.ID, model.ToolStatusOK, "", snap); err != nil {
		t.Fatal(err)
	}
	token := ids.NewEnvKeyToken()
	if _, err := st.CreateEnvKey(ctx, env.ID, &user.ID, "url", ids.Hash(token), ids.Prefix(token), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}

	cfg := testutil.Config()
	gw := New(cfg, st, rdb, v, mailer.Log{})
	gctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	gw.Run(gctx)
	srv := httptest.NewServer(gw.Routes())
	t.Cleanup(srv.Close)
	return gw, srv, &fixture{st: st, env: env, org: org, token: token, url: srv.URL + "/e/" + env.PublicID + "/" + token}
}

func connect(t *testing.T, url string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "2.1"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func TestGatewayInjectsSecretAndHidesIt(t *testing.T) {
	up := fakeUpstream(t)
	_, _, fx := setup(t, up.URL)
	sess := connect(t, fx.url)
	ctx := context.Background()

	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
		b, _ := json.Marshal(tl)
		if strings.Contains(string(b), up.URL) {
			t.Fatalf("tool definition leaks upstream URL: %s", b)
		}
	}
	if !names["echo_auth"] || !names["fail"] {
		t.Fatalf("tools: %v", names)
	}

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "echo_auth", Arguments: map[string]any{"q": "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if text != "auth=Bearer ghp_supersecret123" {
		t.Fatalf("upstream did not receive the injected credential: %q", text)
	}

	res, err = sess.CallTool(ctx, &mcp.CallToolParams{Name: "fail", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("expected tool error to be relayed")
	}

	// The call log received both calls.
	time.Sleep(400 * time.Millisecond)
	calls, err := fx.st.Calls(ctx, store.CallFilter{EnvID: fx.env.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 call rows, got %d", len(calls))
	}
	for _, c := range calls {
		if c.Agent != "Claude Code" {
			t.Errorf("agent detection: %q", c.Agent)
		}
		if c.ErrorText != nil && strings.Contains(*c.ErrorText, "ghp_") {
			t.Errorf("call log leaks the secret: %s", *c.ErrorText)
		}
	}
}

func TestGatewayRejectsBadToken(t *testing.T) {
	up := fakeUpstream(t)
	_, srv, fx := setup(t, up.URL)
	res, err := http.Post(srv.URL+"/e/"+fx.env.PublicID+"/k_00000000000000000000000000000000", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", res.StatusCode)
	}
	if res.Header.Get("WWW-Authenticate") == "" {
		t.Fatal("missing WWW-Authenticate")
	}
}

func TestGatewayQuota(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()
	// Free plan: 10,000 included. Pretend the month is used up.
	gw.rdb.Set(ctx, cache.UsageKey(fx.org.ID, cache.Period(time.Now())), 10000, time.Hour)
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo_auth","arguments":{}}}`
	req, _ := http.NewRequest(http.MethodPost, fx.url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d", res.StatusCode)
	}
	if res.Header.Get("Retry-After") == "" {
		t.Fatal("missing Retry-After")
	}
	// Listing tools stays free.
	sess := connect(t, fx.url)
	if _, err := sess.ListTools(ctx, nil); err != nil {
		t.Fatalf("tools/list must not be metered: %v", err)
	}
}

func TestGatewayRotationCutsOldURL(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()
	sess := connect(t, fx.url)
	if _, err := sess.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	hashes, err := fx.st.RevokeAllEnvKeys(ctx, fx.env.ID)
	if err != nil {
		t.Fatal(err)
	}
	// What the API does after a rotation: drop the Redis entry and publish.
	// The pub/sub delivery is asynchronous, so also apply it locally as the
	// subscriber would.
	for _, h := range hashes {
		InvalidateToken(ctx, gw.rdb, h)
		gw.resolver.Invalidate("token:" + h)
	}
	res := rawPost(t, srv.URL+"/e/"+fx.env.PublicID+"/"+fx.token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("rotated token still accepted: %d", res.StatusCode)
	}
}

func rawPost(t *testing.T, url, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}
