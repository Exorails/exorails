package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

func getJSON(t *testing.T, url string, out any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_ = json.NewDecoder(res.Body).Decode(out)
	return res.StatusCode
}

func TestInboundOAuthFlow(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	gw.cfg.PublicMCPURL = srv.URL
	gw.cfg.PublicAppURL = "http://app.test"
	ctx := context.Background()

	// Discovery: PRM and AS metadata.
	var prm struct {
		Resource string   `json:"resource"`
		AS       []string `json:"authorization_servers"`
	}
	if code := getJSON(t, srv.URL+"/.well-known/oauth-protected-resource/e/"+fx.env.PublicID, &prm); code != 200 || prm.Resource != srv.URL+"/e/"+fx.env.PublicID || len(prm.AS) != 1 {
		t.Fatalf("prm: %d %+v", code, prm)
	}
	var as struct {
		Issuer, AuthorizationEndpoint, TokenEndpoint, RegistrationEndpoint string
		CIMD                                                               bool `json:"client_id_metadata_document_supported"`
	}
	raw := map[string]any{}
	getJSON(t, srv.URL+"/.well-known/oauth-authorization-server", &raw)
	as.Issuer, _ = raw["issuer"].(string)
	as.TokenEndpoint, _ = raw["token_endpoint"].(string)
	as.RegistrationEndpoint, _ = raw["registration_endpoint"].(string)
	as.CIMD, _ = raw["client_id_metadata_document_supported"].(bool)
	if as.Issuer != srv.URL || as.TokenEndpoint == "" || !as.CIMD {
		t.Fatalf("as metadata: %+v", raw)
	}

	// A bare environment URL challenges with the resource metadata.
	res := rawPost(t, srv.URL+"/e/"+fx.env.PublicID, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if res.StatusCode != 401 || !strings.Contains(res.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("challenge: %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}

	// Dynamic client registration.
	regBody := `{"client_name":"Claude Code","redirect_uris":["http://localhost:53000/callback"],"token_endpoint_auth_method":"none"}`
	regRes, err := http.Post(as.RegistrationEndpoint, "application/json", strings.NewReader(regBody))
	if err != nil {
		t.Fatal(err)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(regRes.Body).Decode(&reg)
	regRes.Body.Close()
	if regRes.StatusCode != 201 || reg.ClientID == "" {
		t.Fatalf("register: %d %+v", regRes.StatusCode, reg)
	}

	// Authorization request → redirect to the consent screen.
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	q := url.Values{"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {"http://localhost:53000/callback"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"xyz"}, "resource": {srv.URL + "/e/" + fx.env.PublicID}}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	authRes, err := noRedirect.Get(srv.URL + "/oauth/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	authRes.Body.Close()
	loc := authRes.Header.Get("Location")
	if authRes.StatusCode != 302 || !strings.HasPrefix(loc, "http://app.test/oauth/consent?") || !strings.Contains(loc, "env="+fx.env.PublicID) || !strings.Contains(loc, "client_name=Claude+Code") {
		t.Fatalf("authorize: %d %s", authRes.StatusCode, loc)
	}

	// The user approves in the dashboard: the API stores a code.
	user, _ := fx.st.UserByEmail(ctx, "mara@lindqvist.dev")
	code := ids.NewOpaque()
	if err := fx.st.CreateOAuthCode(ctx, &model.OAuthCode{CodeHash: ids.Hash(code), ClientID: reg.ClientID, UserID: user.ID, EnvID: fx.env.ID, RedirectURI: "http://localhost:53000/callback", CodeChallenge: challenge, Scope: "mcp", ExpiresAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}

	// Wrong verifier is refused; the code is consumed either way.
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {"wrong-verifier-wrong-verifier-wrong-verifier"}, "client_id": {reg.ClientID}, "redirect_uri": {"http://localhost:53000/callback"}}
	bad, _ := http.PostForm(as.TokenEndpoint, form)
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatalf("bad verifier accepted: %d", bad.StatusCode)
	}
	// New code, right verifier.
	code = ids.NewOpaque()
	_ = fx.st.CreateOAuthCode(ctx, &model.OAuthCode{CodeHash: ids.Hash(code), ClientID: reg.ClientID, UserID: user.ID, EnvID: fx.env.ID, RedirectURI: "http://localhost:53000/callback", CodeChallenge: challenge, Scope: "mcp", ExpiresAt: time.Now().Add(10 * time.Minute)})
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	tokRes, err := http.PostForm(as.TokenEndpoint, form)
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
	}
	_ = json.NewDecoder(tokRes.Body).Decode(&tok)
	tokRes.Body.Close()
	if tokRes.StatusCode != 200 || !strings.HasPrefix(tok.AccessToken, ids.GatewayTokenPrefix) || tok.RefreshToken == "" || tok.TokenType != "Bearer" {
		t.Fatalf("token: %d %+v", tokRes.StatusCode, tok)
	}

	// The bearer token serves the environment without the URL token.
	c := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "2"}, nil)
	hc := &http.Client{Transport: &bearerTransport{token: tok.AccessToken}}
	sess, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/e/" + fx.env.PublicID, HTTPClient: hc, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("bearer connect: %v", err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(ctx, nil)
	if err != nil || len(upstreamTools(tools)) != 2 {
		t.Fatalf("tools via bearer: %v", err)
	}
	call, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "echo_auth", Arguments: map[string]any{}})
	if err != nil || call.Content[0].(*mcp.TextContent).Text != "auth=Bearer ghp_supersecret123" {
		t.Fatalf("call via bearer: %v %v", err, call)
	}

	// Refresh rotates both tokens and kills the old access token.
	rf := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID}}
	rRes, _ := http.PostForm(as.TokenEndpoint, rf)
	var tok2 struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.NewDecoder(rRes.Body).Decode(&tok2)
	rRes.Body.Close()
	if rRes.StatusCode != 200 || tok2.AccessToken == "" || tok2.AccessToken == tok.AccessToken {
		t.Fatalf("refresh: %d %+v", rRes.StatusCode, tok2)
	}
	old := rawPostAuth(t, srv.URL+"/e/"+fx.env.PublicID, tok.AccessToken)
	if old != 401 {
		t.Fatalf("old access token still valid: %d", old)
	}
	if fresh := rawPostAuth(t, srv.URL+"/e/"+fx.env.PublicID, tok2.AccessToken); fresh != 200 {
		t.Fatalf("new access token refused: %d", fresh)
	}
	// Old refresh token cannot be replayed.
	replay, _ := http.PostForm(as.TokenEndpoint, rf)
	replay.Body.Close()
	if replay.StatusCode != 400 {
		t.Fatalf("refresh replay accepted: %d", replay.StatusCode)
	}
}

