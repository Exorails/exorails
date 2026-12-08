package gateway

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestCachedConfigurationKeepsItsCredentials pins the invariant that broke
// production: the model types hide their crypto material from JSON, and the
// configuration cache serializes those same types into Redis. A replica that
// answers from that cache must still be able to inject the credential, or
// every secret-backed server fails as soon as the short in-process entry
// lapses — which reads as an authorization problem and is not one.
func TestCachedConfigurationKeepsItsCredentials(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()

	// First call: the configuration is assembled from the database, then
	// written to Redis.
	sess := connect(t, fx.url)
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "echo_auth", Arguments: map[string]any{"q": "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; text != "auth=Bearer ghp_supersecret123" {
		t.Fatalf("first call: %q", text)
	}

	// Drop the in-process entry, the way its fifteen seconds lapsing would.
	// The next resolution has to come back through Redis.
	gw.resolver.mu.Lock()
	delete(gw.resolver.envs, fx.env.ID)
	gw.resolver.mu.Unlock()
	if _, ok := gw.resolver.envs[fx.env.ID]; ok {
		t.Fatal("local cache still warm")
	}

	cfg, err := gw.resolver.env(ctx, fx.env.ID)
	if err != nil {
		t.Fatalf("configuration from the cache: %v", err)
	}
	if len(cfg.Env.DEKWrapped) == 0 || cfg.Env.KeyVersion == 0 {
		t.Fatal("cached environment came back without its wrapped key")
	}
	for _, sc := range cfg.Servers {
		if sc.Secret != nil && len(sc.Secret.Ciphertext) == 0 {
			t.Fatalf("cached secret %s came back without its ciphertext", sc.Secret.Name)
		}
		for _, e := range sc.Extra {
			if len(e.Ciphertext) == 0 {
				t.Fatalf("cached extra secret %s came back without its ciphertext", e.Name)
			}
		}
		if sc.Grant != nil && len(sc.Grant.AccessTokenEnc) == 0 {
			t.Fatalf("cached grant for %s came back without its token", sc.Server.Alias)
		}
	}

	// And the call itself still authenticates.
	sess2 := connect(t, fx.url)
	res, err = sess2.CallTool(ctx, &mcp.CallToolParams{Name: "echo_auth", Arguments: map[string]any{"q": "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; text != "auth=Bearer ghp_supersecret123" {
		t.Fatalf("call served from the cache lost the credential: %q", text)
	}
}
