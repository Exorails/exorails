package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// Inbound OAuth 2.1: the gateway is the authorization server for MCP clients
// that connect to an environment URL without its token
// (https://mcp.exorails.net/e/<public id>). Discovery follows RFC 9728 / 8414,
// registration accepts Client ID Metadata Documents and dynamic registration,
// authorization uses PKCE and the consent screen of the dashboard, and the
// tokens issued are environment keys of kind "oauth".

const (
	accessTokenTTL  = 24 * time.Hour
	refreshTokenTTL = 90 * 24 * time.Hour
	codeTTL         = 10 * time.Minute
	refreshPrefix   = "exo_rt_"
)

func (g *Gateway) oauthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", g.prm)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/e/{env}", g.prm)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", g.asMetadata)
	mux.HandleFunc("GET /.well-known/openid-configuration", g.asMetadata)
	mux.HandleFunc("POST /oauth/register", g.register)
	mux.HandleFunc("GET /oauth/authorize", g.authorize)
	mux.HandleFunc("POST /oauth/token", g.token)
	mux.HandleFunc("OPTIONS /oauth/{rest...}", g.oauthPreflight)
	mux.HandleFunc("OPTIONS /.well-known/{rest...}", g.oauthPreflight)
}

func (g *Gateway) resourceURL(envID string) string {
	if envID == "" {
		return g.cfg.PublicMCPURL
	}
	return g.cfg.PublicMCPURL + "/e/" + envID
}

// prmURL is the protected-resource metadata URL of an environment.
func (g *Gateway) prmURL(envID string) string {
	return g.cfg.PublicMCPURL + "/.well-known/oauth-protected-resource/e/" + envID
}

func corsHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Mcp-Protocol-Version")
}

func (g *Gateway) oauthPreflight(w http.ResponseWriter, r *http.Request) {
	corsHeaders(w)
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gateway) prm(w http.ResponseWriter, r *http.Request) {
	corsHeaders(w)
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, 200, map[string]any{
		"resource":                 g.resourceURL(r.PathValue("env")),
		"authorization_servers":    []string{g.cfg.PublicMCPURL},
		"scopes_supported":         []string{"mcp"},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Exorails",
		"resource_documentation":   g.cfg.PublicWebURL + "/docs/clients",
	})
}

func (g *Gateway) asMetadata(w http.ResponseWriter, r *http.Request) {
	corsHeaders(w)
	w.Header().Set("Cache-Control", "public, max-age=300")
	base := g.cfg.PublicMCPURL
	writeJSON(w, 200, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"response_modes_supported":              []string{"query"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      []string{"mcp"},
		"client_id_metadata_document_supported": true,
		"service_documentation":                 g.cfg.PublicWebURL + "/docs/clients",
	})
}

// ---- Client registration ----

type clientMetadata struct {
	ClientID                string   `json:"client_id,omitempty"`
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	ApplicationType         string   `json:"application_type,omitempty"`
	Scope                   string   `json:"scope,omitempty"`
}

