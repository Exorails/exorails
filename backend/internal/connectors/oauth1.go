package connectors

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// OAuth 1.0a request signing (RFC 5849, HMAC-SHA1), the way the X API v2
// and the X Ads API take a developer app's own keys: the API key and its
// secret identify the app, the access token and its secret the account the
// app acts as. The signature covers the method, the base URL, the query
// and a form body; a JSON or multipart body is not signed.

// oauth1Creds are the four values of an app's "Keys and tokens" page.
type oauth1Creds struct {
	ConsumerKey    string
	ConsumerSecret string
	Token          string
	TokenSecret    string
}

// oauth1Escape percent-encodes per RFC 3986 §2.3, as OAuth requires: every
// byte but ALPHA, DIGIT, '-', '.', '_' and '~', in upper-case hex.
func oauth1Escape(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&15])
	}
	return b.String()
}

// oauth1Pairs encodes parameters and sorts them by encoded key, then value.
func oauth1Pairs(v url.Values) []string {
	type kv struct{ k, v string }
	pairs := make([]kv, 0, len(v))
	for k, vs := range v {
		for _, x := range vs {
			pairs = append(pairs, kv{oauth1Escape(k), oauth1Escape(x)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.k + "=" + p.v
	}
	return out
}

// oauth1Query is a query string encoded the way it is signed, so the
// request sends exactly what the signature covers (a space is %20, never +).
func oauth1Query(v url.Values) string { return strings.Join(oauth1Pairs(v), "&") }

// oauth1BaseURL is the base string URI: scheme and host lower-cased, the
// default port dropped, no query or fragment.
func oauth1BaseURL(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && !(scheme == "http" && p == "80") && !(scheme == "https" && p == "443") {
		host = net.JoinHostPort(host, p)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return scheme + "://" + host + path
}

// oauth1BaseString is the signature base string of a request whose
// parameters (query, form body and oauth_*) are params.
func oauth1BaseString(method string, u *url.URL, params url.Values) string {
	return strings.ToUpper(method) + "&" + oauth1Escape(oauth1BaseURL(u)) + "&" + oauth1Escape(strings.Join(oauth1Pairs(params), "&"))
}

// oauth1Signature signs a base string with the two secrets.
func oauth1Signature(c oauth1Creds, base string) string {
	m := hmac.New(sha1.New, []byte(oauth1Escape(c.ConsumerSecret)+"&"+oauth1Escape(c.TokenSecret)))
	m.Write([]byte(base))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// oauth1Authorization is the Authorization header of a request to u (its
// query is signed) with an optional url-encoded form body.
func oauth1Authorization(c oauth1Creds, method string, u *url.URL, form url.Values, nonce string, ts int64) string {
	oauth := map[string]string{
		"oauth_consumer_key":     c.ConsumerKey,
		"oauth_nonce":            nonce,
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        strconv.FormatInt(ts, 10),
		"oauth_token":            c.Token,
		"oauth_version":          "1.0",
	}
	params := url.Values{}
	for k, vs := range u.Query() {
		params[k] = append(params[k], vs...)
	}
	for k, vs := range form {
		params[k] = append(params[k], vs...)
	}
	for k, v := range oauth {
		params.Set(k, v)
	}
	oauth["oauth_signature"] = oauth1Signature(c, oauth1BaseString(method, u, params))
	keys := make([]string, 0, len(oauth))
	for k := range oauth {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = oauth1Escape(k) + `="` + oauth1Escape(oauth[k]) + `"`
	}
	return "OAuth " + strings.Join(parts, ", ")
}

// oauth1Nonce is 32 random hex characters.
func oauth1Nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// oauth1Client sends signed requests to one API host through the dialer.
// The host is fixed when the client is made: a request names a path, never
// a URL.
type oauth1Client struct {
	http  *http.Client
	g     Dialer
	base  string // scheme://host[:port], no trailing slash
	creds oauth1Creds
	now   func() time.Time
	nonce func() string

	mu     sync.Mutex
	bearer string // app-only token, fetched on first use
}

func newOAuth1Client(g Dialer, base string, creds oauth1Creds, timeout time.Duration) (*oauth1Client, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if !hasHTTPScheme(base) {
		return nil, errors.New("the API address must start with https://")
	}
	if _, err := g.ValidateURL(base); err != nil {
		return nil, err
	}
	return &oauth1Client{http: guardedClient(g, timeout), g: g, base: base, creds: creds, now: time.Now, nonce: oauth1Nonce}, nil
}

// oauth1Request is one call: a path on the client's host, its query, and
// at most one body.
type oauth1Request struct {
	Method      string
	Path        string     // starts with "/"
	Query       url.Values // signed
	JSON        any        // sent as application/json, not signed
	Form        url.Values // sent as application/x-www-form-urlencoded, signed
	Body        []byte     // any other body (multipart), not signed
	ContentType string     // of Body
	Max         int64      // bound on the answer read; 0: MaxOutput
	App         bool       // app-only bearer token instead of the user's signature
}

type oauth1Response struct {
	Status    int
	Body      []byte
	Header    http.Header
	Truncated bool
}

// do sends a request once (a write is never retried here). Transport
// failures never carry the URL.
func (c *oauth1Client) do(ctx context.Context, r oauth1Request) (*oauth1Response, error) {
	if !strings.HasPrefix(r.Path, "/") || strings.HasPrefix(r.Path, "//") {
		return nil, &ProviderError{Kind: ErrKindInvalid, Msg: "the path must start with /"}
	}
	full := c.base + r.Path
	if len(r.Query) > 0 {
		full += "?" + oauth1Query(r.Query)
	}
	u, err := c.g.ValidateURL(full)
	if err != nil {
		return nil, &ProviderError{Kind: ErrKindInvalid, Msg: "the address was refused"}
	}
	if !sameOrigin(u, c.base) {
		return nil, &ProviderError{Kind: ErrKindInvalid, Msg: "the address was refused"}
	}
	var body io.Reader
	contentType := ""
	switch {
	case r.JSON != nil:
		b, err := json.Marshal(r.JSON)
		if err != nil {
			return nil, &ProviderError{Kind: ErrKindInvalid, Msg: "the request body could not be encoded"}
		}
		body, contentType = bytes.NewReader(b), "application/json"
	case r.Form != nil:
		body, contentType = strings.NewReader(oauth1Query(r.Form)), "application/x-www-form-urlencoded"
	case r.Body != nil:
		body, contentType = bytes.NewReader(r.Body), r.ContentType
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, full, body)
	if err != nil {
		return nil, &ProviderError{Kind: ErrKindInvalid, Msg: "the request could not be built"}
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if r.App {
		tok, err := c.appToken(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	} else {
		req.Header.Set("Authorization", oauth1Authorization(c.creds, r.Method, req.URL, r.Form, c.nonce(), c.now().Unix()))
	}
	return c.send(ctx, req, r.Max)
}

func (c *oauth1Client) send(ctx context.Context, req *http.Request, max int64) (*oauth1Response, error) {
	res, err := c.http.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		var rr *refusedRedirect
		if errors.As(err, &rr) || errors.Is(err, netguard.ErrBlocked) {
			return nil, &ProviderError{Kind: ErrKindInvalid, Msg: "the address was refused"}
		}
		return nil, &ProviderError{Kind: ErrKindTransient, Msg: "the API could not be reached"}
	}
	defer res.Body.Close()
	if max <= 0 {
		max = MaxOutput
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return nil, &ProviderError{Status: res.StatusCode, Kind: ErrKindTransient, Msg: "the answer was cut off"}
	}
	out := &oauth1Response{Status: res.StatusCode, Body: data, Header: res.Header}
	if int64(len(data)) > max {
		out.Body, out.Truncated = data[:max], true
	}
	return out, nil
}

// appToken is the app-only bearer token (POST /oauth2/token with the API
// key and secret), for the few endpoints that do not take a user's
// signature. X hands the same token until it is invalidated, and asks
// that it be kept rather than asked for again: it lives as long as the
// session.
func (c *oauth1Client) appToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bearer != "" {
		return c.bearer, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/oauth2/token", strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return "", &ProviderError{Kind: ErrKindInvalid, Msg: "the request could not be built"}
	}
	req.SetBasicAuth(url.QueryEscape(c.creds.ConsumerKey), url.QueryEscape(c.creds.ConsumerSecret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	res, err := c.send(ctx, req, 64<<10)
	if err != nil {
		return "", err
	}
	if res.Status >= 300 {
		return "", &ProviderError{Status: res.Status, Kind: ErrKindAuth, Msg: "the API key and secret were refused for an app-only token: check them in the developer console (your app → Keys and tokens)"}
	}
	var out struct {
		TokenType   string `json:"token_type"`
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(res.Body, &out) != nil || out.AccessToken == "" || !strings.EqualFold(out.TokenType, "bearer") {
		return "", &ProviderError{Status: res.Status, Kind: ErrKindTransient, Msg: "no app-only token in the answer"}
	}
	c.bearer = out.AccessToken
	return c.bearer, nil
}

// scrub removes the credential's values from a text before it reaches the
// agent or a log, whatever the provider echoed.
func (c *oauth1Client) scrub(s string) string {
	for _, v := range []string{c.creds.ConsumerSecret, c.creds.TokenSecret, c.creds.Token, c.creds.ConsumerKey} {
		if len(v) >= 8 {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	c.mu.Lock()
	if len(c.bearer) >= 8 {
		s = strings.ReplaceAll(s, c.bearer, "[redacted]")
	}
	c.mu.Unlock()
	return s
}
