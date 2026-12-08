package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
)

// An expired URL answers 401 with a dated message that points to the
// dashboard, not the generic "unknown URL" one.
func TestGatewayExpiredURL(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()
	sess := connect(t, fx.url)
	if _, err := sess.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	key, err := fx.st.EnvKeyByHash(ctx, ids.Hash(fx.token))
	if err != nil {
		t.Fatal(err)
	}
	past := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if err := fx.st.SetEnvKeyExpiry(ctx, key.ID, &past); err != nil {
		t.Fatal(err)
	}
	// What the API does after re-timing: drop the cached key everywhere.
	InvalidateToken(ctx, gw.rdb, key.TokenHash)
	gw.resolver.Invalidate("token:" + key.TokenHash)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/e/"+fx.env.PublicID+"/"+fx.token, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired token: %d %s", res.StatusCode, body)
	}
	for _, want := range []string{"expired on 1 March 2026", "dashboard"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("message lacks %q: %s", want, body)
		}
	}
	if got := res.Header.Get("WWW-Authenticate"); !strings.Contains(got, "expired") {
		t.Fatalf("WWW-Authenticate: %q", got)
	}
}
