// Package oauthclient implements the MCP authorization flow towards upstream
// servers (Linear, Notion, Sentry…): protected-resource discovery, authorization
// server metadata, client registration (pre-registered app, CIMD, DCR as
// fallback), PKCE authorization and token refresh. Exorails is the OAuth
// client; the grant lives in the environment's vault.
package oauthclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// ProtectedResource is RFC 9728 metadata.
type ProtectedResource struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// ServerMeta is RFC 8414 authorization server metadata.
type ServerMeta struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ScopesSupported                   []string `json:"scopes_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	ClientIDMetadataDocSupported      bool     `json:"client_id_metadata_document_supported"`
}

// SupportsDCR reports whether clients can register dynamically.
func (m *ServerMeta) SupportsDCR() bool { return m != nil && m.RegistrationEndpoint != "" }

// PreferredTokenAuth picks how a confidential client should authenticate at
// the token endpoint, from the methods the server advertises.
func (m *ServerMeta) PreferredTokenAuth() string {
	if m == nil || len(m.TokenEndpointAuthMethodsSupported) == 0 {
		return TokenAuthPost
	}
	if slices.Contains(m.TokenEndpointAuthMethodsSupported, "client_secret_post") {
		return TokenAuthPost
	}
	if slices.Contains(m.TokenEndpointAuthMethodsSupported, "client_secret_basic") {
		return TokenAuthBasic
	}
	return TokenAuthNone
}

// Token is the result of a token exchange or refresh.
type Token struct {
	AccessToken  string
	RefreshToken string
	Expiry       time.Time
	Scope        string
}

// Registration kinds.
const (
	KindCIMD   = "cimd"   // our hosted Client ID Metadata Document
	KindDCR    = "dcr"    // registered dynamically at the provider
	KindApp    = "app"    // pre-registered Exorails app (admin)
	KindCustom = "custom" // the customer's own OAuth app
)

// Token endpoint authentication methods.
const (
	TokenAuthPost  = "post"
	TokenAuthBasic = "basic"
	TokenAuthNone  = "none"
)

// Registration is what we know about our client at one AS.
type Registration struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	Kind         string `json:"kind"`
	TokenAuth    string `json:"token_auth,omitempty"` // post | basic | none
}

// StaticLookup returns a pre-registered client for an authorization server,
// or nil.
type StaticLookup func(meta *ServerMeta) *Registration

// Started describes an authorization in flight.
type Started struct {
	AuthorizeURL        string
	State               string
	CodeVerifier        string
	AuthorizationServer string
	// AppIssuer is where the app of a KindApp registration is filed when
	// it is not the authorization server itself (empty otherwise).
	AppIssuer    string
	Resource     string
	Registration Registration
	Scopes       string
}

func client(g *netguard.Guard) *http.Client {
	return &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 20 * time.Second}
}

func getJSON(ctx context.Context, c *http.Client, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Exorails/1 (+https://exorails.net)")
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%d from %s", res.StatusCode, hostOf(u))
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "upstream"
	}
	return p.Host
}

// DiscoverResource finds the protected-resource metadata of an MCP endpoint:
// first the WWW-Authenticate hint, then the well-known locations.
func DiscoverResource(ctx context.Context, g *netguard.Guard, mcpURL string) (*ProtectedResource, error) {
	c := client(g)
	u, err := g.ValidateURL(mcpURL)
	if err != nil {
		return nil, err
	}
	var candidates []string
	// Probe the endpoint unauthenticated to read WWW-Authenticate.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "Exorails/1 (+https://exorails.net)")
	req.Header.Set("Mcp-Method", "server/discover")
	if res, err := c.Do(req); err == nil {
		io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		res.Body.Close()
		if h := res.Header.Get("WWW-Authenticate"); h != "" {
			if m := extractParam(h, "resource_metadata"); m != "" {
				candidates = append(candidates, m)
			}
		}
	}
	base := u.Scheme + "://" + u.Host
	path := strings.TrimSuffix(u.Path, "/")
	if path != "" {
		candidates = append(candidates, base+"/.well-known/oauth-protected-resource"+path)
	}
	candidates = append(candidates, base+"/.well-known/oauth-protected-resource")
	var lastErr error
	for _, cand := range candidates {
		if _, err := g.ValidateURL(cand); err != nil {
			continue
		}
		var pr ProtectedResource
		if err := getJSON(ctx, c, cand, &pr); err == nil && len(pr.AuthorizationServers) > 0 {
			if pr.Resource == "" {
				pr.Resource = u.String()
			}
			return &pr, nil
		} else if err != nil {
			lastErr = err
		}
	}
	// No PRM: assume the MCP host is its own authorization server (common
	// with older servers).
	return &ProtectedResource{Resource: u.String(), AuthorizationServers: []string{base}}, errors.Join(errors.New("no protected resource metadata"), lastErr)
}

func extractParam(header, name string) string {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if i := strings.Index(part, name+"="); i >= 0 {
			v := part[i+len(name)+1:]
			return strings.Trim(v, `" `)
		}
	}
	return ""
}

