package oauthclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// tokenServer is an authorization server whose token endpoint answers what
// the test sets.
func tokenServer(t *testing.T, answer func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) { answer(w) })
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// Every answer of the token endpoint that is not a token is a TokenError
// carrying the status and the OAuth code, so that callers classify it
// without reading strings.
func TestTokenErrors(t *testing.T) {
	g := &netguard.Guard{AllowPrivate: true}
	reg := Registration{ClientID: "client", Kind: KindApp}
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		code         string
		wantInString string
	}{
		{"google revoked", 400, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`, "invalid_grant", "invalid_grant Token has been expired or revoked."},
		{"github with a 200", 200, `{"error":"bad_refresh_token","error_description":"The refresh token passed is incorrect or expired."}`, "bad_refresh_token", "bad_refresh_token"},
		{"hubspot without a code", 400, `{"status":"BAD_REFRESH_TOKEN","message":"missing or unknown refresh token"}`, "", "token endpoint: 400"},
		{"outage", 503, ``, "", "token endpoint: 503"},
		{"throttled", 429, `{"error":"slow_down"}`, "slow_down", "slow_down"},
		{"no access token", 200, `{}`, "", "token endpoint: 200"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := tokenServer(t, func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := Refresh(context.Background(), g, srv.URL, reg, "refresh-token", "")
			var te *TokenError
			if !errors.As(err, &te) {
				t.Fatalf("expected a TokenError, got %T %v", err, err)
			}
			if te.Status != tc.status || te.Code != tc.code {
				t.Fatalf("got status %d code %q", te.Status, te.Code)
			}
			if !strings.Contains(err.Error(), tc.wantInString) {
				t.Fatalf("message %q lacks %q", err.Error(), tc.wantInString)
			}
		})
	}
}

// A description is bounded: it is kept in the grant's last error.
func TestTokenErrorDescriptionIsBounded(t *testing.T) {
	srv := tokenServer(t, func(w http.ResponseWriter) {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": strings.Repeat("é", 2000)})
	})
	_, err := Refresh(context.Background(), &netguard.Guard{AllowPrivate: true}, srv.URL, Registration{ClientID: "client"}, "refresh-token", "")
	var te *TokenError
	if !errors.As(err, &te) || len([]rune(te.Description)) > 301 {
		t.Fatalf("description not bounded: %d runes", len([]rune(te.Description)))
	}
}

// When the endpoint does not answer, the error is not a TokenError: the
// network and the caller's context speak for themselves.
func TestTokenEndpointUnreachable(t *testing.T) {
	g := &netguard.Guard{AllowPrivate: true}
	srv := tokenServer(t, func(w http.ResponseWriter) { w.WriteHeader(200) })
	issuer := srv.URL
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Refresh(ctx, g, issuer, Registration{ClientID: "client"}, "refresh-token", "")
	var te *TokenError
	if err == nil || errors.As(err, &te) || !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled request: %T %v", err, err)
	}
	srv.Close()
	_, err = Refresh(context.Background(), g, issuer, Registration{ClientID: "client"}, "refresh-token", "")
	if err == nil || errors.As(err, &te) {
		t.Fatalf("an unreachable endpoint: %T %v", err, err)
	}
}