// validRedirect accepts https URLs and loopback http URLs (CLI clients).
func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	if u.Scheme == "https" {
		return host != ""
	}
	if u.Scheme == "http" {
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

func (g *Gateway) register(w http.ResponseWriter, r *http.Request) {
	corsHeaders(w)
	var md clientMetadata
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&md); err != nil {
		oauthError(w, 400, "invalid_client_metadata", "unreadable registration request")
		return
	}
	if len(md.RedirectURIs) == 0 {
		oauthError(w, 400, "invalid_redirect_uri", "redirect_uris is required")
		return
	}
	for _, u := range md.RedirectURIs {
		if !validRedirect(u) {
			oauthError(w, 400, "invalid_redirect_uri", "redirect URIs must be https, or http on localhost")
			return
		}
	}
	if md.ClientName == "" {
		md.ClientName = "MCP client"
	}
	id := "exo_client_" + hex.EncodeToString(ids.RandomBytes(12))
	uris, _ := json.Marshal(md.RedirectURIs)
	meta, _ := json.Marshal(md)
	if err := g.st.UpsertOAuthClient(r.Context(), &model.OAuthClient{ID: id, Name: md.ClientName, Kind: "dcr", RedirectURIs: uris, Metadata: meta}); err != nil {
		oauthError(w, 500, "server_error", "could not register the client")
		return
	}
	writeJSON(w, 201, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                md.ClientName,
		"redirect_uris":              md.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// lookupClient resolves a client_id: a registered client, or a Client ID
// Metadata Document fetched from the https URL used as client_id.
func (g *Gateway) lookupClient(ctx context.Context, clientID string) (*model.OAuthClient, error) {
	if strings.HasPrefix(clientID, "https://") {
		if _, err := g.dialer.Guard.ValidateURL(clientID); err != nil {
			return nil, errors.New("client_id URL not allowed")
		}
		hc := &http.Client{Transport: g.dialer.Guard.Transport(), CheckRedirect: g.dialer.Guard.CheckRedirect, Timeout: 8 * time.Second}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
		req.Header.Set("Accept", "application/json")
		res, err := hc.Do(req)
		if err == nil {
			defer res.Body.Close()
			var md clientMetadata
			if res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&md) == nil && md.ClientID == clientID && len(md.RedirectURIs) > 0 {
				uris, _ := json.Marshal(md.RedirectURIs)
				meta, _ := json.Marshal(md)
				name := md.ClientName
				if name == "" {
					name = clientID
				}
				c := &model.OAuthClient{ID: clientID, Name: name, Kind: "cimd", RedirectURIs: uris, Metadata: meta}
				_ = g.st.UpsertOAuthClient(ctx, c)
				return c, nil
			}
		}
		// Fall back to a previously cached document.
		if c, err := g.st.OAuthClient(ctx, clientID); err == nil {
			return c, nil
		}
		return nil, errors.New("client metadata document unavailable")
	}
	c, err := g.st.OAuthClient(ctx, clientID)
	if err != nil {
		return nil, errors.New("unknown client")
	}
	return c, nil
}

// RedirectAllowed matches a redirect URI against the ones the client
// registered. Loopback redirects are compared without their port: a native
// client takes an ephemeral port from the operating system at request time,
// so no port can be known when it registers, and RFC 8252 §7.3 requires the
// authorization server to allow any of them. Claude Code registers
// http://localhost/callback and listens on a fresh port every run. Anything
// else must match exactly.
func RedirectAllowed(c *model.OAuthClient, uri string) bool {
	var uris []string
	_ = json.Unmarshal(c.RedirectURIs, &uris)
	want, err := url.Parse(uri)
	if err != nil {
		return false
	}
	for _, u := range uris {
		if u == uri {
			return true
		}
		reg, err := url.Parse(u)
		if err != nil || !loopbackURL(reg) || !loopbackURL(want) {
			continue
		}
		// The loopback forms are interchangeable: they all name the machine
		// the person is sitting at, and PKCE binds the exchange anyway.
		if reg.Path == want.Path {
			return true
		}
	}
	return false
}

func loopbackURL(u *url.URL) bool {
	if u.Scheme != "http" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// ---- Authorization ----

func (g *Gateway) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	clientID, redirectURI, state := q.Get("client_id"), q.Get("redirect_uri"), q.Get("state")
	client, err := g.lookupClient(r.Context(), clientID)
	if err != nil {
		http.Error(w, "Unknown client: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !validRedirect(redirectURI) || !RedirectAllowed(client, redirectURI) {
		http.Error(w, "redirect_uri is not registered for this client", http.StatusBadRequest)
		return
	}
	fail := func(code, desc string) {
		u, _ := url.Parse(redirectURI)
		qq := u.Query()
		qq.Set("error", code)
		qq.Set("error_description", desc)
		if state != "" {
			qq.Set("state", state)
		}
		qq.Set("iss", g.cfg.PublicMCPURL)
		u.RawQuery = qq.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	}
	if q.Get("response_type") != "code" {
		fail("unsupported_response_type", "only response_type=code is supported")
		return
	}
	if q.Get("code_challenge") == "" || (q.Get("code_challenge_method") != "" && q.Get("code_challenge_method") != "S256") {
		fail("invalid_request", "PKCE with S256 is required")
		return
	}
	envID := ""
	if res := q.Get("resource"); res != "" {
		if !strings.HasPrefix(res, g.cfg.PublicMCPURL+"/e/") {
			fail("invalid_target", "resource must be an environment URL of this gateway")
			return
		}
		envID = strings.Trim(strings.TrimPrefix(res, g.cfg.PublicMCPURL+"/e/"), "/")
		if i := strings.IndexByte(envID, '/'); i > 0 {
			envID = envID[:i]
		}
	}
	consent := url.Values{}
	for _, k := range []string{"client_id", "redirect_uri", "state", "code_challenge", "code_challenge_method", "resource", "scope"} {
		if v := q.Get(k); v != "" {
			consent.Set(k, v)
		}
	}
	consent.Set("client_name", client.Name)
	consent.Set("env", envID)
	http.Redirect(w, r, g.cfg.PublicAppURL+"/oauth/consent?"+consent.Encode(), http.StatusFound)
}

// ---- Token ----

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (g *Gateway) token(w http.ResponseWriter, r *http.Request) {
	corsHeaders(w)
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "unreadable form")
		return
	}
	ctx := r.Context()
	clientID := r.PostForm.Get("client_id")
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		code, verifier, redirectURI := r.PostForm.Get("code"), r.PostForm.Get("code_verifier"), r.PostForm.Get("redirect_uri")
		if code == "" || verifier == "" {
			oauthError(w, 400, "invalid_request", "code and code_verifier are required")
			return
		}
		oc, err := g.st.ConsumeOAuthCode(ctx, ids.Hash(code))
		if err != nil {
			oauthError(w, 400, "invalid_grant", "authorization code is invalid, expired or already used")
			return
		}
		if oc.ClientID != clientID || (redirectURI != "" && oc.RedirectURI != redirectURI) {
			oauthError(w, 400, "invalid_grant", "client or redirect_uri mismatch")
			return
		}
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != oc.CodeChallenge {
			oauthError(w, 400, "invalid_grant", "PKCE verification failed")
			return
		}
		env, err := g.st.EnvironmentByIDAdmin(ctx, oc.EnvID)
		if err != nil || env.DeletedAt != nil {
			oauthError(w, 400, "invalid_grant", "environment no longer exists")
			return
		}
		if _, err := g.st.Membership(ctx, env.OrgID, oc.UserID); err != nil {
			oauthError(w, 400, "invalid_grant", "the user is no longer a member of this organization")
			return
		}
		client, _ := g.st.OAuthClient(ctx, clientID)
		label := "OAuth client"
		if client != nil {
			label = client.Name
		}
		access := ids.NewGatewayAccessToken()
		refresh := refreshPrefix + hex.EncodeToString(ids.RandomBytes(24))
		exp := time.Now().Add(accessTokenTTL)
		rh := ids.Hash(refresh)
		userID := oc.UserID
		if _, err := g.st.CreateEnvKey(ctx, env.ID, &userID, "oauth", ids.Hash(access), ids.Prefix(access), label, &clientID, &rh, &exp); err != nil {
			oauthError(w, 500, "server_error", "could not issue the token")
			return
		}
		g.st.Audit(ctx, env.OrgID, &userID, "env.oauth_grant", "environment", env.ID, map[string]any{"client": label}, "")
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(accessTokenTTL.Seconds()), "refresh_token": refresh, "scope": "mcp"})
	case "refresh_token":
		rt := r.PostForm.Get("refresh_token")
		key, err := g.st.EnvKeyByRefreshHash(ctx, ids.Hash(rt))
		if err != nil || key.OAuthClientID == nil || *key.OAuthClientID != clientID {
			oauthError(w, 400, "invalid_grant", "refresh token is invalid or revoked")
			return
		}
		if key.CreatedAt.Add(refreshTokenTTL).Before(time.Now()) {
			_ = g.st.RevokeEnvKey(ctx, key.ID)
			oauthError(w, 400, "invalid_grant", "refresh token expired; authorize again")
			return
		}
		access := ids.NewGatewayAccessToken()
		refresh := refreshPrefix + hex.EncodeToString(ids.RandomBytes(24))
		exp := time.Now().Add(accessTokenTTL)
		if err := g.st.RotateOAuthKey(ctx, key.ID, ids.Hash(access), ids.Prefix(access), ids.Hash(refresh), exp); err != nil {
			oauthError(w, 500, "server_error", "could not rotate the token")
			return
		}
		InvalidateToken(ctx, g.rdb, key.TokenHash)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(accessTokenTTL.Seconds()), "refresh_token": refresh, "scope": "mcp"})
	default:
		oauthError(w, 400, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

// bearerToken extracts a Bearer credential from a request.
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// unauthorized answers a bearer challenge pointing at the resource metadata.
func (g *Gateway) unauthorized(w http.ResponseWriter, envID, desc string) {
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="exorails", resource_metadata="%s", error="invalid_token", error_description="%s"`, g.prmURL(envID), desc))
	rpcError(w, http.StatusUnauthorized, nil, -32001, desc, map[string]any{"resource_metadata": g.prmURL(envID)})
}

var _ = store.ErrNotFound
