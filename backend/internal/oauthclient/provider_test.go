package oauthclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeOIDC is a provider like Google or Microsoft: OpenID discovery under a
// path, no dynamic registration, a template issuer in the metadata.
func fakeOIDC(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/common/v2.0/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": srv.URL + "/{tenantid}/v2.0", "authorization_endpoint": srv.URL + "/common/oauth2/v2.0/authorize", "token_endpoint": srv.URL + "/common/oauth2/v2.0/token",
			"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"}, "code_challenge_methods_supported": []string{"S256"},
		})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestStartProviderWithApp(t *testing.T) {
	srv := fakeOIDC(t)
	g := &netguard.Guard{AllowPrivate: true}
	issuer := srv.URL + "/common/v2.0"
	p := Provider{Issuer: issuer, Scopes: []string{"offline_access", "https://graph.microsoft.com/Mail.Read"}, Params: map[string]string{"prompt": "select_account"}}
	static := func(iss string) *Registration {
		if iss != issuer {
			t.Fatalf("app lookup got issuer %s", iss)
		}
		return &Registration{ClientID: "entra-app", ClientSecret: "s3cret"}
	}
	st, err := StartProvider(context.Background(), g, p, "https://api.example.test/cb", nil, static)
	if err != nil {
		t.Fatal(err)
	}
	if st.AuthorizationServer != issuer {
		t.Fatalf("the grant must record the configured issuer, got %s", st.AuthorizationServer)
	}
	if st.Registration.Kind != KindApp || st.Registration.TokenAuth != TokenAuthPost || st.Resource != "" {
		t.Fatalf("registration: %+v resource=%q", st.Registration, st.Resource)
	}
	u, _ := url.Parse(st.AuthorizeURL)
	q := u.Query()
	if u.Path != "/common/oauth2/v2.0/authorize" || q.Get("client_id") != "entra-app" || q.Get("scope") != "offline_access https://graph.microsoft.com/Mail.Read" || q.Get("prompt") != "select_account" || q.Get("code_challenge_method") != "S256" || q.Get("state") != st.State || q.Has("resource") {
		t.Fatalf("authorize url: %s", st.AuthorizeURL)
	}
	// The customer's own app wins over the deployment's.
	own := &Registration{ClientID: "own-app", ClientSecret: "own", Kind: KindCustom, TokenAuth: TokenAuthPost}
	st, err = StartProvider(context.Background(), g, p, "https://api.example.test/cb", own, static)
	if err != nil || st.Registration.ClientID != "own-app" || st.Registration.Kind != KindCustom {
		t.Fatalf("own app: %v %+v", err, st.Registration)
	}
	// A per-tenant issuer with one app filed under a common one (Salesforce).
	tenant := Provider{Issuer: srv.URL + "/common/v2.0", AppIssuer: "https://login.example.test"}
	st, err = StartProvider(context.Background(), g, tenant, "https://api.example.test/cb", nil, func(iss string) *Registration {
		if iss != "https://login.example.test" {
			return nil
		}
		return &Registration{ClientID: "global-app", ClientSecret: "s"}
	})
	if err != nil || st.Registration.ClientID != "global-app" || st.AppIssuer != "https://login.example.test" || st.AuthorizationServer != tenant.Issuer {
		t.Fatalf("app issuer: %v %+v", err, st)
	}
}

func TestStartProviderNeedsApp(t *testing.T) {
	srv := fakeOIDC(t)
	g := &netguard.Guard{AllowPrivate: true}
	_, err := StartProvider(context.Background(), g, Provider{Issuer: srv.URL + "/common/v2.0"}, "https://api.example.test/cb", nil, func(string) *Registration { return nil })
	var na *NeedsAppError
	if err == nil || !errors.As(err, &na) {
		t.Fatalf("expected NeedsAppError, got %v", err)
	}
	if _, err := StartProvider(context.Background(), g, Provider{Issuer: srv.URL + "/nowhere"}, "https://api.example.test/cb", nil, nil); err == nil || !strings.Contains(err.Error(), "metadata not found") {
		t.Fatalf("unknown issuer: %v", err)
	}
}
