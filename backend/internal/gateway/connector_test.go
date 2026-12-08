package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// TestGatewayRunsConnectorTools adds a Redis connector to the environment
// and calls it through the MCP endpoint: the gateway opens the connection
// itself with the vaulted URL, no upstream MCP server involved.
func TestGatewayRunsConnectorTools(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	mr := miniredis.RunT(t)
	mr.Set("feature:flag", "on")
	ctx := context.Background()

	// The Redis URL is a secret of the environment.
	dek, _ := gw.creds.Vault.UnwrapDEK(fx.env.ID, fx.env.DEKWrapped, fx.env.KeyVersion)
	ct, _ := vault.EncryptSecret(dek, fx.env.ID, "REDIS_URL", []byte("redis://"+mr.Addr()))
	user, _ := fx.st.UserByEmail(ctx, "mara@lindqvist.dev")
	sec, err := fx.st.CreateSecret(ctx, fx.env.ID, "REDIS_URL", ct, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := connectors.Get("redis")
	cfg, _ := c.Validate(connectors.Config{"readOnly": true})
	cfgJSON, _ := json.Marshal(cfg)
	typ := "redis"
	ts, err := fx.st.CreateToolServer(ctx, store.NewToolServer{EnvID: fx.env.ID, Alias: "cache", Label: "Redis", AuthMode: model.AuthConnector, SecretID: &sec.ID, Kind: model.KindConnector, Connector: &typ, ConnectorConfig: cfgJSON})
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetToolServerProbe(ctx, ts.ID, model.ToolStatusOK, "", c.Tools(cfg)); err != nil {
		t.Fatal(err)
	}
	_ = fx.st.BumpEnvConfig(ctx, fx.env.ID)
	gw.resolver.Invalidate("env:" + fx.env.ID)

	sess := connect(t, fx.url)
	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
		if strings.Contains(tl.Name, "cache__") && tl.Annotations == nil {
			t.Fatalf("connector tools carry annotations: %s", tl.Name)
		}
	}
	if !names["cache__get"] || !names["cache__scan"] || names["cache__set"] {
		t.Fatalf("connector tools: %v", names)
	}

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "cache__get", Arguments: map[string]any{"key": "feature:flag"}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError || !strings.Contains(text, `"on"`) {
		t.Fatalf("get through the gateway: %v %s", res.IsError, text)
	}
	if strings.Contains(text, mr.Addr()) {
		t.Fatalf("result leaks the Redis address: %s", text)
	}
	// A write on a read-only connector is refused at the tool level.
	res, _ = sess.CallTool(ctx, &mcp.CallToolParams{Name: "cache__command", Arguments: map[string]any{"args": []string{"SET", "x", "1"}}})
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "read-only") {
		t.Fatalf("read-only enforcement: %+v", res)
	}

	// The call log records the connector call like any other.
	deadline := time.Now().Add(5 * time.Second)
	for {
		calls, _ := fx.st.Calls(ctx, store.CallFilter{EnvID: fx.env.ID, Limit: 10})
		names := map[string]bool{}
		for _, c := range calls {
			names[c.ToolName] = true
		}
		if names["cache__get"] && names["cache__command"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("connector calls not logged: %v", names)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The session pool holds one live connection for the server.
	gw.conns.mu.Lock()
	n := len(gw.conns.entries)
	gw.conns.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected one pooled connector session, got %d", n)
	}
	gw.conns.dropEnv(fx.env.ID)
	gw.conns.mu.Lock()
	n = len(gw.conns.entries)
	gw.conns.mu.Unlock()
	if n != 0 {
		t.Fatalf("dropEnv should close sessions, %d left", n)
	}
}
