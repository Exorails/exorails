package oauthclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeProvider is an authorization server without dynamic client
// registration that wants client_secret_post, like Slack or HubSpot.
func fakeProvider(t *testing.T) (*httptest.Server, *[]url.Values) {
	t.Helper()
	var tokenCalls []url.Values
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
		w.WriteHeader(401)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"resource": srv.URL + "/mcp", "authorization_servers": []string{srv.URL}, "scopes_supported": []string{"chat:write"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token",
			"token_endpoint_auth_methods_supported": []string{"client_secret_post"}, "code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		tokenCalls = append(tokenCalls, r.PostForm)
		if r.PostForm.Get("client_id") != "app-123" || r.PostForm.Get("client_secret") != "s3cret" {
			w.WriteHeader(401)
			json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "xoxp-token", "refresh_token": "xoxe-refresh", "expires_in": 3600, "token_type": "Bearer"})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &tokenCalls
}

func TestStartWithPreRegisteredApp(t *testing.T) {
	srv, calls := fakeProvider(t)
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()

	// Without an app the provider cannot be used: no DCR, no CIMD.
	_, err := Start(ctx, g, srv.URL+"/mcp", "http://api.test/cb", "http://api.test/.well-known/oauth-client", "Exorails", nil, nil)
	var na *NeedsAppError
	if err == nil || !asNeedsApp(err, &na) {
		t.Fatalf("expected NeedsAppError, got %v", err)
	}

	// With a static app the flow starts and the token endpoint gets the
	// secret in the body (client_secret_post), as advertised.
	static := func(meta *ServerMeta) *Registration {
		if meta.Issuer != srv.URL {
			return nil
		}
		return &Registration{ClientID: "app-123", ClientSecret: "s3cret", Kind: KindApp, TokenAuth: meta.PreferredTokenAuth()}
	}
	started, err := Start(ctx, g, srv.URL+"/mcp", "http://api.test/cb", "http://api.test/.well-known/oauth-client", "Exorails", nil, static)
	if err != nil {
		t.Fatal(err)
	}
	if started.Registration.Kind != KindApp || started.Registration.TokenAuth != TokenAuthPost {
		t.Fatalf("registration: %+v", started.Registration)
	}
	if !strings.Contains(started.AuthorizeURL, "client_id=app-123") || !strings.Contains(started.AuthorizeURL, "code_challenge_method=S256") || !strings.Contains(started.AuthorizeURL, "scope=chat%3Awrite") {
		t.Fatalf("authorize url: %s", started.AuthorizeURL)
	}
	tok, err := Exchange(ctx, g, started.AuthorizationServer, started.Registration, "code-1", started.CodeVerifier, "http://api.test/cb", started.Resource)
	if err != nil || tok.AccessToken != "xoxp-token" || tok.RefreshToken != "xoxe-refresh" || tok.Expiry.IsZero() {
		t.Fatalf("exchange: %v %+v", err, tok)
	}
	got := (*calls)[len(*calls)-1]
	if got.Get("client_secret") != "s3cret" || got.Get("code_verifier") != started.CodeVerifier || got.Get("grant_type") != "authorization_code" {
		t.Fatalf("token form: %v", got)
	}
	// Refresh reuses the same registration.
	tok2, err := Refresh(ctx, g, started.AuthorizationServer, started.Registration, tok.RefreshToken, started.Resource)
	if err != nil || tok2.AccessToken == "" {
		t.Fatalf("refresh: %v", err)
	}
	if got := (*calls)[len(*calls)-1]; got.Get("grant_type") != "refresh_token" || got.Get("client_secret") != "s3cret" {
		t.Fatalf("refresh form: %v", got)
	}
	// Legacy registrations without token_auth still authenticate (Basic).
	legacy := Registration{ClientID: "app-123", ClientSecret: "s3cret", Kind: KindDCR}
	if _, err := Exchange(ctx, g, started.AuthorizationServer, legacy, "code-2", "v", "http://api.test/cb", ""); err == nil {
		t.Fatal("basic auth should not satisfy a post-only provider")
	}
}

func asNeedsApp(err error, target **NeedsAppError) bool {
	for err != nil {
		if e, ok := err.(*NeedsAppError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
