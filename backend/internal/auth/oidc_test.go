package auth

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOIDC_EndToEndRS256AndEdDSA(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var (
		issuer       string
		wantChallenge string
		wantNonce    string
		useEdDSA     bool
		tamperNonce  bool
	)

	signJWT := func(claims map[string]any) string {
		var hdr map[string]any
		if useEdDSA {
			hdr = map[string]any{"alg": "EdDSA", "kid": "ed-1", "typ": "JWT"}
		} else {
			hdr = map[string]any{"alg": "RS256", "kid": "rsa-1", "typ": "JWT"}
		}
		hb, _ := json.Marshal(hdr)
		pb, _ := json.Marshal(claims)
		input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
		var sig []byte
		if useEdDSA {
			sig = ed25519.Sign(edPriv, []byte(input))
		} else {
			h := sha256.Sum256([]byte(input))
			sig, _ = rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, h[:])
		}
		return input + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 issuer,
				"authorization_endpoint": issuer + "/authorize",
				"token_endpoint":         issuer + "/token",
				"userinfo_endpoint":      issuer + "/userinfo",
				"jwks_uri":               issuer + "/jwks",
			})
		case "/jwks":
			eBytes := big.NewInt(int64(rsaKey.PublicKey.E)).Bytes()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{
					{
						"kty": "RSA", "use": "sig", "kid": "rsa-1", "alg": "RS256",
						"n": base64.RawURLEncoding.EncodeToString(rsaKey.PublicKey.N.Bytes()),
						"e": base64.RawURLEncoding.EncodeToString(eBytes),
					},
					{
						"kty": "OKP", "use": "sig", "kid": "ed-1", "alg": "EdDSA", "crv": "Ed25519",
						"x": base64.RawURLEncoding.EncodeToString(edPub),
					},
				},
			})
		case "/token":
			_ = r.ParseForm()
			verifier := r.FormValue("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			if gotChallenge != wantChallenge {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			nonce := wantNonce
			if tamperNonce {
				nonce = "wrong-nonce"
			}
			idTok := signJWT(map[string]any{
				"iss":            issuer,
				"sub":            "user-42",
				"aud":            "exorails-client",
				"exp":            time.Now().Add(5 * time.Minute).Unix(),
				"nonce":          nonce,
				"email":          "alice@acme.corp",
				"email_verified": true,
				"name":           "Alice Doe",
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tok-123",
				"token_type":   "Bearer",
				"id_token":     idTok,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer idp.Close()
	issuer = idp.URL

	p := NewOIDC(OIDCConfig{
		IssuerURL:    issuer,
		ClientID:     "exorails-client",
		ClientSecret: "testtesttest",
		RedirectURL:  "https://api.example.com/v1/auth/oidc/callback",
		DisplayName:  "Authentik",
		HTTPClient:   idp.Client(),
	})

	// 1. RS256 happy path.
	att, err := p.Start(context.Background(), "state-1")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	u, _ := url.Parse(att.RedirectURL)
	wantChallenge = u.Query().Get("code_challenge")
	wantNonce = u.Query().Get("nonce")
	if wantChallenge == "" || wantNonce == "" || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing PKCE/nonce params in %s", att.RedirectURL)
	}
	prof, err := p.Finish(context.Background(), Callback{Code: "code-1", Secret: att.Secret})
	if err != nil {
		t.Fatalf("Finish RS256: %v", err)
	}
	if prof.Provider != "oidc" || prof.UID != "user-42" || prof.Email != "alice@acme.corp" || prof.Name != "Alice Doe" || !prof.Verified || prof.Domain != "acme.corp" {
		t.Fatalf("unexpected profile: %+v", prof)
	}

	// 2. EdDSA happy path.
	useEdDSA = true
	att2, err := p.Start(context.Background(), "state-2")
	if err != nil {
		t.Fatalf("Start EdDSA: %v", err)
	}
	u2, _ := url.Parse(att2.RedirectURL)
	wantChallenge = u2.Query().Get("code_challenge")
	wantNonce = u2.Query().Get("nonce")
	if _, err := p.Finish(context.Background(), Callback{Code: "code-2", Secret: att2.Secret}); err != nil {
		t.Fatalf("Finish EdDSA: %v", err)
	}

	// 3. Nonce mismatch must be rejected.
	tamperNonce = true
	if _, err := p.Finish(context.Background(), Callback{Code: "code-3", Secret: att2.Secret}); err == nil || !strings.Contains(err.Error(), "nonce") {
		t.Fatalf("expected nonce error, got %v", err)
	}

	// 4. Multi-audience ID token without matching azp must be rejected (OIDC Core §3.1.3.7).
	if audienceMatches(json.RawMessage(`["exorails-client","other-app"]`), "", "exorails-client") {
		t.Fatal("multi-audience without azp must be rejected")
	}
	if audienceMatches(json.RawMessage(`["exorails-client","other-app"]`), "other-app", "exorails-client") {
		t.Fatal("multi-audience with wrong azp must be rejected")
	}
	if !audienceMatches(json.RawMessage(`["exorails-client","other-app"]`), "exorails-client", "exorails-client") {
		t.Fatal("multi-audience with matching azp should succeed")
	}
}
