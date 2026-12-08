package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// OIDCConfig configures a generic OpenID Connect identity provider
// (Authentik, Authelia, Pocket ID, Keycloak, Okta, Microsoft Entra ID…).
type OIDCConfig struct {
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	DisplayName  string
	Scopes       []string
	HTTPClient   *http.Client
}

// OIDC implements Social for any standard OpenID Connect provider with
// discovery, PKCE (S256), nonce binding, and JWKS signature verification.
type OIDC struct {
	cfg    OIDCConfig
	client *http.Client

	mu        sync.Mutex
	meta      *oidcDiscovery
	metaExp   time.Time
	jwks      []jwkKey
	jwksExp   time.Time
}

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	// RSA
	N string `json:"n"`
	E string `json:"e"`
	// EC
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type oidcAttemptSecret struct {
	Verifier string `json:"v"`
	Nonce    string `json:"n"`
}

// NewOIDC builds a generic OIDC provider. Discovery happens lazily on first use
// so the API still boots if the IdP is temporarily unreachable at startup.
func NewOIDC(cfg OIDCConfig) *OIDC {
	cfg.IssuerURL = strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	if cfg.DisplayName == "" {
		cfg.DisplayName = "SSO"
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "email", "profile"}
	} else if !slices.Contains(cfg.Scopes, "openid") {
		cfg.Scopes = append([]string{"openid"}, cfg.Scopes...)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	return &OIDC{cfg: cfg, client: client}
}

func (o *OIDC) ID() string          { return "oidc" }
func (o *OIDC) DisplayName() string { return o.cfg.DisplayName }

func (o *OIDC) discover(ctx context.Context) (*oidcDiscovery, error) {
	o.mu.Lock()
	if o.meta != nil && time.Now().Before(o.metaExp) {
		m := o.meta
		o.mu.Unlock()
		return m, nil
	}
	o.mu.Unlock()

	wellKnown := o.cfg.IssuerURL + "/.well-known/openid-configuration"
	var m oidcDiscovery
	if err := getJSON(ctx, o.client, wellKnown, &m); err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	if strings.TrimRight(m.Issuer, "/") != o.cfg.IssuerURL {
		return nil, fmt.Errorf("oidc discovery: issuer mismatch (%q != %q)", m.Issuer, o.cfg.IssuerURL)
	}
	if m.AuthorizationEndpoint == "" || m.TokenEndpoint == "" || m.JWKSURI == "" {
		return nil, errors.New("oidc discovery: missing required endpoints")
	}
	o.mu.Lock()
	o.meta = &m
	o.metaExp = time.Now().Add(10 * time.Minute)
	o.mu.Unlock()
	return &m, nil
}

func (o *OIDC) fetchJWKS(ctx context.Context, jwksURI string, force bool) ([]jwkKey, error) {
	o.mu.Lock()
	if !force && len(o.jwks) > 0 && time.Now().Before(o.jwksExp) {
		keys := o.jwks
		o.mu.Unlock()
		return keys, nil
	}
	o.mu.Unlock()

	var doc struct {
		Keys []jwkKey `json:"keys"`
	}
	if err := getJSON(ctx, o.client, jwksURI, &doc); err != nil {
		return nil, fmt.Errorf("oidc jwks: %w", err)
	}
	if len(doc.Keys) == 0 {
		return nil, errors.New("oidc jwks: empty key set")
	}
	o.mu.Lock()
	o.jwks = doc.Keys
	o.jwksExp = time.Now().Add(15 * time.Minute)
	o.mu.Unlock()
	return doc.Keys, nil
}

// Start discovers the IdP and creates an authorization URL with PKCE S256 and nonce.
func (o *OIDC) Start(ctx context.Context, state string) (*Attempt, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	meta, err := o.discover(ctx)
	if err != nil {
		return nil, err
	}
	verifier := randomURLToken(32)
	nonce := randomURLToken(24)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	oc := &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		RedirectURL:  o.cfg.RedirectURL,
		Scopes:       o.cfg.Scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:  meta.AuthorizationEndpoint,
			TokenURL: meta.TokenEndpoint,
		},
	}
	authURL := oc.AuthCodeURL(
		state,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
		oauth2.SetAuthURLParam("nonce", nonce),
	)
	secBytes, _ := json.Marshal(oidcAttemptSecret{Verifier: verifier, Nonce: nonce})
	return &Attempt{
		RedirectURL: authURL,
		Key:         state,
		Secret:      string(secBytes),
	}, nil
}