// DiscoverServer fetches AS metadata for an issuer (RFC 8414, then OIDC).
func DiscoverServer(ctx context.Context, g *netguard.Guard, issuer string) (*ServerMeta, error) {
	c := client(g)
	u, err := g.ValidateURL(issuer)
	if err != nil {
		return nil, err
	}
	base := u.Scheme + "://" + u.Host
	path := strings.TrimSuffix(u.Path, "/")
	candidates := []string{}
	if path != "" {
		candidates = append(candidates, base+"/.well-known/oauth-authorization-server"+path, base+path+"/.well-known/openid-configuration", base+path+"/.well-known/oauth-authorization-server")
	}
	candidates = append(candidates, base+"/.well-known/oauth-authorization-server", base+"/.well-known/openid-configuration")
	var lastErr error
	for _, cand := range candidates {
		var m ServerMeta
		if err := getJSON(ctx, c, cand, &m); err == nil && m.AuthorizationEndpoint != "" && m.TokenEndpoint != "" {
			if m.Issuer == "" {
				m.Issuer = issuer
			}
			return &m, nil
		} else if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		return nil, fmt.Errorf("authorization server metadata not found for %s", hostOf(issuer))
	}
	// Wrapped, so that a caller tells a cancelled request from a refusal.
	return nil, fmt.Errorf("authorization server metadata not found for %s: %w", hostOf(issuer), lastErr)
}

// Discover runs both discoveries for an MCP endpoint.
func Discover(ctx context.Context, g *netguard.Guard, mcpURL string) (*ProtectedResource, *ServerMeta, error) {
	pr, _ := DiscoverResource(ctx, g, mcpURL)
	if pr == nil || len(pr.AuthorizationServers) == 0 {
		return nil, nil, errors.New("could not discover the authorization server")
	}
	meta, err := DiscoverServer(ctx, g, pr.AuthorizationServers[0])
	if err != nil {
		return pr, nil, err
	}
	return pr, meta, nil
}

