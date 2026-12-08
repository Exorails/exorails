package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/store"
)

// TestPersonalSourceUsesTheCallersAccount covers a source read with each
// person's own account: every call runs under the grant of the person
// calling, someone who has not connected theirs is told how to, and nobody
// ever reaches another person's account, not even through a warm session
// or a ciphertext moved from one row to another.
func TestPersonalSourceUsesTheCallersAccount(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()
	mara, _ := fx.st.UserByEmail(ctx, "mara@lindqvist.dev")

	ts, err := fx.st.CreateToolServer(ctx, store.NewToolServer{EnvID: fx.env.ID, Alias: "mail", Label: "Mail", URL: up.URL, Transport: "http", AuthMode: model.AuthOAuth, GrantMode: model.GrantPersonal})
	if err != nil {
		t.Fatal(err)
	}
	if !ts.Personal() {
		t.Fatalf("grant mode not stored: %q", ts.GrantMode)
	}
	snap := []model.ToolSnapshot{{Name: "echo_auth", Description: "Echo the Authorization header", InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}}
	if err := fx.st.SetToolServerProbe(ctx, ts.ID, model.ToolStatusOK, "", snap); err != nil {
		t.Fatal(err)
	}
	_ = fx.st.BumpEnvConfig(ctx, fx.env.ID)
	gw.resolver.Invalidate("env:" + fx.env.ID)

	env, _ := fx.st.EnvironmentByIDAdmin(ctx, fx.env.ID)
	dek, err := gw.creds.DEK(env)
	if err != nil {
		t.Fatal(err)
	}
	// grant gives a person an authorization of the source, as the OAuth
	// callback would.
	grant := func(userID *string, access string) *model.OAuthGrant {
		t.Helper()
		g := &model.OAuthGrant{ToolServerID: ts.ID, EnvID: env.ID, UserID: userID, Status: "pending"}
		if err := fx.st.UpsertGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		if userID != nil {
			g, _ = fx.st.GrantByID(ctx, g.ID)
		} else {
			g, _ = fx.st.GrantByToolServer(ctx, ts.ID)
		}
		if err := gw.creds.StoreTokens(ctx, env, g, dek, &oauthclient.Token{AccessToken: access, Expiry: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		cur, _ := fx.st.GrantByID(ctx, g.ID)
		return cur
	}
	call := func(url string) (string, bool) {
		t.Helper()
		sess := connect(t, url)
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "mail__echo_auth", Arguments: map[string]any{"q": "hi"}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}

	// A second person of the company, with their own URL.
	ines, err := fx.st.CreateUser(ctx, "ines@rivera.dev", "Inès", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.st.AddMember(ctx, fx.org.ID, ines.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	inesToken := ids.NewEnvKeyToken()
	inesKey, err := fx.st.CreateEnvKey(ctx, env.ID, &ines.ID, "url", ids.Hash(inesToken), ids.Prefix(inesToken), "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	inesURL := srv.URL + "/e/" + env.PublicID + "/" + inesToken

	// The shared authorization of the source is never used for it.
	grant(nil, "tok-shared")
	mine := grant(&mara.ID, "tok-mara")

	if text, isErr := call(fx.url); isErr || text != "auth=Bearer tok-mara" {
		t.Fatalf("mara reads with her own account: %v %s", isErr, text)
	}
	// Inès has not connected hers: she is told where to, the source stays ok.
	text, isErr := call(inesURL)
	if !isErr || !strings.Contains(text, "yours is not connected yet") || !strings.Contains(text, "/gateways/acme-api/connect?connect="+ts.ID) {
		t.Fatalf("unconnected person: %v %s", isErr, text)
	}
	if strings.Contains(text, "tok-") {
		t.Fatalf("an account leaked to someone else: %s", text)
	}
	time.Sleep(50 * time.Millisecond)
	if cur, _ := fx.st.ToolServerByID(ctx, env.ID, ts.ID); cur.Status != model.ToolStatusOK {
		t.Fatalf("one person's missing account marked the source %s", cur.Status)
	}

	// Once she connects, each call runs under its own person's grant, the
	// warm session of the other notwithstanding.
	hers := grant(&ines.ID, "tok-ines")
	for i := 0; i < 2; i++ {
		if text, _ := call(inesURL); text != "auth=Bearer tok-ines" {
			t.Fatalf("ines reads with her own account: %s", text)
		}
		if text, _ := call(fx.url); text != "auth=Bearer tok-mara" {
			t.Fatalf("mara still reads with hers: %s", text)
		}
	}

	// The call log names the key that made each call, not the one that
	// happened to build the environment's server first.
	deadline := time.Now().Add(5 * time.Second)
	for {
		calls, _ := fx.st.Calls(ctx, store.CallFilter{EnvID: env.ID, Limit: 50})
		byKey := map[string]int{}
		for _, c := range calls {
			if c.KeyID != nil {
				byKey[*c.KeyID]++
			}
		}
		if byKey[inesKey.ID] >= 3 && len(byKey) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("calls attributed by key: %v (ines %s)", byKey, inesKey.ID)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Her ciphertext copied onto Mara's row does not open: a personal
	// grant's label names its person.
	if err := fx.st.SetGrantTokens(ctx, mine.ID, hers.AccessTokenEnc, nil, hers.ExpiresAt, "active", ""); err != nil {
		t.Fatal(err)
	}
	gw.pool.closeAll()
	if text, _ := call(fx.url); strings.Contains(text, "tok-ines") {
		t.Fatalf("a moved ciphertext opened another person's account: %s", text)
	}

	// A lapsed connection says so, with the way back.
	if err := fx.st.SetGrantStatus(ctx, hers.ID, "expired", "refresh failed"); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(inesURL); !isErr || !strings.Contains(text, "connection expired") || !strings.Contains(text, "connect="+ts.ID) {
		t.Fatalf("expired connection: %v %s", isErr, text)
	}

	// A URL that belongs to no one cannot read anyone's account.
	anon := ids.NewEnvKeyToken()
	if _, err := fx.st.CreateEnvKey(ctx, env.ID, nil, "url", ids.Hash(anon), ids.Prefix(anon), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(srv.URL + "/e/" + env.PublicID + "/" + anon); !isErr || !strings.Contains(text, "belongs to no one") {
		t.Fatalf("anonymous URL: %v %s", isErr, text)
	}
}