// Finish exchanges the authorization code (with PKCE verifier), verifies the
// ID token signature & claims via JWKS, and returns the user's profile.
func (o *OIDC) Finish(ctx context.Context, cb Callback) (*SocialProfile, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	meta, err := o.discover(ctx)
	if err != nil {
		return nil, err
	}
	var sec oidcAttemptSecret
	if cb.Secret != "" {
		_ = json.Unmarshal([]byte(cb.Secret), &sec)
	}
	if sec.Verifier == "" || sec.Nonce == "" {
		return nil, errors.New("oidc: missing PKCE/nonce state")
	}

	oc := &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		RedirectURL:  o.cfg.RedirectURL,
		Scopes:       o.cfg.Scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:  meta.AuthorizationEndpoint,
			TokenURL: meta.TokenEndpoint,
		},
	}
	octx := context.WithValue(ctx, oauth2.HTTPClient, o.client)
	tok, err := oc.Exchange(octx, cb.Code, oauth2.SetAuthURLParam("code_verifier", sec.Verifier))
	if err != nil {
		return nil, fmt.Errorf("oidc exchange: %w", err)
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return nil, errors.New("oidc: provider did not return an id_token")
	}
	claims, err := o.verifyIDToken(ctx, meta, rawID, sec.Nonce)
	if err != nil {
		return nil, err
	}

	email := strings.TrimSpace(claims.Email)
	name := strings.TrimSpace(claims.Name)
	verified := claims.EmailVerified
	if (email == "" || name == "") && meta.UserinfoEndpoint != "" && tok.AccessToken != "" {
		ui, err := o.fetchUserinfo(ctx, meta.UserinfoEndpoint, tok.AccessToken)
		if err == nil {
			if ui.Sub != "" && ui.Sub != claims.Sub {
				return nil, errors.New("oidc: userinfo subject mismatch")
			}
			if email == "" {
				email = strings.TrimSpace(ui.Email)
				verified = ui.EmailVerified
			}
			if name == "" {
				name = strings.TrimSpace(ui.Name)
			}
			if name == "" {
				name = strings.TrimSpace(ui.PreferredUsername)
			}
		}
	}
	if email == "" {
		return nil, errors.New("oidc: no email claim returned by identity provider")
	}
	if name == "" {
		name = strings.TrimSpace(claims.PreferredUsername)
	}
	if name == "" {
		if i := strings.Index(email, "@"); i > 0 {
			name = email[:i]
		}
	}
	// Many self-hosted OIDC providers (Authentik, Authelia, Pocket ID) omit
	// email_verified when the directory owns the address; treat an explicit
	// false as unverified and omitted/true as verified.
	isVerified := true
	if verified != nil {
		isVerified = *verified
	}
	domain := claims.HD
	if domain == "" {
		if i := strings.LastIndex(email, "@"); i > 0 {
			domain = strings.ToLower(email[i+1:])
		}
	}
	return &SocialProfile{
		Provider: "oidc",
		UID:      claims.Sub,
		Email:    email,
		Verified: isVerified,
		Name:     name,
		Domain:   domain,
	}, nil
}

type oidcClaims struct {
	Iss               string          `json:"iss"`
	Sub               string          `json:"sub"`
	Aud               json.RawMessage `json:"aud"`
	Azp               string          `json:"azp"`
	Exp               int64           `json:"exp"`
	Nbf               int64           `json:"nbf"`
	Nonce             string          `json:"nonce"`
	Email             string          `json:"email"`
	EmailVerified     *bool           `json:"email_verified"`
	Name              string          `json:"name"`
	PreferredUsername string          `json:"preferred_username"`
	HD                string          `json:"hd"`
}

func (o *OIDC) verifyIDToken(ctx context.Context, meta *oidcDiscovery, rawJWT, expectedNonce string) (*oidcClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return nil, errors.New("oidc: malformed id_token")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("oidc: invalid id_token header")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, errors.New("oidc: invalid id_token header JSON")
	}
	if !isAllowedOIDCAlg(hdr.Alg) {
		return nil, fmt.Errorf("oidc: unsupported id_token alg %q", hdr.Alg)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("oidc: invalid id_token payload")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("oidc: invalid id_token signature")
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	keys, err := o.fetchJWKS(ctx, meta.JWKSURI, false)
	if err != nil {
		return nil, err
	}
	if err := verifyWithJWKS(keys, hdr.Alg, hdr.Kid, signingInput, sigBytes); err != nil {
		// Key rotation fallback: refresh JWKS once and retry.
		fresh, ferr := o.fetchJWKS(ctx, meta.JWKSURI, true)
		if ferr != nil {
			return nil, err
		}
		if err2 := verifyWithJWKS(fresh, hdr.Alg, hdr.Kid, signingInput, sigBytes); err2 != nil {
			return nil, err2
		}
	}

	var claims oidcClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, errors.New("oidc: invalid id_token claims")
	}
	if strings.TrimRight(claims.Iss, "/") != strings.TrimRight(meta.Issuer, "/") {
		return nil, errors.New("oidc: id_token issuer mismatch")
	}
	if claims.Sub == "" {
		return nil, errors.New("oidc: id_token missing sub")
	}
	if !audienceMatches(claims.Aud, claims.Azp, o.cfg.ClientID) {
		return nil, errors.New("oidc: id_token audience mismatch")
	}
	now := time.Now().Unix()
	const skew = 60
	if claims.Exp == 0 || now > claims.Exp+skew {
		return nil, errors.New("oidc: id_token expired")
	}
	if claims.Nbf != 0 && now+skew < claims.Nbf {
		return nil, errors.New("oidc: id_token not yet valid")
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return nil, errors.New("oidc: id_token nonce mismatch")
	}
	return &claims, nil
}

