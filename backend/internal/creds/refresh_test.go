package creds_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// refreshFixture is one shared OAuth grant whose access token has expired,
// in front of an authorization server whose token endpoint answers what the
// test sets.
type refreshFixture struct {
	st      *store.Store
	r       *creds.Resolver
	env     *model.Environment
	ts      *model.ToolServer
	dek     []byte
	calls   atomic.Int32
	answer  atomic.Value // func(http.ResponseWriter)
	srv     *httptest.Server
	expired chan string
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	t.Helper()
	ctx := context.Background()
	_, st := testutil.DB(t)
	v := testutil.Vault(t)
	f := &refreshFixture{st: st, expired: make(chan string, 4)}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.answer.Load().(func(http.ResponseWriter))(w)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	f.answer.Store(func(w http.ResponseWriter) { tokenAnswer(w, "new-access", "new-refresh") })

	user, err := st.CreateUser(ctx, "marie@acme.fr", "Marie", nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Acme", "team", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	envID := ids.NewString()
	wrapped, version, err := v.NewDEK(envID)
	if err != nil {
		t.Fatal(err)
	}
	if f.env, err = st.InsertEnvironment(ctx, envID, org.ID, "Compta", "compta", wrapped, version); err != nil {
		t.Fatal(err)
	}
	if f.ts, err = st.CreateToolServer(ctx, store.NewToolServer{EnvID: envID, Alias: "linear", Label: "Linear", URL: f.srv.URL + "/mcp", AuthMode: model.AuthOAuth}); err != nil {
		t.Fatal(err)
	}
	if f.dek, err = v.UnwrapDEK(envID, wrapped, version); err != nil {
		t.Fatal(err)
	}
	f.r = creds.New(v, &netguard.Guard{AllowPrivate: true}, st, testutil.Redis(t))
	f.r.OnGrantExpired = func(g *model.OAuthGrant, reason string) { f.expired <- reason }

	g := &model.OAuthGrant{ToolServerID: f.ts.ID, EnvID: envID, AuthorizationServer: f.srv.URL, ClientID: "client", ClientMetadata: json.RawMessage(`{"kind":"dcr"}`), Status: "active"}
	past := time.Now().Add(-time.Minute)
	g.ExpiresAt = &past
	g.AccessTokenEnc = f.seal(t, g, "access", "old-access")
	g.RefreshTokenEnc = f.seal(t, g, "refresh", "old-refresh")
	if err := st.UpsertGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *refreshFixture) seal(t *testing.T, g *model.OAuthGrant, kind, value string) []byte {
	t.Helper()
	ct, err := vault.EncryptSecret(f.dek, f.env.ID, g.Label(kind), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return ct
}

// material reads the grant the way a caller holds it.
func (f *refreshFixture) material(t *testing.T) *creds.Material {
	t.Helper()
	g, err := f.st.GrantByToolServer(context.Background(), f.ts.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &creds.Material{Server: *f.ts, Grant: g}
}

func (f *refreshFixture) status(t *testing.T) string {
	t.Helper()
	g, err := f.st.GrantByToolServer(context.Background(), f.ts.ID)
	if err != nil {
		t.Fatal(err)
	}
	return g.Status
}

func tokenAnswer(w http.ResponseWriter, access, refresh string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": 3600})
}

func errorAnswer(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// Only a permanent refusal of the token endpoint expires a grant; the
// customer then gets the "authorize again" email.
func TestRefreshPermanentRefusalExpires(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"invalid_grant":        errorAnswer(400, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`),
		"interaction":          errorAnswer(400, `{"error":"interaction_required"}`),
		"github with a 200":    errorAnswer(200, `{"error":"bad_refresh_token"}`),
		"a 401 without code":   errorAnswer(401, ``),
		"a 400 without code":   errorAnswer(400, `{"status":"BAD_REFRESH_TOKEN"}`),
		"invalid_client (401)": errorAnswer(401, `{"error":"invalid_client"}`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t)
			f.answer.Store(answer)
			_, err := f.r.AccessToken(context.Background(), f.env, f.material(t))
			if !errors.Is(err, creds.ErrGrantExpired) || errors.Is(err, creds.ErrCredentialUnavailable) {
				t.Fatalf("expected ErrGrantExpired, got %v", err)
			}
			select {
			case <-f.expired:
			case <-time.After(5 * time.Second):
				t.Fatal("the admins were not told")
			}
			if s := f.status(t); s != "expired" {
				t.Fatalf("grant status %q", s)
			}
		})
	}
}

// Anything that may pass leaves the grant active: a deploy cancelling the
// request, a network error, an outage, throttling, a transient OAuth code.
func TestRefreshTransientFailureKeepsTheGrant(t *testing.T) {
	cases := map[string]func(f *refreshFixture) context.Context{
		"outage": func(f *refreshFixture) context.Context {
			f.answer.Store(errorAnswer(503, ``))
			return context.Background()
		},
		"throttled": func(f *refreshFixture) context.Context {
			f.answer.Store(errorAnswer(429, `{"error":"slow_down"}`))
			return context.Background()
		},
		"temporarily_unavailable": func(f *refreshFixture) context.Context {
			f.answer.Store(errorAnswer(400, `{"error":"temporarily_unavailable"}`))
			return context.Background()
		},
		"server_error": func(f *refreshFixture) context.Context {
			f.answer.Store(errorAnswer(500, `{"error":"server_error"}`))
			return context.Background()
		},
		"cancelled": func(f *refreshFixture) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		},
		"network": func(f *refreshFixture) context.Context {
			f.srv.CloseClientConnections()
			f.srv.Listener.Close()
			return context.Background()
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t)
			m := f.material(t)
			ctx := setup(f)
			_, err := f.r.AccessToken(ctx, f.env, m)
			if !errors.Is(err, creds.ErrCredentialUnavailable) || errors.Is(err, creds.ErrGrantExpired) {
				t.Fatalf("expected ErrCredentialUnavailable, got %v", err)
			}
			select {
			case reason := <-f.expired:
				t.Fatalf("the grant was expired: %s", reason)
			case <-time.After(300 * time.Millisecond):
			}
			if s := f.status(t); s != "active" {
				t.Fatalf("grant status %q", s)
			}
		})
	}
}

// A refreshed token is stored and served from the vault afterwards.
func TestRefreshStoresTheNewToken(t *testing.T) {
	f := newRefreshFixture(t)
	tok, err := f.r.AccessToken(context.Background(), f.env, f.material(t))
	if err != nil || tok != "new-access" {
		t.Fatalf("refresh: %q %v", tok, err)
	}
	tok, err = f.r.AccessToken(context.Background(), f.env, f.material(t))
	if err != nil || tok != "new-access" || f.calls.Load() != 1 {
		t.Fatalf("the live token must be reused: %q %v calls=%d", tok, err, f.calls.Load())
	}
}

// ForceRefresh skips a token that has not expired (the provider refused
// it), but returns the one another process stored meanwhile instead of
// asking the provider again.
func TestForceRefresh(t *testing.T) {
	ctx := context.Background()
	f := newRefreshFixture(t)
	// A live token: AccessToken would return it as is.
	if _, err := f.r.AccessToken(ctx, f.env, f.material(t)); err != nil {
		t.Fatal(err)
	}
	held := f.material(t)
	f.answer.Store(func(w http.ResponseWriter) { tokenAnswer(w, "forced-access", "forced-refresh") })
	tok, err := f.r.ForceRefresh(ctx, f.env, held)
	if err != nil || tok != "forced-access" || f.calls.Load() != 2 {
		t.Fatalf("forced refresh: %q %v calls=%d", tok, err, f.calls.Load())
	}

	// Another process refreshed after this one read the grant.
	stale := f.material(t)
	g, _ := f.st.GrantByToolServer(ctx, f.ts.ID)
	later := time.Now().Add(time.Hour)
	if err := f.st.SetGrantTokens(ctx, g.ID, f.seal(t, g, "access", "someone-else"), nil, &later, "active", ""); err != nil {
		t.Fatal(err)
	}
	tok, err = f.r.ForceRefresh(ctx, f.env, stale)
	if err != nil || tok != "someone-else" || f.calls.Load() != 2 {
		t.Fatalf("the other process's token: %q %v calls=%d", tok, err, f.calls.Load())
	}

	// Forced and refused for good: the grant expires like any refresh.
	f.answer.Store(errorAnswer(400, `{"error":"invalid_grant"}`))
	if _, err := f.r.ForceRefresh(ctx, f.env, f.material(t)); !errors.Is(err, creds.ErrGrantExpired) {
		t.Fatalf("forced refusal: %v", err)
	}
}
