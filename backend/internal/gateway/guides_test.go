package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// settle invalidates an environment everywhere and waits for this replica
// to have heard it: the API's invalidation reaches the in-process cache
// over pub/sub, and a test that reads right after it would race the
// message (seen once on a slow CI runner).
func settle(t *testing.T, gw *Gateway, envID string) {
	t.Helper()
	ctx := context.Background()
	InvalidateEnv(ctx, gw.rdb, envID)
	deadline := time.Now().Add(5 * time.Second)
	for {
		gw.resolver.mu.Lock()
		_, cached := gw.resolver.envs[envID]
		gw.resolver.mu.Unlock()
		if !cached {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the invalidation never reached the in-process cache")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestConnectorGuidesComeWithTheConnector covers the promise that replaced
// the catalogue rows: an environment carrying a PostgreSQL connector serves
// the PostgreSQL guide and the general one without anyone attaching them,
// and the environment's switch removes them at the next configuration.
func TestConnectorGuidesComeWithTheConnector(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()

	pg := "postgres"
	if _, err := fx.st.CreateToolServer(ctx, store.NewToolServer{EnvID: fx.env.ID, Alias: "prod-db", Label: "PostgreSQL", AuthMode: model.AuthConnector, Kind: model.KindConnector, Connector: &pg, ConnectorConfig: json.RawMessage(`{"readOnly":true}`)}); err != nil {
		t.Fatal(err)
	}
	_ = fx.st.BumpEnvConfig(ctx, fx.env.ID)
	settle(t, gw, fx.env.ID)

	names := func() map[string]*mcp.Tool {
		sess := connect(t, fx.url)
		tools, err := sess.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*mcp.Tool{}
		for _, tl := range tools.Tools {
			out[tl.Name] = tl
		}
		return out
	}

	got := names()
	guide, ok := got["skill__postgres"]
	if !ok {
		t.Fatalf("no PostgreSQL guide among %d tools", len(got))
	}
	if guide.Title != "PostgreSQL guide" || !strings.Contains(guide.Description, "PostgreSQL") {
		t.Fatalf("guide card: %q %q", guide.Title, guide.Description)
	}
	if _, ok := got["skill__connect-your-agent"]; !ok {
		t.Fatal("the general guide is missing")
	}
	if _, ok := got["skill__private-network"]; ok {
		t.Fatal("the private network guide is served with no machine in the environment")
	}

	// The guide is a real tool: its call returns the body, free of charge.
	before, _ := gw.usage.count(ctx, fx.org.ID)
	sess := connect(t, fx.url)
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "skill__postgres", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if body := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(body, "schema") {
		t.Fatalf("guide body: %.80q", body)
	}
	if after, _ := gw.usage.count(ctx, fx.org.ID); after != before {
		t.Fatal("reading a guide moved the call counter")
	}

	// Switched off: gone at the next configuration.
	if err := fx.st.UpdateEnvironment(ctx, fx.env.ID, store.EnvSettings{Name: fx.env.Name, ToolPrefixMode: fx.env.ToolPrefixMode, CallTimeoutMs: fx.env.CallTimeoutMs,
		LogArguments: fx.env.LogArguments, AuthPolicy: model.AuthPolicyURL, KeyTTLDays: fx.env.KeyTTLDays, ConnectorGuides: new(bool)}); err != nil {
		t.Fatal(err)
	}
	settle(t, gw, fx.env.ID)
	got = names()
	for _, n := range []string{"skill__postgres", "skill__connect-your-agent"} {
		if _, ok := got[n]; ok {
			t.Fatalf("%s is still served with the guides switched off", n)
		}
	}
}

// upstreamTools drops the guides and skills from a tool list: a test that
// counts what an upstream exposes is not about the procedures riding along.
func upstreamTools(res *mcp.ListToolsResult) []*mcp.Tool {
	var out []*mcp.Tool
	for _, tl := range res.Tools {
		if !strings.HasPrefix(tl.Name, "skill__") {
			out = append(out, tl)
		}
	}
	return out
}