// RegisterDCR registers a public client dynamically (RFC 7591).
func RegisterDCR(ctx context.Context, g *netguard.Guard, meta *ServerMeta, clientName, redirectURI, clientURI string) (*Registration, error) {
	if meta.RegistrationEndpoint == "" {
		return nil, errors.New("this authorization server does not support dynamic client registration")
	}
	payload, _ := json.Marshal(map[string]any{
		"client_name":                clientName,
		"client_uri":                 clientURI,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"application_type":           "web",
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, meta.RegistrationEndpoint, strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Exorails/1 (+https://exorails.net)")
	res, err := client(g).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("registration refused (%d)", res.StatusCode)
	}
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AuthMethod   string `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ClientID == "" {
		return nil, errors.New("registration response missing client_id")
	}
	reg := &Registration{ClientID: out.ClientID, ClientSecret: out.ClientSecret, Kind: KindDCR}
	if out.ClientSecret != "" {
		// We asked for "none"; a server that hands out a secret anyway tells
		// us how it wants it back, or we follow its metadata.
		switch out.AuthMethod {
		case "client_secret_post":
			reg.TokenAuth = TokenAuthPost
		case "client_secret_basic":
			reg.TokenAuth = TokenAuthBasic
		default:
			reg.TokenAuth = meta.PreferredTokenAuth()
			if reg.TokenAuth == TokenAuthNone {
				reg.TokenAuth = TokenAuthBasic
			}
		}
	}
	return reg, nil
}

// Start prepares an authorization request with PKCE for an MCP endpoint.
// The client identity is picked in this order: a registration we already
// hold, a pre-registered app for the issuer (static), our hosted Client ID
// Metadata Document when the server supports it, dynamic registration.
func Start(ctx context.Context, g *netguard.Guard, mcpURL, redirectURI, cimdURL, clientName string, existing *Registration, static StaticLookup) (*Started, error) {
	pr, meta, err := Discover(ctx, g, mcpURL)
	if err != nil {
		return nil, err
	}
	var reg Registration
	switch {
	case existing != nil && existing.ClientID != "":
		reg = *existing
	case static != nil && static(meta) != nil:
		reg = *static(meta)
		if reg.Kind == "" {
			reg.Kind = KindApp
		}
	case meta.ClientIDMetadataDocSupported && cimdURL != "":
		reg = Registration{ClientID: cimdURL, Kind: KindCIMD, TokenAuth: TokenAuthNone}
	default:
		r, err := RegisterDCR(ctx, g, meta, clientName, redirectURI, strings.TrimSuffix(cimdURL, "/.well-known/oauth-client"))
		if err != nil {
			if meta.RegistrationEndpoint == "" {
				return nil, &NeedsAppError{Issuer: meta.Issuer, Err: err}
			}
			if cimdURL != "" {
				// Last resort: try CIMD anyway; some servers accept it without advertising.
				reg = Registration{ClientID: cimdURL, Kind: KindCIMD, TokenAuth: TokenAuthNone}
			} else {
				return nil, err
			}
		} else {
			reg = *r
		}
	}
	if reg.ClientSecret != "" && (reg.TokenAuth == "" || reg.TokenAuth == TokenAuthNone) {
		reg.TokenAuth = meta.PreferredTokenAuth()
		if reg.TokenAuth == TokenAuthNone {
			reg.TokenAuth = TokenAuthPost
		}
	}
	verifier := randomString(64)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomString(32)
	scopes := strings.Join(pr.ScopesSupported, " ")
	if scopes == "" {
		scopes = strings.Join(meta.ScopesSupported, " ")
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", reg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	q.Set("resource", pr.Resource)
	if scopes != "" {
		q.Set("scope", scopes)
	}
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return &Started{AuthorizeURL: meta.AuthorizationEndpoint + sep + q.Encode(), State: state, CodeVerifier: verifier, AuthorizationServer: meta.Issuer, Resource: pr.Resource, Registration: reg, Scopes: scopes}, nil
}

// Provider is an authorization server used directly rather than through an
// MCP endpoint (Google, Microsoft): the issuer whose OpenID metadata gives
// the endpoints, the scopes to ask for, extra authorization parameters.
type Provider struct {
	Issuer string
	// AppIssuer is the issuer the pre-registered app is filed under when it
	// differs from Issuer (per-tenant login domains, one app).
	AppIssuer string
	Scopes    []string
	Params    map[string]string
}

// AppLookup returns the app registered for an issuer, or nil.
type AppLookup func(issuer string) *Registration

// StartProvider prepares a PKCE authorization request at a provider. Such
// providers register no clients dynamically: the identity is a registration
// we already hold (the customer's own app) or a pre-registered app for the
// issuer. The grant records the configured issuer, not the one the metadata
// advertises: Microsoft's is a per-tenant template that cannot be
// rediscovered at refresh time.
func StartProvider(ctx context.Context, g *netguard.Guard, p Provider, redirectURI string, existing *Registration, apps AppLookup) (*Started, error) {
	meta, err := DiscoverServer(ctx, g, p.Issuer)
	if err != nil {
		return nil, err
	}
	appIssuer := p.AppIssuer
	if appIssuer == "" {
		appIssuer = p.Issuer
	}
	var reg Registration
	switch {
	case existing != nil && existing.ClientID != "":
		reg = *existing
	case apps != nil && apps(appIssuer) != nil:
		reg = *apps(appIssuer)
		if reg.Kind == "" {
			reg.Kind = KindApp
		}
	default:
		return nil, &NeedsAppError{Issuer: appIssuer, Err: errors.New("no OAuth app is registered for this provider")}
	}
	if reg.ClientSecret != "" && (reg.TokenAuth == "" || reg.TokenAuth == TokenAuthNone) {
		reg.TokenAuth = meta.PreferredTokenAuth()
		if reg.TokenAuth == TokenAuthNone {
			reg.TokenAuth = TokenAuthPost
		}
	}
	verifier := randomString(64)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomString(32)
	scopes := strings.Join(p.Scopes, " ")
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", reg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if scopes != "" {
		q.Set("scope", scopes)
	}
	for k, v := range p.Params {
		q.Set(k, v)
	}
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return &Started{AuthorizeURL: meta.AuthorizationEndpoint + sep + q.Encode(), State: state, CodeVerifier: verifier, AuthorizationServer: p.Issuer, AppIssuer: appIssuer, Registration: reg, Scopes: scopes}, nil
}

// NeedsAppError says the provider registers no clients dynamically: an
// OAuth app must be created at the provider and configured (admin or
// customer credentials).
type NeedsAppError struct {
	Issuer string
	Err    error
}

func (e *NeedsAppError) Error() string {
	return "this provider does not register clients automatically; an OAuth app for " + hostOf(e.Issuer) + " is needed"
}

func (e *NeedsAppError) Unwrap() error { return e.Err }

// Exchange trades an authorization code for tokens.
func Exchange(ctx context.Context, g *netguard.Guard, issuer string, reg Registration, code, verifier, redirectURI, resource string) (*Token, error) {
	meta, err := DiscoverServer(ctx, g, issuer)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", reg.ClientID)
	form.Set("code_verifier", verifier)
	if resource != "" {
		form.Set("resource", resource)
	}
	return tokenRequest(ctx, g, meta.TokenEndpoint, reg, form)
}

// Refresh obtains a new access token from a refresh token.
func Refresh(ctx context.Context, g *netguard.Guard, issuer string, reg Registration, refreshToken, resource string) (*Token, error) {
	meta, err := DiscoverServer(ctx, g, issuer)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", reg.ClientID)
	if resource != "" {
		form.Set("resource", resource)
	}
	return tokenRequest(ctx, g, meta.TokenEndpoint, reg, form)
}

func tokenRequest(ctx context.Context, g *netguard.Guard, endpoint string, reg Registration, form url.Values) (*Token, error) {
	auth := reg.TokenAuth
	if reg.ClientSecret != "" && (auth == "" || auth == TokenAuthNone) {
		auth = TokenAuthBasic // registrations recorded before token_auth existed
	}
	if reg.ClientSecret != "" && auth == TokenAuthPost {
		form.Set("client_secret", reg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Exorails/1 (+https://exorails.net)")
	if reg.ClientSecret != "" && auth == TokenAuthBasic {
		req.SetBasicAuth(url.QueryEscape(reg.ClientID), url.QueryEscape(reg.ClientSecret))
	}
	res, err := client(g).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &out)
	if out.AccessToken == "" && strings.Contains(res.Header.Get("Content-Type"), "x-www-form-urlencoded") {
		// GitHub answers form-encoded unless asked for JSON; be lenient.
		if v, err := url.ParseQuery(string(body)); err == nil {
			out.AccessToken, out.RefreshToken, out.Scope, out.Error, out.ErrorDesc = v.Get("access_token"), v.Get("refresh_token"), v.Get("scope"), v.Get("error"), v.Get("error_description")
			fmt.Sscanf(v.Get("expires_in"), "%d", &out.ExpiresIn)
		}
	}
	if res.StatusCode >= 300 || out.AccessToken == "" {
		return nil, &TokenError{Status: res.StatusCode, Code: out.Error, Description: clipDescription(out.ErrorDesc)}
	}
	t := &Token{AccessToken: out.AccessToken, RefreshToken: out.RefreshToken, Scope: out.Scope}
	if out.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}

// TokenError is the token endpoint's refusal: it answered with a status of
// 300 or more, or without an access token. Code is the OAuth error code
// ("invalid_grant"…), empty when the answer carried none. A network or
// context error is never a TokenError: the endpoint did not answer.
type TokenError struct {
	Status      int
	Code        string
	Description string
}

func (e *TokenError) Error() string {
	if e.Code != "" {
		return strings.TrimSpace("token endpoint: " + e.Code + " " + e.Description)
	}
	return fmt.Sprintf("token endpoint: %d", e.Status)
}

// clipDescription bounds what a provider's error description adds to an
// error kept in grants.last_error.
func clipDescription(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)[:n]
}

// ClientMetadataDocument is the CIMD served at our client_id URL.
func ClientMetadataDocument(clientID, name, redirectURI, homepage string) map[string]any {
	return map[string]any{
		"client_id":                  clientID,
		"client_name":                name,
		"client_uri":                 homepage,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"application_type":           "web",
	}
}