func (o *OIDC) fetchUserinfo(ctx context.Context, endpoint, accessToken string) (*oidcClaims, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	res, err := o.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("userinfo %d", res.StatusCode)
	}
	var c oidcClaims
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func isAllowedOIDCAlg(alg string) bool {
	switch alg {
	case "RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "EdDSA":
		return true
	}
	return false
}

// audienceMatches verifies aud and azp per OIDC Core §3.1.3.7: clientID must
// appear in aud, azp (if present) must equal clientID, and multi-audience
// tokens must specify azp == clientID.
func audienceMatches(raw json.RawMessage, azp, clientID string) bool {
	if azp != "" && azp != clientID {
		return false
	}
	var single string
	if json.Unmarshal(raw, &single) == nil && single != "" {
		return single == clientID
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil && slices.Contains(many, clientID) {
		if len(many) > 1 && azp != clientID {
			return false
		}
		return true
	}
	return false
}

func verifyWithJWKS(keys []jwkKey, alg, kid string, input, sig []byte) error {
	var tried int
	for _, k := range keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if kid != "" && k.Kid != "" && k.Kid != kid {
			continue
		}
		if k.Alg != "" && k.Alg != alg {
			continue
		}
		tried++
		if verifyJWK(k, alg, input, sig) == nil {
			return nil
		}
	}
	if tried == 0 {
		return fmt.Errorf("oidc: no matching JWK for kid=%q alg=%q", kid, alg)
	}
	return errors.New("oidc: id_token signature verification failed")
}

func verifyJWK(k jwkKey, alg string, input, sig []byte) error {
	switch {
	case strings.HasPrefix(alg, "RS") && k.Kty == "RSA":
		pub, err := parseRSAPublicKey(k)
		if err != nil {
			return err
		}
		ch, h := hashForAlg(alg)
		h.Write(input)
		return rsa.VerifyPKCS1v15(pub, ch, h.Sum(nil), sig)

	case strings.HasPrefix(alg, "ES") && k.Kty == "EC":
		pub, keyBytes, err := parseECPublicKey(k)
		if err != nil {
			return err
		}
		if len(sig) != 2*keyBytes {
			return errors.New("invalid ECDSA signature length")
		}
		r := new(big.Int).SetBytes(sig[:keyBytes])
		s := new(big.Int).SetBytes(sig[keyBytes:])
		_, h := hashForAlg(alg)
		h.Write(input)
		if !ecdsa.Verify(pub, h.Sum(nil), r, s) {
			return errors.New("invalid ECDSA signature")
		}
		return nil

	case alg == "EdDSA" && k.Kty == "OKP" && k.Crv == "Ed25519":
		raw, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return errors.New("invalid Ed25519 key")
		}
		if !ed25519.Verify(ed25519.PublicKey(raw), input, sig) {
			return errors.New("invalid Ed25519 signature")
		}
		return nil
	}
	return errors.New("unsupported key/algorithm combination")
}

func hashForAlg(alg string) (crypto.Hash, hash.Hash) {
	switch alg {
	case "RS384", "ES384":
		return crypto.SHA384, sha512.New384()
	case "RS512", "ES512":
		return crypto.SHA512, sha512.New()
	default:
		return crypto.SHA256, sha256.New()
	}
}

func parseRSAPublicKey(k jwkKey) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil || len(nb) == 0 {
		return nil, errors.New("invalid RSA modulus")
	}
	eb, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil || len(eb) == 0 {
		return nil, errors.New("invalid RSA exponent")
	}
	e := 0
	for _, b := range eb {
		e = e<<8 | int(b)
	}
	if e < 3 {
		return nil, errors.New("invalid RSA exponent value")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil
}

func parseECPublicKey(k jwkKey) (*ecdsa.PublicKey, int, error) {
	var curve elliptic.Curve
	var keyBytes int
	switch k.Crv {
	case "P-256":
		curve, keyBytes = elliptic.P256(), 32
	case "P-384":
		curve, keyBytes = elliptic.P384(), 48
	case "P-521":
		curve, keyBytes = elliptic.P521(), 66
	default:
		return nil, 0, errors.New("unsupported EC curve")
	}
	xb, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil {
		return nil, 0, err
	}
	yb, err := base64.RawURLEncoding.DecodeString(k.Y)
	if err != nil {
		return nil, 0, err
	}
	return &ecdsa.PublicKey{
		Curve: curve,
		X:     new(big.Int).SetBytes(xb),
		Y:     new(big.Int).SetBytes(yb),
	}, keyBytes, nil
}

func randomURLToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
