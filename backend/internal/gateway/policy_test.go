package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// postPolicy sends one JSON-RPC request; token, when set, goes in the
// Authorization header. It returns the status and the error message, if any.
func postPolicy(t *testing.T, url, token string) (int, string) {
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
	body, _ := io.ReadAll(res.Body)
	var rpc struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &rpc)
	return res.StatusCode, rpc.Error.Message
}

// setPolicy changes the environment's access policy the way the API does:
// write, then invalidate the gateway caches.
func setPolicy(t *testing.T, gw *Gateway, fx *fixture, policy string) {
	t.Helper()
	ctx := context.Background()
	env := fx.env
	if err := fx.st.UpdateEnvironment(ctx, env.ID, store.EnvSettings{Name: env.Name, ToolPrefixMode: env.ToolPrefixMode, CallTimeoutMs: env.CallTimeoutMs, LogArguments: env.LogArguments,
		AuthPolicy: policy, AllowedCIDRs: env.AllowedCIDRs, KeyTTLDays: env.KeyTTLDays}); err != nil {
		t.Fatal(err)
	}
	InvalidateEnv(ctx, gw.rdb, env.ID)
	gw.resolver.Invalidate("env:" + env.ID) // apply locally too; pub/sub delivery is async
}

func TestAccessPolicy(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	gw.cfg.PublicMCPURL = srv.URL                 // so envURL in messages matches the test server
	pathURL := fx.url                             // /e/<public id>/<token>
	bare := srv.URL + "/e/" + fx.env.PublicID     // token-less endpoint
	access := "exo_at_" + strings.Repeat("a", 32) // an OAuth access token, as the inbound flow mints them
	exp := time.Now().Add(time.Hour)
	if _, err := fx.st.CreateEnvKey(context.Background(), fx.env.ID, nil, "oauth", ids.Hash(access), ids.Prefix(access), "claude-code", nil, nil, &exp); err != nil {
		t.Fatal(err)
	}

	// url (default): the token may travel anywhere.
	if code, msg := postPolicy(t, pathURL, ""); code != 200 {
		t.Fatalf("url policy, token in path: %d %s", code, msg)
	}
	if code, msg := postPolicy(t, bare, fx.token); code != 200 {
		t.Fatalf("url policy, token in header: %d %s", code, msg)
	}

	// header: the path token is refused with an actionable message, the same
	// key in the Authorization header and OAuth tokens pass.
	setPolicy(t, gw, fx, model.AuthPolicyHeader)
	code, msg := postPolicy(t, pathURL, "")
	if code != 401 || !strings.Contains(msg, "Authorization: Bearer") || strings.Contains(msg, fx.token) {
		t.Fatalf("header policy, token in path: %d %q", code, msg)
	}
	if code, msg := postPolicy(t, bare, fx.token); code != 200 {
		t.Fatalf("header policy, token in header: %d %s", code, msg)
	}
	if code, msg := postPolicy(t, bare, access); code != 200 {
		t.Fatalf("header policy, oauth token: %d %s", code, msg)
	}

	// oauth: only OAuth tokens, wherever the plain key is presented.
	setPolicy(t, gw, fx, model.AuthPolicyOAuth)
	for _, tc := range []struct{ url, token string }{{pathURL, ""}, {bare, fx.token}} {
		code, msg := postPolicy(t, tc.url, tc.token)
		if code != 401 || !strings.Contains(msg, "OAuth sign-in") || !strings.Contains(msg, bare) {
			t.Fatalf("oauth policy refuses the plain key (%s): %d %q", tc.url, code, msg)
		}
	}
	if code, msg := postPolicy(t, bare, access); code != 200 {
		t.Fatalf("oauth policy, oauth token: %d %s", code, msg)
	}

	// Back to url: the policy change is live right after invalidation.
	setPolicy(t, gw, fx, model.AuthPolicyURL)
	if code, msg := postPolicy(t, pathURL, ""); code != 200 {
		t.Fatalf("url policy restored: %d %s", code, msg)
	}
}