type bearerTransport struct{ token string }

func (b *bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r2)
}

func rawPostAuth(t *testing.T, url, token string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// A native client registers a loopback redirect without a port and listens
// on whichever the operating system hands it that run (RFC 8252 §7.3).
// Claude Code publishes http://localhost/callback and calls back on
// http://localhost:3118/callback; refusing that stops the sign-in dead.
func TestLoopbackRedirectIgnoresThePort(t *testing.T) {
	client := &model.OAuthClient{RedirectURIs: json.RawMessage(`["http://localhost/callback","http://127.0.0.1/callback"]`)}
	for _, uri := range []string{
		"http://localhost:3118/callback",
		"http://127.0.0.1:61234/callback",
		"http://localhost/callback",
		"http://127.0.0.1:8080/callback", // the two loopback spellings are interchangeable
	} {
		if !RedirectAllowed(client, uri) {
			t.Errorf("%s must be accepted", uri)
		}
	}
	for _, uri := range []string{
		"http://localhost:3118/stolen",       // another path is another endpoint
		"http://evil.example/callback",       // not loopback at all
		"https://localhost:3118/callback",    // https is matched exactly
		"http://localhost.evil.com/callback", // a hostname that merely starts alike
	} {
		if RedirectAllowed(client, uri) {
			t.Errorf("%s must be refused", uri)
		}
	}
	// An https client keeps exact matching, port included.
	web := &model.OAuthClient{RedirectURIs: json.RawMessage(`["https://app.example.com/cb"]`)}
	if !RedirectAllowed(web, "https://app.example.com/cb") || RedirectAllowed(web, "https://app.example.com:8443/cb") {
		t.Error("https redirects must match exactly")
	}
}
