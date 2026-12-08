package connectors

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Exorails/exorails/backend/internal/model"
)

// LinkedIn: a member's posts and the company Pages they administer
// (linkedin, below), and the Advertising API (linkedin_ads, in
// linkedinads.go). The customer brings their own LinkedIn developer app and
// pastes a token from LinkedIn's token generator; Exorails has no LinkedIn
// app. This first part is what both connectors share: the versioned REST
// client (headers, Rest.li 2.0 encoding, URNs), the token's refresh and
// introspection, the error mapping and the api_request escape hatch.

const (
	// liAPIBase answers the versioned API (/rest) and the few unversioned
	// endpoints (/v2: userinfo).
	liAPIBase = "https://api.linkedin.com"
	// liOAuthBase answers token introspection and refresh.
	liOAuthBase = "https://www.linkedin.com"
	// liVersion is the Marketing API version the tools are written for
	// (header LinkedIn-Version, YYYYMM). LinkedIn ships one a month and
	// sunsets each about a year later: bump it at least once a year; the
	// apiVersion option overrides it meanwhile.
	liVersion = "202609"
	// liMaxReply bounds an API answer read into memory.
	liMaxReply = 4 << 20
)

// The LinkedIn products a customer adds to their app, named in errors so
// that they know what to request in the developer portal.
const (
	liProductShare = "Share on LinkedIn"
	liProductOIDC  = "Sign In with LinkedIn using OpenID Connect"
	liProductCM    = "Community Management API"
	liProductAds   = "Advertising API"
	liProductLeads = "Lead Sync API"
)

// liSecret is the credential: a token from LinkedIn's token generator for
// the customer's own app and, optionally, what refreshes and introspects
// it. A bare string is taken as the access token.
type liSecret struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

func liParseSecret(secret []byte) (liSecret, error) {
	raw := strings.TrimSpace(string(secret))
	var s liSecret
	if strings.HasPrefix(raw, "{") {
		if json.Unmarshal([]byte(raw), &s) != nil {
			return s, errors.New("the LinkedIn credential could not be read: paste the access token (and optionally the refresh token, client ID and client secret) again")
		}
	} else {
		s.AccessToken = raw
	}
	s.AccessToken = strings.TrimPrefix(strings.TrimSpace(s.AccessToken), "Bearer ")
	s.RefreshToken = strings.TrimSpace(s.RefreshToken)
	s.ClientID = strings.TrimSpace(s.ClientID)
	s.ClientSecret = strings.TrimSpace(s.ClientSecret)
	if s.AccessToken == "" && (s.RefreshToken == "" || s.ClientID == "" || s.ClientSecret == "") {
		return s, errors.New("authentication failed: no access token; generate one for your LinkedIn app with LinkedIn's token generator and paste it")
	}
	return s, nil
}

// ---- Rest.li 2.0 encoding ----

// liEsc percent-encodes a value inside a Rest.li 2.0 query or path: every
// byte but the unreserved ones, so the ':' of a URN or a ',' in a name never
// reads as structure.
func liEsc(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// liList is a Rest.li list of items already encoded.
func liList(items ...string) string { return "List(" + strings.Join(items, ",") + ")" }

// liURNList is a Rest.li list of URNs.
func liURNList(urns []string) string {
	enc := make([]string, len(urns))
	for i, u := range urns {
		enc[i] = liEsc(u)
	}
	return liList(enc...)
}

// liQuery builds a query string from pairs of names and values already
// encoded (their Rest.li structure kept as is); empty values are left out.
func liQuery(kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			parts = append(parts, kv[i]+"="+kv[i+1])
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "?" + strings.Join(parts, "&")
}

// liDate is a Rest.li Date record.
func liDate(t time.Time) string {
	return fmt.Sprintf("(year:%d,month:%d,day:%d)", t.Year(), int(t.Month()), t.Day())
}

// liParseDay reads YYYY-MM-DD.
func liParseDay(s string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, fmt.Errorf("unreadable date %q: use YYYY-MM-DD", s)
	}
	return t, nil
}

// liEncodeURNs encodes every URN written plainly in a path or a query
// value (urn:li:share:1, urn:li:comment:(urn:li:activity:1,2)), leaving the
// Rest.li structure around them and URNs already encoded alone: an agent
// writes List(urn:li:sponsoredAccount:1) and LinkedIn reads it.
func liEncodeURNs(s string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "urn:li:")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		end := liURNEnd(s[i:])
		b.WriteString(liEsc(s[i : i+end]))
		s = s[i+end:]
	}
}

// liURNEnd is the length of the URN at the start of s: up to a character
// that ends it, a tuple in parentheses included whole.
func liURNEnd(s string) int {
	// urn:li:<type>:<id>
	n := len("urn:li:")
	for n < len(s) && s[n] != ':' && !strings.ContainsRune(",)(& /?#", rune(s[n])) {
		n++
	}
	if n >= len(s) || s[n] != ':' {
		return n
	}
	n++
	if n < len(s) && s[n] == '(' {
		depth := 0
		for ; n < len(s); n++ {
			switch s[n] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					return n + 1
				}
			}
		}
		return n
	}
	for n < len(s) && !strings.ContainsRune(",)(& /?#", rune(s[n])) {
		n++
	}
	return n
}

// ---- URNs ----

var liDigits = regexp.MustCompile(`^[0-9]+$`)

// liOrgID reads a Page given as its id, its URN or its admin or public
// address with the id in it. A vanity name is left to the caller.
func liOrgID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	for _, p := range []string{"urn:li:organization:", "urn:li:organizationBrand:", "urn%3Ali%3Aorganization%3A"} {
		s = strings.TrimPrefix(s, p)
	}
	if i := strings.Index(s, "linkedin.com/company/"); i >= 0 {
		s = strings.SplitN(s[i+len("linkedin.com/company/"):], "/", 2)[0]
	}
	if liDigits.MatchString(s) {
		return s, true
	}
	return s, false
}

// liLastID is the last part of a simple URN (urn:li:sponsoredCampaign:12
// → 12); an id is returned as is.
func liLastID(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, ":"); i >= 0 && strings.HasPrefix(s, "urn:") {
		return s[i+1:]
	}
	return s
}

// liPostURN reads a post given as a URN (share, ugcPost) or its address on
// linkedin.com, where the URN is in the path.
func liPostURN(s string) (string, error) {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "urn:li:"); i > 0 {
		s = s[i:]
	} else if i := strings.Index(s, "urn%3Ali%3A"); i >= 0 {
		if u, err := url.PathUnescape(s[i:]); err == nil {
			s = u
		}
	}
	s = strings.TrimRight(s, "/")
	if j := strings.IndexAny(s, "/?#"); j > 0 {
		s = s[:j]
	}
	switch {
	case strings.HasPrefix(s, "urn:li:share:"), strings.HasPrefix(s, "urn:li:ugcPost:"), strings.HasPrefix(s, "urn:li:activity:"):
		if liDigits.MatchString(liLastID(s)) {
			return s, nil
		}
	}
	return "", fmt.Errorf("%q is not a post: give its URN (urn:li:share:…, urn:li:ugcPost:…) or its link", s)
}

// ---- the client ----

// liClient is a member's token on LinkedIn's API. It sends the versioned
// headers, renews the token in memory when it can (nothing is written back
// to the vault) and learns the token's scopes and expiry by introspection
// when the app's client ID and secret were given.
type liClient struct {
	api     *httpBase // LinkedIn's API host; the token is set per request
	oauth   *httpBase // introspection and refresh
	up      *http.Client
	g       Dialer
	version string
	// throttle says what a 429 means for this API.
	throttle string

	refreshMu sync.Mutex // one refresh at a time
	mu        sync.Mutex
	sec       liSecret
	expiresAt time.Time // the access token's expiry, when known
	refreshAt time.Time // the refresh token's expiry, when known
	scopes    map[string]bool
	inspected bool // introspection answered: scopes is the truth
	status    string
	warnings  []string
}

func newLIClient(g Dialer, apiBase, oauthBase, version string, sec liSecret) (*liClient, error) {
	api, err := newHTTPBase(g, apiBase, 30*time.Second)
	if err != nil {
		return nil, err
	}
	api.limit = liMaxReply
	oauth, err := newHTTPBase(g, oauthBase, 20*time.Second)
	if err != nil {
		return nil, err
	}
	oauth.limit = 64 << 10
	if version == "" {
		version = liVersion
	}
	return &liClient{api: api, oauth: oauth, up: guardedClient(g, 10*time.Minute), g: g, version: version, sec: sec}, nil
}

func (c *liClient) token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sec.AccessToken
}

func (c *liClient) canRefresh() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sec.RefreshToken != "" && c.sec.ClientID != "" && c.sec.ClientSecret != ""
}

func (c *liClient) hasClient() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sec.ClientID != "" && c.sec.ClientSecret != ""
}

// expired: the token's known expiry has passed (or there is no token yet,
// only what renews one).
func (c *liClient) expired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sec.AccessToken == "" || (!c.expiresAt.IsZero() && time.Now().After(c.expiresAt.Add(-time.Minute)))
}

// liReply is an API answer.
type liReply struct {
	status    int
	data      []byte
	header    http.Header
	truncated bool
}

// id is the created entity's id, from the Rest.li headers.
func (r *liReply) id() string {
	for _, h := range []string{"X-RestLi-Id", "X-LinkedIn-Id"} {
		if v := strings.TrimSpace(r.header.Get(h)); v != "" {
			if u, err := url.PathUnescape(v); err == nil {
				return u
			}
			return v
		}
	}
	var out struct {
		ID any `json:"id"`
	}
	if json.Unmarshal(r.data, &out) == nil && out.ID != nil {
		return fmt.Sprint(out.ID)
	}
	return ""
}

// send makes one call. path is "/rest/…" or "/v2/…" with its query already
// encoded; body is marshalled as JSON unless it is raw bytes. A 401 is
// refused before anything happens, so the call is sent once more with a
// renewed token when one can be had, a write included; no other failure is
// ever sent again (no double post).
func (c *liClient) send(ctx context.Context, method, path string, body any, restli string) (*liReply, error) {
	var raw []byte
	switch b := body.(type) {
	case nil:
	case json.RawMessage:
		raw = b
	case []byte:
		raw = b
	default:
		var err error
		if raw, err = json.Marshal(b); err != nil {
			return nil, err
		}
	}
	if c.expired() && c.canRefresh() {
		if err := c.refresh(ctx, c.token()); err != nil {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		tok := c.token()
		hdr := map[string]string{"X-Restli-Protocol-Version": "2.0.0"}
		if strings.HasPrefix(path, "/rest/") {
			hdr["LinkedIn-Version"] = c.version
		}
		if restli != "" {
			hdr["X-RestLi-Method"] = restli
		}
		st, data, h, trunc, err := c.api.fetchWith(ctx, method, path, nil, raw, 0, hdr, map[string]string{"Authorization": "Bearer " + tok})
		if err != nil {
			return nil, err
		}
		if st == http.StatusUnauthorized && attempt == 0 && c.canRefresh() {
			if err := c.refresh(ctx, tok); err != nil {
				return nil, err
			}
			continue
		}
		return &liReply{status: st, data: data, header: h, truncated: trunc}, nil
	}
}

// get decodes a GET into out, or returns the mapped failure.
func (c *liClient) get(ctx context.Context, path string, need liNeed, out any) error {
	r, err := c.send(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	if r.status >= 300 {
		return c.fail(r, need)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.data, out); err != nil {
		if r.truncated {
			return errors.New("LinkedIn's answer was too large: narrow the request")
		}
		return errors.New("LinkedIn's answer could not be read")
	}
	return nil
}

// write sends a write and returns the answer, or the mapped failure.
func (c *liClient) write(ctx context.Context, method, path string, body any, restli string, need liNeed) (*liReply, error) {
	r, err := c.send(ctx, method, path, body, restli)
	if err != nil {
		return nil, err
	}
	if r.status >= 300 {
		return nil, c.fail(r, need)
	}
	return r, nil
}

// form posts a form to LinkedIn's OAuth endpoints.
func (c *liClient) form(ctx context.Context, path string, f url.Values, out any) (int, error) {
	st, data, _, _, err := c.oauth.fetch(ctx, http.MethodPost, path, nil, []byte(f.Encode()), 0, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return 0, err
	}
	if st >= 300 {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(data, &e)
		msg := strings.TrimSpace(e.Description)
		if msg == "" {
			msg = e.Error
		}
		return st, errors.New(c.scrub(cutBytes(urlInText.ReplaceAllString(msg, "<url>"), maxErrorMessage)))
	}
	return st, json.Unmarshal(data, out)
}

// refresh trades the refresh token for a new access token, kept in memory
// only (LinkedIn's refresh token keeps its own expiry). stale is the token
// a call was refused with: when another call already replaced it, there is
// nothing to do.
func (c *liClient) refresh(ctx context.Context, stale string) error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	c.mu.Lock()
	if c.sec.AccessToken != stale {
		c.mu.Unlock()
		return nil
	}
	f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.sec.RefreshToken}, "client_id": {c.sec.ClientID}, "client_secret": {c.sec.ClientSecret}}
	c.mu.Unlock()
	var out struct {
		AccessToken           string `json:"access_token"`
		ExpiresIn             int64  `json:"expires_in"`
		RefreshToken          string `json:"refresh_token"`
		RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	}
	st, err := c.form(ctx, "/oauth/v2/accessToken", f, &out)
	if err != nil && st == 0 {
		// LinkedIn could not be reached: the refresh token may be fine.
		return err
	}
	if err != nil || out.AccessToken == "" {
		why := "LinkedIn refused the refresh token"
		if err != nil {
			why += " (" + err.Error() + ")"
		}
		c.mu.Lock()
		if !c.refreshAt.IsZero() {
			why += "; it expires on " + c.refreshAt.UTC().Format("2006-01-02")
		}
		c.mu.Unlock()
		return &ProviderError{Status: http.StatusUnauthorized, Kind: ErrKindAuth, Msg: why + ": generate a new token for your app with LinkedIn's token generator and paste it"}
	}
	now := time.Now()
	c.mu.Lock()
	c.sec.AccessToken = out.AccessToken
	c.expiresAt = time.Time{}
	if out.ExpiresIn > 0 {
		c.expiresAt = now.Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	if out.RefreshToken != "" {
		c.sec.RefreshToken = out.RefreshToken
	}
	if out.RefreshTokenExpiresIn > 0 {
		c.refreshAt = now.Add(time.Duration(out.RefreshTokenExpiresIn) * time.Second)
	}
	c.mu.Unlock()
	return nil
}

// introspect asks LinkedIn which scopes the token carries and when it
// expires; it needs the app's client ID and secret. A refusal is kept as a
// warning: the token itself may still work.
func (c *liClient) introspect(ctx context.Context) {
	if !c.hasClient() {
		return
	}
	c.mu.Lock()
	f := url.Values{"client_id": {c.sec.ClientID}, "client_secret": {c.sec.ClientSecret}, "token": {c.sec.AccessToken}}
	c.mu.Unlock()
	var out struct {
		Active    bool   `json:"active"`
		Status    string `json:"status"`
		Scope     string `json:"scope"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if _, err := c.form(ctx, "/oauth/v2/introspectToken", f, &out); err != nil {
		c.mu.Lock()
		c.warnings = appendOnce(c.warnings, "LinkedIn refused the client ID and secret for introspection ("+err.Error()+"): check them on your app's Auth tab")
		c.mu.Unlock()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.inspected = true
	c.status = out.Status
	if c.status == "" && out.Active {
		c.status = "active"
	}
	c.scopes = map[string]bool{}
	for _, s := range strings.FieldsFunc(out.Scope, func(r rune) bool { return r == ',' || r == ' ' }) {
		c.scopes[s] = true
	}
	if out.ExpiresAt > 0 {
		c.expiresAt = time.Unix(out.ExpiresAt, 0)
	}
}

// granted reports whether the token has one of the scopes; ok is false
// when the scopes are not known (no introspection).
func (c *liClient) granted(scopes ...string) (has, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.inspected {
		return false, false
	}
	for _, s := range scopes {
		if c.scopes[s] {
			return true, true
		}
	}
	return false, true
}

// lacks returns the refusal a tool gives before calling when introspection
// says the token has none of the scopes it needs.
func (c *liClient) lacks(need liNeed) *Result {
	if len(need.scopes) == 0 {
		return nil
	}
	if has, ok := c.granted(need.scopes...); ok && !has {
		return errResult("%s", need.missing())
	}
	return nil
}

// facts adds what the client knows about the token, never the token. The
// keys never collide with an option's: facts are merged into the options.
func (c *liClient) facts(f map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inspected {
		scopes := make([]string, 0, len(c.scopes))
		for s := range c.scopes {
			scopes = append(scopes, s)
		}
		sort.Strings(scopes)
		f["scopes"] = scopes
		if c.status != "" {
			f["tokenStatus"] = c.status
		}
	}
	if !c.expiresAt.IsZero() {
		f["tokenExpiresAt"] = c.expiresAt.UTC().Format(time.RFC3339)
		if left := time.Until(c.expiresAt); left < 7*24*time.Hour && c.sec.RefreshToken == "" {
			c.warnings = appendOnce(c.warnings, fmt.Sprintf("the LinkedIn token expires on %s: generate a new one and paste it", c.expiresAt.UTC().Format("2006-01-02")))
		}
	} else if c.sec.ClientID == "" {
		f["tokenExpiresAt"] = "unknown: add the app's client ID and secret to read it (tokens last 60 days)"
	}
	if !c.refreshAt.IsZero() {
		f["refreshTokenExpiresAt"] = c.refreshAt.UTC().Format(time.RFC3339)
	}
	if len(c.warnings) > 0 {
		f["warnings"] = append([]string(nil), c.warnings...)
	}
}

func (c *liClient) warn(w string) {
	c.mu.Lock()
	c.warnings = appendOnce(c.warnings, w)
	c.mu.Unlock()
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// scrub removes the credential from a text that is about to leave.
func (c *liClient) scrub(s string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range []string{c.sec.AccessToken, c.sec.RefreshToken, c.sec.ClientSecret} {
		if len(v) >= 8 {
			s = strings.ReplaceAll(s, v, "…")
		}
	}
	return s
}

// ---- errors ----

// liNeed is what a call needs from the app: one of the scopes, and the
// LinkedIn product that grants them; role names what the member must be
// (a Page admin, an ad account manager) once the scope is there.
type liNeed struct {
	scopes  []string
	product string
	role    string
}

// missing explains how to get the scope.
func (n liNeed) missing() string {
	return fmt.Sprintf("This needs the LinkedIn scope %s, which the token does not have. It comes with the %s product: add it to your app in the LinkedIn developer portal (Products tab), then generate a new token with that scope and paste it in the connector's credential.", strings.Join(n.scopes, " or "), n.product)
}

// liErrBody is LinkedIn's error answer.
type liErrBody struct {
	Message          string `json:"message"`
	Code             string `json:"code"`
	ServiceErrorCode int    `json:"serviceErrorCode"`
	ErrorDetails     struct {
		InputErrors []struct {
			Code        string `json:"code"`
			Description string `json:"description"`
			Input       struct {
				InputPath struct {
					FieldPath string `json:"fieldPath"`
				} `json:"inputPath"`
			} `json:"input"`
		} `json:"inputErrors"`
	} `json:"errorDetails"`
}

// message is LinkedIn's explanation, with the fields it names, bounded and
// without URLs or credentials.
func (c *liClient) message(data []byte) string {
	var e liErrBody
	msg := ""
	if json.Unmarshal(data, &e) == nil {
		msg = strings.TrimSpace(e.Message)
		var details []string
		for _, ie := range e.ErrorDetails.InputErrors {
			d := strings.TrimSpace(ie.Description)
			if d == "" {
				d = ie.Code
			}
			if p := ie.Input.InputPath.FieldPath; p != "" {
				d = p + ": " + d
			}
			if d != "" {
				details = append(details, d)
			}
		}
		if len(details) > 0 {
			msg = strings.TrimSpace(msg + " " + strings.Join(details, "; "))
		}
	}
	if msg == "" {
		msg = errorMessage(data)
	}
	return c.scrub(cutBytes(urlInText.ReplaceAllString(msg, "<url>"), maxErrorMessage))
}

// fail maps a refused call to an error that says what to do.
func (c *liClient) fail(r *liReply, need liNeed) error {
	msg := c.message(r.data)
	var body liErrBody
	_ = json.Unmarshal(r.data, &body)
	pe := &ProviderError{Status: r.status, Reason: body.Code, Msg: msg}
	switch {
	case r.status == http.StatusUnauthorized:
		pe.Kind = ErrKindAuth
		c.mu.Lock()
		exp := c.expiresAt
		c.mu.Unlock()
		if !exp.IsZero() && time.Now().After(exp) {
			pe.Msg = fmt.Sprintf("the LinkedIn token expired on %s: generate a new one for your app with LinkedIn's token generator and paste it", exp.UTC().Format("2006-01-02"))
		} else {
			pe.Msg = "LinkedIn refused the token (it expired after its 60 days, or was revoked): generate a new one for your app with LinkedIn's token generator and paste it"
			if !exp.IsZero() {
				pe.Msg += fmt.Sprintf(" (it was due to expire on %s)", exp.UTC().Format("2006-01-02"))
			}
		}
	case r.status == http.StatusUpgradeRequired || body.Code == "NONEXISTENT_VERSION" || body.Code == "VERSION_MISSING":
		pe.Kind = ErrKindInvalid
		pe.Msg = fmt.Sprintf("LinkedIn no longer serves the API version %s (%s): set the connector's API version option to a current one (YYYYMM, listed on LinkedIn's versioning page) or clear it to use the default, %s", c.version, msg, liVersion)
	case r.status == http.StatusForbidden:
		pe.Kind = ErrKindDenied
		has, known := c.granted(need.scopes...)
		switch {
		case len(need.scopes) > 0 && known && !has:
			pe.Msg = need.missing() + " (LinkedIn: " + msg + ")"
		case len(need.scopes) > 0 && !known:
			pe.Msg = fmt.Sprintf("LinkedIn refused (%s). Either the token lacks the scope %s (from the %s product: add it to your app, then generate a new token with that scope)", msg, strings.Join(need.scopes, " or "), need.product)
			if need.role != "" {
				pe.Msg += ", or the member is not " + need.role
			}
			pe.Msg += ". Add the app's client ID and secret to the credential to see the token's scopes."
		case need.role != "":
			pe.Msg = fmt.Sprintf("LinkedIn refused (%s): the member must be %s.", msg, need.role)
		}
	case r.status == http.StatusTooManyRequests:
		pe.Kind = ErrKindDailyQuota
		pe.RetryAfter = parseRetryAfter(r.header.Get("Retry-After"), time.Now())
		hint := c.throttle
		if hint == "" {
			hint = "LinkedIn's call limit for this app or member is reached"
		}
		pe.Msg = hint + "; LinkedIn resets its daily limits at midnight UTC (" + msg + ")"
	case r.status == http.StatusNotFound:
		pe.Kind = ErrKindNotFound
		if msg == "" {
			pe.Msg = "LinkedIn found nothing there (check the id)"
		}
	case r.status >= 500:
		pe.Kind = ErrKindTransient
	default:
		pe.Kind = ErrKindInvalid
	}
	return pe
}

// ---- api_request ----

const liAPIRequestSchema = `{"type":"object","properties":{"method":{"type":"string","enum":["GET","POST","DELETE"],"description":"default GET"},"path":{"type":"string","description":"Path on LinkedIn's API: /rest/… (versioned, e.g. /rest/posts/urn:li:share:123) or /v2/… for the few unversioned endpoints. Never a full URL."},"query":{"description":"Query parameters as an object of names to Rest.li 2.0 values (q, List(…), (key:value)…), or a query string. URNs in it are encoded for you."},"body":{"description":"JSON body for POST."},"restliMethod":{"type":"string","description":"X-RestLi-Method header when the call needs one: PARTIAL_UPDATE (set by default for a POST whose body has a top-level patch), BATCH_GET, BATCH_CREATE, BATCH_PARTIAL_UPDATE, BATCH_DELETE, DELETE."}},"required":["path"]}`

var (
	liUpperRe   = regexp.MustCompile(`^[A-Z][A-Z_]*$`)
	liOrgPathRe = regexp.MustCompile(`/organizations/([0-9]+)`)
)

// liPrepared is an api_request ready to send.
type liPrepared struct {
	method, path, restli string
	body                 json.RawMessage
}

// liPrepare checks an api_request: LinkedIn's own host only, a path under
// /rest or /v2, a method among GET, POST and DELETE.
func liPrepare(a args) (*liPrepared, error) {
	method := strings.ToUpper(strings.TrimSpace(a.str("method")))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost && method != http.MethodDelete {
		return nil, errors.New("method must be GET, POST or DELETE")
	}
	p := strings.TrimSpace(a.str("path"))
	if p == "" {
		return nil, errors.New("path is required")
	}
	pathOnly, inline, _ := strings.Cut(p, "?")
	if strings.Contains(pathOnly, ":/") || strings.HasPrefix(pathOnly, "//") || strings.ContainsAny(p, "#\\ \t\r\n") {
		return nil, errors.New("path must be a path on LinkedIn's API (/rest/… or /v2/…), never a full URL or another host")
	}
	if !strings.HasPrefix(pathOnly, "/") {
		pathOnly = "/" + pathOnly
	}
	if !strings.HasPrefix(pathOnly, "/rest/") && !strings.HasPrefix(pathOnly, "/v2/") {
		pathOnly = "/rest" + pathOnly
	}
	for _, seg := range strings.Split(pathOnly, "/") {
		if seg == ".." || seg == "." {
			return nil, errors.New("path must not contain . or .. segments")
		}
	}
	query := []string{}
	if inline != "" {
		query = append(query, inline)
	}
	if raw, ok := a["query"]; ok && len(raw) > 0 && string(raw) != "null" {
		var obj map[string]any
		var s string
		switch {
		case json.Unmarshal(raw, &obj) == nil:
			keys := make([]string, 0, len(obj))
			for k := range obj {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := obj[k]
				var vs string
				switch x := v.(type) {
				case string:
					vs = x
				case float64:
					vs = strconv.FormatFloat(x, 'f', -1, 64)
				case bool:
					vs = strconv.FormatBool(x)
				default:
					return nil, fmt.Errorf("query %s: give the value as Rest.li text (a string)", k)
				}
				query = append(query, url.QueryEscape(k)+"="+liQueryValue(vs))
			}
		case json.Unmarshal(raw, &s) == nil:
			if s = strings.TrimPrefix(strings.TrimSpace(s), "?"); s != "" {
				query = append(query, s)
			}
		default:
			return nil, errors.New("query must be an object or a query string")
		}
	}
	full := liEncodeURNs(pathOnly)
	if len(query) > 0 {
		full += "?" + liEncodeURNs(strings.Join(query, "&"))
	}
	if strings.ContainsAny(full, " \"<>{}|^`") {
		return nil, errors.New("the path or query has characters that must be percent-encoded (spaces, quotes, braces)")
	}
	pr := &liPrepared{method: method, path: full, restli: strings.ToUpper(strings.TrimSpace(a.str("restliMethod")))}
	if raw, ok := a["body"]; ok && len(raw) > 0 && string(raw) != "null" {
		if method != http.MethodPost {
			return nil, errors.New("a body goes with POST only")
		}
		var v any
		if json.Unmarshal(raw, &v) != nil {
			return nil, errors.New("body must be JSON")
		}
		if s, ok := v.(string); ok {
			// A body given as a JSON string is read as the JSON it holds.
			if json.Unmarshal([]byte(s), &v) != nil {
				return nil, errors.New("body must be JSON")
			}
			raw = json.RawMessage(s)
		}
		pr.body = raw
		if m, ok := v.(map[string]any); ok && pr.restli == "" {
			if _, patch := m["patch"]; patch {
				pr.restli = "PARTIAL_UPDATE"
			}
		}
	}
	if pr.restli != "" && !liUpperRe.MatchString(pr.restli) {
		return nil, errors.New("restliMethod must be a Rest.li method name such as PARTIAL_UPDATE")
	}
	return pr, nil
}

// liQueryValue keeps a Rest.li value's structure and encodes what a URL
// cannot carry as is.
func liQueryValue(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == ' ':
			b.WriteString("%20")
		case c == '&' || c == '#' || c == '+' || c == '=' || c == '"' || c < 0x20 || c >= 0x7f:
			b.WriteString(fmt.Sprintf("%%%02X", c))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// do sends a prepared request and renders the answer.
func (c *liClient) do(ctx context.Context, pr *liPrepared, need liNeed) *Result {
	var body any
	if pr.body != nil {
		body = pr.body
	}
	r, err := c.send(ctx, pr.method, pr.path, body, pr.restli)
	if err != nil {
		return errResult("%v", c.scrub(err.Error()))
	}
	if r.status >= 300 {
		return errResult("%v", c.fail(r, need))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d", r.status)
	if id := r.id(); id != "" {
		b.WriteString(" — id " + id)
	}
	if len(strings.TrimSpace(string(r.data))) > 0 {
		b.WriteString("\n" + pretty(r.data))
		if r.truncated {
			b.WriteString("\n… answer truncated at 4 MB")
		}
	}
	return &Result{Text: clipOutput(b.String())}
}

// liWalk calls fn on every key and value of a JSON document.
func liWalk(v any, fn func(key string, val any) error) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if err := fn(k, val); err != nil {
				return err
			}
			if err := liWalk(val, fn); err != nil {
				return err
			}
		}
	case []any:
		for _, val := range x {
			if err := liWalk(val, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// liMentioned lists the numeric ids of a URN kind written anywhere in a
// request (path, query, body), encoded or not: what an allow-list checks in
// api_request.
func liMentioned(kind string, texts ...string) []string {
	re := regexp.MustCompile(`urn:li:` + kind + `:([0-9]+)`)
	var ids []string
	for _, t := range texts {
		if u, err := url.QueryUnescape(strings.ReplaceAll(t, "+", "%2B")); err == nil {
			t = u
		}
		for _, m := range re.FindAllStringSubmatch(t, -1) {
			ids = append(ids, m[1])
		}
	}
	return ids
}

// ---- media ----

// liFetchMedia opens a public https file for upload, without the
// credential, refusing it above max bytes.
func (c *liClient) fetchMedia(ctx context.Context, raw string, max int64) (io.ReadCloser, int64, string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
		return nil, 0, "", fmt.Errorf("%q is not a public https URL", raw)
	}
	u, err := c.g.ValidateURL(raw)
	if err != nil {
		return nil, 0, "", errors.New("the media URL was refused: it must be a public https address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, "", errors.New("the media URL could not be read")
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	res, err := c.up.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, 0, "", cerr
		}
		return nil, 0, "", errors.New("the media URL could not be fetched")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, 0, "", fmt.Errorf("the media URL answered %d", res.StatusCode)
	}
	if res.ContentLength > max {
		res.Body.Close()
		return nil, 0, "", fmt.Errorf("the file is %s MB; LinkedIn takes at most %d MB here", strconv.FormatFloat(float64(res.ContentLength)/(1<<20), 'f', 1, 64), max>>20)
	}
	ct := strings.TrimSpace(strings.Split(res.Header.Get("Content-Type"), ";")[0])
	return res.Body, res.ContentLength, ct, nil
}

// readMedia reads a whole file of unknown size, up to max bytes.
func readMedia(rc io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil {
		return nil, errors.New("the media could not be downloaded")
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("the file is larger than %d MB, LinkedIn's limit here", max>>20)
	}
	return data, nil
}

// uploadAllowed: an upload URL LinkedIn handed out is on LinkedIn's hosts
// (or the API's own host); the token is sent nowhere else.
func (c *liClient) uploadAllowed(raw string) (*url.URL, error) {
	u, err := c.g.ValidateURL(raw)
	if err != nil {
		return nil, errors.New("LinkedIn's upload address was refused")
	}
	host := strings.ToLower(u.Hostname())
	api, _ := url.Parse(c.api.base)
	if host == "linkedin.com" || strings.HasSuffix(host, ".linkedin.com") || (api != nil && strings.EqualFold(u.Host, api.Host)) {
		return u, nil
	}
	return nil, errors.New("LinkedIn's upload address is not on a LinkedIn host; nothing was sent")
}

// upload PUTs one file or part to an upload URL from LinkedIn and returns
// its ETag (the Videos API collects them). The Images and Documents APIs
// want the token on the upload; a video part's URL is signed and goes
// without it.
func (c *liClient) upload(ctx context.Context, raw string, body io.Reader, size int64, contentType string, auth bool) (string, error) {
	u, err := c.uploadAllowed(raw)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), body)
	if err != nil {
		return "", errors.New("the upload could not be prepared")
	}
	if size >= 0 {
		req.ContentLength = size
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.token())
	}
	res, err := c.up.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		return "", errors.New("the upload to LinkedIn failed")
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 300 {
		return "", c.fail(&liReply{status: res.StatusCode, data: data, header: res.Header}, liNeed{})
	}
	return strings.Trim(res.Header.Get("ETag"), `"`), nil
}

// Limits of LinkedIn's media APIs (images are capped in pixels, 36,152,320,
// not in bytes), and what the connector holds in memory when a server does
// not say a file's size.
const (
	liMaxImage    = 36 << 20
	liMaxDocument = 100 << 20
	liMaxVideo    = 500 << 20
	liMaxBuffered = 64 << 20
)

// How often and how long an upload's processing is awaited before the post
// that uses it (tests shorten both). A video still processing after the
// wait is left for a later call, by its URN.
var (
	liPollEvery = 2 * time.Second
	liMediaWait = 30 * time.Second
)

// liMediaNeed is what uploading for an owner needs.
func liMediaNeed(owner string) liNeed {
	if strings.HasPrefix(owner, "urn:li:organization:") {
		return liNeedOrgPost
	}
	return liNeedMemberPost
}

// source opens a file to upload and its size, holding it in memory (up to
// liMaxBuffered) when its server does not send a length.
func (c *liClient) source(ctx context.Context, raw string, max int64) (io.Reader, int64, string, func(), error) {
	rc, size, ct, err := c.fetchMedia(ctx, raw, max)
	if err != nil {
		return nil, 0, "", nil, err
	}
	if size >= 0 {
		return rc, size, ct, func() { rc.Close() }, nil
	}
	defer rc.Close()
	data, err := readMedia(rc, min(max, liMaxBuffered))
	if err != nil {
		return nil, 0, "", nil, err
	}
	return bytes.NewReader(data), int64(len(data)), ct, func() {}, nil
}

// uploadFile puts a file through the Images or Documents API (kind
// "images" or "documents"): register it for its owner, PUT it, return its
// URN.
func (c *liClient) uploadFile(ctx context.Context, kind, owner, src string, max int64) (string, error) {
	body, size, ct, done, err := c.source(ctx, src, max)
	if err != nil {
		return "", err
	}
	defer done()
	r, err := c.write(ctx, http.MethodPost, "/rest/"+kind+"?action=initializeUpload", map[string]any{"initializeUploadRequest": map[string]any{"owner": owner}}, "", liMediaNeed(owner))
	if err != nil {
		return "", err
	}
	var out struct {
		Value struct {
			UploadURL string `json:"uploadUrl"`
			Image     string `json:"image"`
			Document  string `json:"document"`
		} `json:"value"`
	}
	_ = json.Unmarshal(r.data, &out)
	urn := out.Value.Image + out.Value.Document
	if out.Value.UploadURL == "" || urn == "" {
		return "", errors.New("LinkedIn did not give an upload address")
	}
	if _, err := c.upload(ctx, out.Value.UploadURL, body, size, ct, true); err != nil {
		return "", err
	}
	return urn, nil
}

// uploadVideo puts an MP4 through the Videos API: register it with its
// size, PUT each part LinkedIn asks for, then finalize with the parts'
// ETags in order.
func (c *liClient) uploadVideo(ctx context.Context, owner, src string) (string, error) {
	body, size, _, done, err := c.source(ctx, src, liMaxVideo)
	if err != nil {
		return "", err
	}
	defer done()
	init := map[string]any{"initializeUploadRequest": map[string]any{"owner": owner, "fileSizeBytes": size, "uploadCaptions": false, "uploadThumbnail": false}}
	r, err := c.write(ctx, http.MethodPost, "/rest/videos?action=initializeUpload", init, "", liMediaNeed(owner))
	if err != nil {
		return "", err
	}
	var out struct {
		Value struct {
			Video        string `json:"video"`
			UploadToken  string `json:"uploadToken"`
			Instructions []struct {
				UploadURL string `json:"uploadUrl"`
				FirstByte int64  `json:"firstByte"`
				LastByte  int64  `json:"lastByte"`
			} `json:"uploadInstructions"`
		} `json:"value"`
	}
	_ = json.Unmarshal(r.data, &out)
	parts := out.Value.Instructions
	if out.Value.Video == "" || len(parts) == 0 {
		return "", errors.New("LinkedIn did not give upload addresses for the video")
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].FirstByte < parts[j].FirstByte })
	next := int64(0)
	etags := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.FirstByte != next || p.LastByte < p.FirstByte || p.LastByte >= size {
			return "", errors.New("LinkedIn's upload instructions do not match the video's size")
		}
		n := p.LastByte - p.FirstByte + 1
		etag, err := c.upload(ctx, p.UploadURL, io.LimitReader(body, n), n, "application/octet-stream", false)
		if err != nil {
			return "", err
		}
		etags = append(etags, etag)
		next = p.LastByte + 1
	}
	if next != size {
		return "", errors.New("LinkedIn's upload instructions do not match the video's size")
	}
	fin := map[string]any{"finalizeUploadRequest": map[string]any{"video": out.Value.Video, "uploadToken": out.Value.UploadToken, "uploadedPartIds": etags}}
	if _, err := c.write(ctx, http.MethodPost, "/rest/videos?action=finalizeUpload", fin, "", liMediaNeed(owner)); err != nil {
		return "", err
	}
	return out.Value.Video, nil
}

// mediaStatus waits up to wait for an upload to be processed and returns
// its status (AVAILABLE, PROCESSING, PROCESSING_FAILED…), "" when it
// cannot be read (a member token may not read its images back).
func (c *liClient) mediaStatus(ctx context.Context, urn string, wait time.Duration) string {
	kind := ""
	switch {
	case strings.HasPrefix(urn, "urn:li:image:"):
		kind = "images"
	case strings.HasPrefix(urn, "urn:li:video:"):
		kind = "videos"
	case strings.HasPrefix(urn, "urn:li:document:"):
		kind = "documents"
	default:
		return ""
	}
	deadline := time.Now().Add(wait)
	for {
		var out struct {
			Status string `json:"status"`
			Reason string `json:"processingFailureReason"`
		}
		if c.get(ctx, "/rest/"+kind+"/"+liEsc(urn), liNeed{}, &out) != nil {
			return ""
		}
		if (out.Status != "PROCESSING" && out.Status != "WAITING_UPLOAD") || !time.Now().Add(liPollEvery).Before(deadline) {
			if out.Reason != "" {
				return out.Status + " (" + out.Reason + ")"
			}
			return out.Status
		}
		select {
		case <-ctx.Done():
			return out.Status
		case <-time.After(liPollEvery):
		}
	}
}

var (
	liMetaTag  = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	liAttr     = regexp.MustCompile(`(?is)\b(property|name|content)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	liTitleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

// preview reads a page's own title, description and image (Open Graph,
// else its <title>): LinkedIn does not read the page of a link post, the
// post must carry them.
func (c *liClient) preview(ctx context.Context, raw string) (title, desc, image string) {
	rc, _, ct, err := c.fetchMedia(ctx, raw, 16<<20)
	if err != nil {
		return "", "", ""
	}
	defer rc.Close()
	if ct != "" && !strings.Contains(ct, "html") {
		return "", "", ""
	}
	data, _ := io.ReadAll(io.LimitReader(rc, 512<<10))
	for _, tag := range liMetaTag.FindAllString(string(data), 300) {
		var key, val string
		for _, m := range liAttr.FindAllStringSubmatch(tag, -1) {
			if strings.EqualFold(m[1], "content") {
				val = m[2] + m[3]
			} else {
				key = strings.ToLower(m[2] + m[3])
			}
		}
		val = strings.TrimSpace(html.UnescapeString(val))
		switch key {
		case "og:title", "twitter:title":
			title = cmp.Or(title, val)
		case "og:description", "twitter:description", "description":
			desc = cmp.Or(desc, val)
		case "og:image", "og:image:secure_url", "twitter:image":
			image = cmp.Or(image, val)
		}
	}
	if title == "" {
		if m := liTitleTag.FindStringSubmatch(string(data)); m != nil {
			title = strings.TrimSpace(html.UnescapeString(m[1]))
		}
	}
	if img := image; img != "" {
		image = ""
		if base, err := url.Parse(raw); err == nil {
			if u, err := base.Parse(img); err == nil && (u.Scheme == "https" || u.Scheme == base.Scheme) {
				image = u.String()
			}
		}
	}
	return cutBytes(title, 390), cutBytes(desc, 4000), image
}

// ---- little text ----

var liMention = regexp.MustCompile(`^@\[([^\]\n]+)\]\((urn:li:(?:person|organization):[A-Za-z0-9_-]+)\)`)

// liLittle writes plain text in LinkedIn's "little" format: its reserved
// characters escaped, except a mention written @[Exact Name](urn:li:…) and
// a #hashtag, which stay what they are.
func liLittle(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '@' {
			if m := liMention.FindStringSubmatch(s[i:]); m != nil {
				b.WriteString("@[" + liEscLittle(m[1]) + "](" + m[2] + ")")
				i += len(m[0])
				continue
			}
		}
		if s[i] == '#' && (i == 0 || !liWordBefore(s[:i])) {
			if r, _ := utf8.DecodeRuneInString(s[i+1:]); unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteByte('#')
				i++
				for i < len(s) {
					r, n := utf8.DecodeRuneInString(s[i:])
					if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
						break
					}
					b.WriteString(s[i : i+n])
					i += n
				}
				continue
			}
		}
		if strings.IndexByte(`|{}@[]()<>#\*_~`, s[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func liEscLittle(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(`|{}@[]()<>#\*_~`, s[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func liWordBefore(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '&'
}

var liHashtagTemplate = regexp.MustCompile(`\{hashtag\|\\?[#＃]\|([^}]*)\}`)

// liPlain reads little text back as plain text: hashtag templates become
// #tags and escapes are dropped; mentions keep their @[Name](urn) form.
func liPlain(s string) string {
	s = liHashtagTemplate.ReplaceAllString(s, "#$1")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(`|{}@[]()<>#\*_~`, s[i+1]) >= 0 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ---- linkedin: the member and their Pages ----

func init() { register(linkedinConnector{}) }

// linkedinConnector posts, comments and reacts as the member or a Page they
// administer, and reads posts, comments and analytics.
type linkedinConnector struct {
	// api and oauth are LinkedIn's hosts; tests point them at a fake.
	api, oauth string
}

func (c linkedinConnector) hosts() (string, string) {
	return cmp.Or(c.api, liAPIBase), cmp.Or(c.oauth, liOAuthBase)
}

// The scopes the tools need, with the product that grants them and the
// role the member must hold.
const liProductOrg = liProductCM + " (the " + liProductAds + " grants it too)"

var (
	liNeedProfile    = liNeed{scopes: []string{"openid", "profile", "r_basicprofile"}, product: liProductOIDC}
	liNeedMemberPost = liNeed{scopes: []string{"w_member_social"}, product: liProductShare}
	liNeedMemberFeed = liNeed{scopes: []string{"w_member_social_feed", "w_member_social"}, product: liProductCM}
	liNeedOrgPost    = liNeed{scopes: []string{"w_organization_social"}, product: liProductOrg, role: "an administrator, content administrator or direct sponsored content poster of the Page"}
	liNeedOrgRead    = liNeed{scopes: []string{"r_organization_social"}, product: liProductOrg, role: "an administrator, content administrator or analyst of the Page"}
	liNeedOrgFeed    = liNeed{scopes: []string{"w_organization_social_feed", "w_organization_social"}, product: liProductCM, role: "an administrator, content administrator or direct sponsored content poster of the Page"}
	liNeedFeedRead   = liNeed{scopes: []string{"r_organization_social_feed", "r_organization_social", "r_member_social_feed", "r_member_social"}, product: liProductCM, role: "an administrator, content administrator or analyst of the Page that wrote the post"}
	liNeedOrgAdmin   = liNeed{scopes: []string{"rw_organization_admin", "r_organization_admin"}, product: liProductOrg, role: "an administrator of the Page"}
	liNeedOrgStats   = liNeed{scopes: []string{"rw_organization_admin"}, product: liProductOrg, role: "an administrator of the Page"}
	liNeedFollowers  = liNeed{scopes: []string{"rw_organization_admin", "r_organization_admin", "r_organization_social", "r_organization_followers"}, product: liProductOrg, role: "an administrator of the Page"}
	liNeedPostStats  = liNeed{scopes: []string{"r_member_postAnalytics"}, product: liProductCM}
	liNeedProfStats  = liNeed{scopes: []string{"r_member_profileAnalytics"}, product: liProductCM}
	liNeedAnyPost    = liNeed{scopes: []string{"w_member_social", "w_organization_social"}, product: liProductShare + " or the " + liProductCM, role: "the post's author, or an administrator of the Page that wrote it"}
)

// liSecretParts are the credential's fields; scopes says which to pick in
// the token generator.
func liSecretParts(scopes string) []Field {
	return []Field{
		{Key: "accessToken", Label: "Access token", Type: "password", Required: true, Hint: "In the LinkedIn developer portal, open LinkedIn's token generator (Docs and tools → OAuth Token Tools → Create token), pick your app and the scopes " + scopes + ", allow access, then copy the access token. It lasts 60 days."},
		{Key: "refreshToken", Label: "Refresh token", Type: "password", Hint: "Optional. Only when LinkedIn gave one with the token (programmatic refresh tokens are enabled for some apps): with the client ID and secret, the gateway renews the access token itself until the refresh token expires."},
		{Key: "clientId", Label: "Client ID", Type: "text", Hint: "Optional. Your app in the developer portal → Auth tab → Client ID. With the secret, the gateway reads the token's scopes and expiry date and can renew it."},
		{Key: "clientSecret", Label: "Client secret", Type: "password", Hint: "Optional. Your app → Auth tab → Primary Client Secret. Kept in the vault; agents never see it."},
	}
}

func liVersionField() Field {
	return Field{Key: "apiVersion", Label: "API version", Type: "text", Placeholder: liVersion, Hint: "LinkedIn's Marketing API version, YYYYMM. Empty: " + liVersion + ", the one these tools are written for. Set a newer one only if LinkedIn sunsets it before Exorails updates the connector."}
}

var liVersionRe = regexp.MustCompile(`^20[2-9][0-9](0[1-9]|1[0-2])$`)

func liValidateVersion(cfg, out Config) error {
	if v := cfg.str("apiVersion", ""); v != "" {
		if !liVersionRe.MatchString(v) {
			return errors.New("the API version must be YYYYMM, like " + liVersion)
		}
		out["apiVersion"] = v
	}
	return nil
}

func (linkedinConnector) Spec() Spec {
	return Spec{
		Type: "linkedin", Name: "LinkedIn", SecretKind: "credentials",
		Description: "Post (text, links, images, video, documents, polls), comment and react on LinkedIn as a member or as the company Pages they administer; read posts, comments, reactions and Page, post and profile analytics. Runs on your own LinkedIn developer app and its token. Every tool is exposed, writes included.",
		SecretLabel: "LinkedIn access token", SecretHint: "A token from LinkedIn's token generator, for your own app",
		SecretParts: liSecretParts("openid profile w_member_social (and, with the Community Management API, r_organization_social w_organization_social rw_organization_admin r_organization_social_feed w_organization_social_feed w_member_social_feed r_organization_followers r_member_postAnalytics r_member_profileAnalytics)"),
		Fields: []Field{
			{Key: "organizationIds", Label: "Allowed Pages", Type: "textarea", Placeholder: "12345678\nurn:li:organization:87654321", Hint: "Page ids (the number in the Page's admin address, linkedin.com/company/<id>/admin) or URNs, one per line. Empty: every Page the member has a role on. When set, the tools refuse any other Page."},
			{Key: "defaultAuthor", Label: "Act as", Type: "text", Placeholder: "member", Default: "member", Hint: "Who posts, comments and reacts when the agent does not say: member, or a Page id."},
			{Key: "defaultVisibility", Label: "Default visibility", Type: "select", Options: []string{"PUBLIC", "CONNECTIONS", "LOGGED_IN"}, Default: "PUBLIC", Hint: "Of a post whose visibility the agent does not set. CONNECTIONS is for member posts."},
			liVersionField(),
		},
		Docs: "/docs/connectors/linkedin",
	}
}

func (linkedinConnector) Validate(cfg Config) (Config, error) {
	out := Config{}
	if err := liValidateVersion(cfg, out); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, v := range cfg.list("organizationIds") {
		id, ok := liOrgID(v)
		if !ok {
			return nil, fmt.Errorf("%q is not a Page id: use the number in the Page's admin address (linkedin.com/company/<id>/admin) or its URN, urn:li:organization:<id>", v)
		}
		ids = appendOnce(ids, id)
	}
	out["organizationIds"] = ids
	author := "member"
	if v := cfg.str("defaultAuthor", "member"); !strings.EqualFold(v, "member") {
		id, ok := liOrgID(v)
		if !ok {
			return nil, errors.New("act as must be member or a Page id")
		}
		if len(ids) > 0 && !slices.Contains(ids, id) {
			return nil, errors.New("act as names a Page outside the allowed Pages")
		}
		author = id
	}
	out["defaultAuthor"] = author
	vis := strings.ToUpper(cfg.str("defaultVisibility", "PUBLIC"))
	if !slices.Contains([]string{"PUBLIC", "CONNECTIONS", "LOGGED_IN"}, vis) {
		return nil, errors.New("the default visibility must be PUBLIC, CONNECTIONS or LOGGED_IN")
	}
	out["defaultVisibility"] = vis
	return out, nil
}

const (
	liAsProp   = `"as":{"type":"string","description":"Who acts: member (the token's member) or a Page id, URN or vanity name. Default from the connector's options."}`
	liPageProp = `"page":{"type":"string","description":"Page id, URN (urn:li:organization:…), link or vanity name. Default: the connector's Page when there is one."}`
	liPostProp = `"post":{"type":"string","description":"Post URN (urn:li:share:…, urn:li:ugcPost:…) or its link."}`
	liPaging   = `"count":{"type":"integer","description":"default 10, max 100"},"start":{"type":"integer","description":"offset, for the next page"}`
	liRange    = `"from":{"type":"string","description":"YYYY-MM-DD, first day"},"to":{"type":"string","description":"YYYY-MM-DD, last day (default today)"}`
)

func (linkedinConnector) Tools(cfg Config) []model.ToolSnapshot {
	limit := ""
	if ids := cfg.list("organizationIds"); len(ids) > 0 {
		limit = " Limited to the Pages " + strings.Join(ids, ", ") + "."
	}
	return []model.ToolSnapshot{
		tool("whoami", "Who is connected", "The LinkedIn member the token belongs to, the token's scopes and expiry date (when the app's client ID and secret were given), and the Pages the member has a role on.", `{"type":"object","properties":{}}`, true, false),
		tool("list_pages", "List Pages", "The company Pages the member has an approved role on (administrator, content administrator, analyst…), with their ids. Needs the Community Management API."+limit, `{"type":"object","properties":{}}`, true, false),
		tool("get_page", "Read a Page", "A Page's details: name, vanity name, website, description, industries, size, locations."+limit, `{"type":"object","properties":{`+liPageProp+`}}`, true, false),
		tool("page_followers_count", "Page follower count", "How many members follow a Page."+limit, `{"type":"object","properties":{`+liPageProp+`}}`, true, false),
		tool("list_page_posts", "List a Page's posts", "A Page's posts, newest first: URN, date, kind, state and the start of the text. Needs the Community Management API."+limit, `{"type":"object","properties":{`+liPageProp+`,`+liPaging+`,"sortBy":{"type":"string","enum":["LAST_MODIFIED","CREATED"]}}}`, true, false),
		tool("get_post", "Read a post", "One post: author, dates, visibility, text, content (link, images, video, document, poll with votes), and its reaction and comment counts.", `{"type":"object","properties":{`+liPostProp+`},"required":["post"]}`, true, false),
		tool("list_comments", "List comments", "The comments on a post (or the replies to a comment, given its URN as post): comment URN, author, date, text. Commenters' data is shown, never kept.", `{"type":"object","properties":{`+liPostProp+`,`+liPaging+`},"required":["post"]}`, true, false),
		tool("list_reactions", "List reactions", "Who reacted to a post or comment and how (LIKE, PRAISE, EMPATHY, INTEREST, APPRECIATION, ENTERTAINMENT), newest first. Members' data is shown, never kept.", `{"type":"object","properties":{"target":{"type":"string","description":"Post or comment URN"},`+liPaging+`},"required":["target"]}`, true, false),
		tool("page_stats", "Page analytics", "A Page's analytics. report=followers: the followers by function, seniority, industry, country and size (no dates), or the followers gained per period (with from); report=visitors: page views by section and visitor demographics, or views per period; report=posts: impressions, clicks, reactions, comments, shares and engagement of the Page's posts, in total or per period. LinkedIn keeps the last 12 months. Needs the Community Management API and the administrator role."+limit, `{"type":"object","properties":{`+liPageProp+`,"report":{"type":"string","enum":["followers","visitors","posts"]},`+liRange+`,"granularity":{"type":"string","enum":["DAY","WEEK","MONTH"],"description":"per period, with from (WEEK: followers only); default DAY"}},"required":["report"]}`, true, false),
		tool("post_stats", "Page post analytics", "Impressions, unique impressions, clicks, reactions, comments, shares and engagement rate of a Page's posts (organic, last 12 months)."+limit, `{"type":"object","properties":{`+liPageProp+`,"posts":{"type":"array","items":{"type":"string"},"description":"post URNs of the Page, up to 50"}},"required":["posts"]}`, true, false),
		tool("member_post_stats", "Member post analytics", "Analytics of the member's own posts, of one post or all of them: impressions, members reached, reactions, comments, reshares (and more metrics LinkedIn offers, such as LINK_CLICKS or, for a video, VIDEO_PLAY, VIDEO_VIEWER, VIDEO_WATCH_TIME). One LinkedIn call per metric. Needs the scope r_member_postAnalytics (Community Management API).", `{"type":"object","properties":{"post":{"type":"string","description":"a post URN of the member; omit for all their posts"},"metrics":{"type":"array","items":{"type":"string"},"description":"default IMPRESSION, MEMBERS_REACHED, REACTION, COMMENT, RESHARE"},`+liRange+`,"daily":{"type":"boolean","description":"per day instead of a total, within from/to"}}}`, true, false),
		tool("profile_stats", "Member follower analytics", "How many members follow the member, and with from/to the followers gained per day. Needs the scope r_member_profileAnalytics (Community Management API).", `{"type":"object","properties":{`+liRange+`}}`, true, false),
		tool("create_post", "Publish a post", "Publish a post now, as the member or a Page: text with mentions and hashtags, and at most one of a link card, 1 to 20 images, a video, a document, a poll or a reshare. Media are given by public https URL and uploaded to LinkedIn for you. Returns the post's URN and link. Never sent twice."+limit, liCreatePostSchema, false, false),
		tool("edit_post", "Edit a post", "Change a published post's text (LinkedIn lets only the text, the call-to-action label and the landing page change).", `{"type":"object","properties":{`+liPostProp+`,"text":{"type":"string","description":"the new text, same format as create_post"},"callToAction":{"type":"string","description":"APPLY, DOWNLOAD, VIEW_QUOTE, LEARN_MORE, SIGN_UP, SUBSCRIBE, REGISTER, JOIN, ATTEND, REQUEST_DEMO, SEE_MORE, BUY_NOW, SHOP_NOW"},"landingPage":{"type":"string"}},"required":["post"]}`, false, true),
		tool("delete_post", "Delete a post", "Delete a post of the member or of a Page. Cannot be undone.", `{"type":"object","properties":{`+liPostProp+`},"required":["post"]}`, false, true),
		tool("comment", "Comment", "Comment on a post as the member or a Page, or reply to a comment (replyTo). Returns the comment's URN.", `{"type":"object","properties":{`+liPostProp+`,"text":{"type":"string"},"replyTo":{"type":"string","description":"URN of the comment to reply to"},`+liAsProp+`},"required":["text"]}`, false, false),
		tool("edit_comment", "Edit a comment", "Change the text of a comment written as the member or a Page.", `{"type":"object","properties":{"comment":{"type":"string","description":"comment URN, urn:li:comment:(…)"},"text":{"type":"string"},`+liAsProp+`},"required":["comment","text"]}`, false, true),
		tool("delete_comment", "Delete a comment", "Delete a comment written as the member or a Page (a Page may also delete comments on its own posts).", `{"type":"object","properties":{"comment":{"type":"string","description":"comment URN, urn:li:comment:(…)"},`+liAsProp+`},"required":["comment"]}`, false, true),
		tool("react", "React", "React to a post or comment as the member or a Page.", `{"type":"object","properties":{"target":{"type":"string","description":"post or comment URN"},"type":{"type":"string","enum":["LIKE","PRAISE","EMPATHY","INTEREST","APPRECIATION","ENTERTAINMENT"],"description":"default LIKE"},`+liAsProp+`},"required":["target"]}`, false, false),
		tool("unreact", "Remove a reaction", "Remove the member's or a Page's reaction from a post or comment.", `{"type":"object","properties":{"target":{"type":"string","description":"post or comment URN"},`+liAsProp+`},"required":["target"]}`, false, false),
		tool("set_comments", "Open or close comments", "Allow or disable comments on a post of the member or a Page. Disabling comments deletes every existing comment on the post.", `{"type":"object","properties":{`+liPostProp+`,"open":{"type":"boolean"},`+liAsProp+`},"required":["post","open"]}`, false, true),
		tool("api_request", "Call the LinkedIn API", "Any other call to LinkedIn's API with this token (GET, POST or DELETE on /rest/… with the versioned headers, or /v2/…): what the other tools do not cover. The host is fixed; the answer is cut at 200 KB. A write is sent once."+limit, liAPIRequestSchema, false, true),
	}
}

const liCreatePostSchema = `{"type":"object","properties":{` + liAsProp + `,
"text":{"type":"string","description":"The post's text, plain: LinkedIn's reserved characters are escaped for you. Mention with @[Exact Name](urn:li:organization:123) or @[Name](urn:li:person:…); #hashtags work as written."},
"visibility":{"type":"string","enum":["PUBLIC","CONNECTIONS","LOGGED_IN"]},
"link":{"type":"object","properties":{"url":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"thumbnailUrl":{"type":"string"}},"required":["url"],"description":"A link card. LinkedIn does not read the page: title, description and image come from the page's own tags when not given."},
"images":{"type":"array","items":{"type":"object","properties":{"url":{"type":"string"},"altText":{"type":"string"}},"required":["url"]},"description":"1 to 20 images (JPG, PNG, GIF) by public https URL."},
"video":{"type":"object","properties":{"url":{"type":"string"},"title":{"type":"string"}},"required":["url"],"description":"An MP4 by public https URL, 3 s to 30 min, up to 500 MB."},
"document":{"type":"object","properties":{"url":{"type":"string"},"title":{"type":"string"}},"required":["url","title"],"description":"A PDF, PPT, PPTX, DOC or DOCX by public https URL, up to 100 MB and 300 pages."},
"poll":{"type":"object","properties":{"question":{"type":"string","description":"up to 140 characters"},"options":{"type":"array","items":{"type":"string"},"description":"2 to 4, up to 30 characters each"},"duration":{"type":"string","enum":["ONE_DAY","THREE_DAYS","SEVEN_DAYS","FOURTEEN_DAYS"]}},"required":["question","options"]},
"reshareOf":{"type":"string","description":"URN of a post to reshare, with text as the commentary"},
"mediaUrn":{"type":"string","description":"an image, video or document already uploaded (urn:li:image:…, urn:li:video:…, urn:li:document:…), such as a video still processing at an earlier call"},
"mediaTitle":{"type":"string","description":"title (video, document) or alt text (image) for mediaUrn"},
"disableReshare":{"type":"boolean"}}}`

// liPage is a Page the member has a role on.
type liPage struct {
	ID, Name, Vanity string
	Roles            []string
}

type liSession struct {
	c     *liClient
	cfg   Config
	allow map[string]bool

	mu       sync.Mutex
	member   string // urn:li:person:…
	name     string
	whoAt    time.Time
	pages    []liPage
	pagesErr error
	pagesAt  time.Time
	orgNames map[string]string
	terms    map[string]string // function and seniority URNs → names
}

var _ Session = (*liSession)(nil)

func liAllowSet(ids []string) map[string]bool {
	m := map[string]bool{}
	for _, v := range ids {
		if id, ok := liOrgID(v); ok {
			m[id] = true
		}
	}
	return m
}

func (c linkedinConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	sec, err := liParseSecret(secret)
	if err != nil {
		return nil, err
	}
	api, oauth := c.hosts()
	cl, err := newLIClient(g, api, oauth, cfg.str("apiVersion", ""), sec)
	if err != nil {
		return nil, err
	}
	cl.throttle = "LinkedIn's call limit is reached for this app or member (in the Community Management API's Development tier: 500 calls a day for the app, 100 per member)"
	s := &liSession{c: cl, cfg: cfg, allow: liAllowSet(cfg.list("organizationIds")), orgNames: map[string]string{}}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.identify(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

// whoIs learns the member behind the token: OpenID's userinfo, else the
// lite profile (/v2/me with r_basicprofile, which the Community Management
// and Advertising APIs grant instead of OpenID). Only a refused token or a
// used-up limit is an error; a token that may read neither gives "".
func (c *liClient) whoIs(ctx context.Context) (urn, name string, err error) {
	r, err := c.send(ctx, http.MethodGet, "/v2/userinfo", nil, "")
	if err != nil {
		return "", "", err
	}
	var ui struct {
		Sub        string `json:"sub"`
		Name       string `json:"name"`
		GivenName  string `json:"given_name"`
		FamilyName string `json:"family_name"`
	}
	if r.status < 300 && json.Unmarshal(r.data, &ui) == nil && ui.Sub != "" {
		return "urn:li:person:" + ui.Sub, cmp.Or(strings.TrimSpace(ui.Name), strings.TrimSpace(ui.GivenName+" "+ui.FamilyName)), nil
	}
	if r.status == http.StatusUnauthorized || r.status == http.StatusTooManyRequests {
		return "", "", c.fail(r, liNeedProfile)
	}
	r, err = c.send(ctx, http.MethodGet, "/v2/me", nil, "")
	if err != nil {
		return "", "", err
	}
	var me struct {
		ID    string `json:"id"`
		First string `json:"localizedFirstName"`
		Last  string `json:"localizedLastName"`
	}
	if r.status < 300 && json.Unmarshal(r.data, &me) == nil && me.ID != "" {
		return "urn:li:person:" + me.ID, strings.TrimSpace(me.First + " " + me.Last), nil
	}
	if r.status == http.StatusUnauthorized || r.status == http.StatusTooManyRequests {
		return "", "", c.fail(r, liNeedProfile)
	}
	return "", "", nil
}

// identify learns the member; a token that cannot read the profile is
// noted, the member's own actions need it.
func (s *liSession) identify(ctx context.Context) error {
	urn, name, err := s.c.whoIs(ctx)
	if err != nil {
		return err
	}
	if urn == "" {
		s.c.warn("the token cannot read the member's profile (scopes openid and profile from " + liProductOIDC + ", or r_basicprofile from the " + liProductCM + "): posting, commenting and reacting as the member need it")
	}
	s.setMember(urn, name)
	return nil
}

func (s *liSession) setMember(urn, name string) {
	s.mu.Lock()
	s.member, s.name, s.whoAt = urn, name, time.Now()
	s.mu.Unlock()
}

func (s *liSession) memberURN() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.member
}

// Ping checks the token and learns what it reaches: the member, the
// token's scopes and expiry, the Pages.
func (s *liSession) Ping(ctx context.Context) error {
	s.mu.Lock()
	stale := time.Since(s.whoAt) > time.Minute
	s.mu.Unlock()
	if stale {
		if err := s.identify(ctx); err != nil {
			return err
		}
	}
	s.c.introspect(ctx)
	if _, err := s.listPages(ctx, true); IsKind(err, ErrKindAuth) {
		return err
	}
	return nil
}

func (s *liSession) Facts() map[string]any {
	f := map[string]any{}
	s.mu.Lock()
	if s.member != "" {
		f["account"] = cmp.Or(s.name, s.member)
		f["member"] = s.member
	}
	if !s.pagesAt.IsZero() && s.pagesErr == nil {
		pages := make([]string, 0, len(s.pages))
		for _, p := range s.pages {
			pages = append(pages, fmt.Sprintf("%s (%s): %s", cmp.Or(p.Name, "Page"), p.ID, strings.Join(p.Roles, ", ")))
		}
		f["pages"] = pages
	}
	s.mu.Unlock()
	s.c.facts(f)
	return f
}

func (s *liSession) Close() error { return nil }

// listPages lists the Pages the member has an approved role on, with their
// names: one lookup per Page, the Development tier refusing batch reads.
// The list is kept ten minutes.
func (s *liSession) listPages(ctx context.Context, fresh bool) ([]liPage, error) {
	s.mu.Lock()
	if !fresh && !s.pagesAt.IsZero() && time.Since(s.pagesAt) < 10*time.Minute {
		defer s.mu.Unlock()
		return s.pages, s.pagesErr
	}
	s.mu.Unlock()
	pages, err := s.fetchPages(ctx)
	if err != nil && !IsKind(err, ErrKindAuth) && !IsRateLimited(err) {
		s.c.warn("Pages: " + err.Error())
	}
	s.mu.Lock()
	s.pages, s.pagesErr, s.pagesAt = pages, err, time.Now()
	s.mu.Unlock()
	return pages, err
}

func (s *liSession) fetchPages(ctx context.Context) ([]liPage, error) {
	if r := s.c.lacks(liNeedOrgAdmin); r != nil {
		return nil, errors.New(r.Text)
	}
	byID := map[string]*liPage{}
	var order []string
	for start := 0; start < 1000; start += 100 {
		var out struct {
			Elements []struct {
				Organization       string `json:"organization"`
				OrganizationTarget string `json:"organizationTarget"`
				Role               string `json:"role"`
			} `json:"elements"`
		}
		if err := s.c.get(ctx, "/rest/organizationAcls"+liQuery("q", "roleAssignee", "state", "APPROVED", "count", "100", "start", strconv.Itoa(start)), liNeedOrgAdmin, &out); err != nil {
			return nil, err
		}
		for _, e := range out.Elements {
			id, ok := liOrgID(cmp.Or(e.Organization, e.OrganizationTarget))
			if !ok {
				continue
			}
			p := byID[id]
			if p == nil {
				p = &liPage{ID: id}
				byID[id] = p
				order = append(order, id)
			}
			p.Roles = appendOnce(p.Roles, e.Role)
		}
		if len(out.Elements) < 100 {
			break
		}
	}
	pages := make([]liPage, 0, len(order))
	for _, id := range order {
		if len(s.allow) > 0 && !s.allow[id] {
			continue
		}
		p := *byID[id]
		if len(pages) < 25 {
			var org struct {
				Name   string `json:"localizedName"`
				Vanity string `json:"vanityName"`
			}
			if s.c.get(ctx, "/rest/organizations/"+id, liNeedOrgAdmin, &org) == nil {
				p.Name, p.Vanity = org.Name, org.Vanity
				s.rememberOrg(id, org.Name)
			}
		}
		pages = append(pages, p)
	}
	return pages, nil
}

func (s *liSession) rememberOrg(id, name string) {
	if name == "" {
		return
	}
	s.mu.Lock()
	s.orgNames[id] = name
	s.mu.Unlock()
}

// who renders an actor URN: a Page by its name when known, the member by
// theirs; other members as their URN (LinkedIn gives no names).
func (s *liSession) who(urn string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if urn == s.member && s.name != "" {
		return s.name + " (" + urn + ")"
	}
	if id, ok := liOrgID(urn); ok && strings.HasPrefix(urn, "urn:li:organization") {
		if n := s.orgNames[id]; n != "" {
			return n + " (" + urn + ")"
		}
	}
	return urn
}

var liVanityRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// pageID resolves a Page given by id, URN, link or vanity name and checks
// it against the allowed Pages. Empty: the default author when it is a
// Page, else the only Page within reach.
func (s *liSession) pageID(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if d := s.cfg.str("defaultAuthor", "member"); !strings.EqualFold(d, "member") {
			raw = d
		} else if len(s.allow) == 1 {
			for id := range s.allow {
				raw = id
			}
		} else if pages, err := s.listPages(ctx, false); err == nil && len(pages) == 1 {
			raw = pages[0].ID
		} else {
			return "", errors.New("page is required: give the Page's id (list_pages lists them)")
		}
	}
	id, ok := liOrgID(raw)
	if !ok {
		vanity := strings.Trim(strings.TrimPrefix(raw, "@"), "/ ")
		if !liVanityRe.MatchString(vanity) {
			return "", fmt.Errorf("%q is not a Page: give its id, URN, link or vanity name", raw)
		}
		var out struct {
			Elements []struct {
				ID   int64  `json:"id"`
				Name string `json:"localizedName"`
			} `json:"elements"`
		}
		if err := s.c.get(ctx, "/rest/organizations"+liQuery("q", "vanityName", "vanityName", liEsc(vanity)), liNeedOrgAdmin, &out); err != nil {
			return "", err
		}
		if len(out.Elements) == 0 {
			return "", fmt.Errorf("no Page has the vanity name %q", vanity)
		}
		id = strconv.FormatInt(out.Elements[0].ID, 10)
		s.rememberOrg(id, out.Elements[0].Name)
	}
	if len(s.allow) > 0 && !s.allow[id] {
		return "", fmt.Errorf("the Page %s is not among this connector's allowed Pages (%s)", id, strings.Join(slices.Sorted(maps.Keys(s.allow)), ", "))
	}
	return id, nil
}

// actor resolves who acts: the member, or a Page within the allowed ones.
// org is the Page's id, "" for the member.
func (s *liSession) actor(ctx context.Context, as string) (urn, org string, err error) {
	as = strings.TrimSpace(as)
	if as == "" {
		as = s.cfg.str("defaultAuthor", "member")
	}
	m := s.memberURN()
	switch {
	case strings.EqualFold(as, "member"), strings.EqualFold(as, "me"), as == m && m != "":
		if m == "" {
			return "", "", errors.New("the member is unknown: the token cannot read the member's profile. Add the scopes openid and profile (" + liProductOIDC + ") or r_basicprofile (" + liProductCM + ") to the token to act as the member")
		}
		return m, "", nil
	case strings.HasPrefix(as, "urn:li:person:"):
		return "", "", errors.New("only the token's own member can act: give member or a Page")
	}
	id, err := s.pageID(ctx, as)
	if err != nil {
		return "", "", err
	}
	return "urn:li:organization:" + id, id, nil
}

// authorAllowed: with allowed Pages set, a post must be the member's or an
// allowed Page's.
func (s *liSession) authorAllowed(author string) error {
	if len(s.allow) == 0 || author == "" {
		return nil
	}
	if strings.HasPrefix(author, "urn:li:organization") {
		if id, ok := liOrgID(author); ok && s.allow[id] {
			return nil
		}
	} else if author == s.memberURN() {
		return nil
	}
	return fmt.Errorf("this post is by %s, outside this connector's allowed Pages", author)
}

// checkPost reads a post's author to hold it to the allowed Pages; without
// allowed Pages nothing is read.
func (s *liSession) checkPost(ctx context.Context, urn string) error {
	if len(s.allow) == 0 {
		return nil
	}
	if thread, _, ok := liCommentKey(urn); ok {
		urn = thread
	}
	if strings.HasPrefix(urn, "urn:li:activity:") {
		return errors.New("this connector is limited to some Pages: give the post's share or ugcPost URN (list_page_posts gives them) so that its author can be checked")
	}
	var p liPost
	if err := s.c.get(ctx, "/rest/posts/"+liEsc(urn), liNeedOrgRead, &p); err != nil {
		return err
	}
	return s.authorAllowed(p.Author)
}

// liCommentKey splits a comment URN, urn:li:comment:(thread,id).
func liCommentKey(urn string) (thread, id string, ok bool) {
	urn = strings.TrimSpace(urn)
	if !strings.HasPrefix(urn, "urn:li:comment:(") || !strings.HasSuffix(urn, ")") {
		return "", "", false
	}
	inner := urn[len("urn:li:comment:(") : len(urn)-1]
	i := strings.LastIndex(inner, ",")
	if i <= 0 {
		return "", "", false
	}
	return inner[:i], inner[i+1:], true
}

// liTarget reads a post or comment URN.
func liTarget(s string) (string, error) {
	s = strings.TrimSpace(s)
	if _, _, ok := liCommentKey(s); ok {
		return s, nil
	}
	return liPostURN(s)
}

func (s *liSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	var res *Result
	switch name {
	case "whoami":
		res, err = s.whoami(ctx)
	case "list_pages":
		res, err = s.listPagesTool(ctx)
	case "get_page":
		res, err = s.getPage(ctx, a)
	case "page_followers_count":
		res, err = s.followersCount(ctx, a)
	case "list_page_posts":
		res, err = s.listPagePosts(ctx, a)
	case "get_post":
		res, err = s.getPost(ctx, a)
	case "list_comments":
		res, err = s.listComments(ctx, a)
	case "list_reactions":
		res, err = s.listReactions(ctx, a)
	case "page_stats":
		res, err = s.pageStats(ctx, a)
	case "post_stats":
		res, err = s.postStats(ctx, a)
	case "member_post_stats":
		res, err = s.memberPostStats(ctx, a)
	case "profile_stats":
		res, err = s.profileStats(ctx, a)
	case "create_post":
		res, err = s.createPost(ctx, a)
	case "edit_post":
		res, err = s.editPost(ctx, a)
	case "delete_post":
		res, err = s.deletePost(ctx, a)
	case "comment":
		res, err = s.comment(ctx, a)
	case "edit_comment":
		res, err = s.editComment(ctx, a)
	case "delete_comment":
		res, err = s.deleteComment(ctx, a)
	case "react":
		res, err = s.react(ctx, a)
	case "unreact":
		res, err = s.unreact(ctx, a)
	case "set_comments":
		res, err = s.setComments(ctx, a)
	case "api_request":
		res, err = s.apiRequest(ctx, a)
	default:
		return nil, ErrUnknownTool
	}
	if err != nil {
		return errResult("%s", s.c.scrub(err.Error())), nil
	}
	return res, nil
}

func (s *liSession) whoami(ctx context.Context) (*Result, error) {
	if err := s.identify(ctx); err != nil {
		return nil, err
	}
	s.c.mu.Lock()
	inspected := s.c.inspected
	s.c.mu.Unlock()
	if !inspected {
		s.c.introspect(ctx)
	}
	pages, perr := s.listPages(ctx, false)
	f := s.Facts()
	var b strings.Builder
	if m, _ := f["member"].(string); m != "" {
		fmt.Fprintf(&b, "Member: %s (%s)\n", f["account"], m)
	} else {
		b.WriteString("Member: unknown (the token cannot read the profile)\n")
	}
	if sc, ok := f["scopes"].([]string); ok {
		b.WriteString("Scopes: " + strings.Join(sc, " ") + "\n")
	} else {
		b.WriteString("Scopes: unknown (add the app's client ID and secret to the credential to read them)\n")
	}
	if e, _ := f["tokenExpiresAt"].(string); e != "" {
		b.WriteString("Token expires: " + e + "\n")
	}
	if e, _ := f["refreshTokenExpiresAt"].(string); e != "" {
		b.WriteString("Refresh token expires: " + e + "\n")
	}
	switch {
	case perr != nil:
		b.WriteString("Pages: not readable (" + perr.Error() + ")\n")
	case len(pages) == 0:
		b.WriteString("Pages: none\n")
	default:
		b.WriteString("Pages:\n")
		for _, p := range pages {
			fmt.Fprintf(&b, "- %s (%s): %s\n", cmp.Or(p.Name, "?"), p.ID, strings.Join(p.Roles, ", "))
		}
	}
	if w, ok := f["warnings"].([]string); ok {
		for _, x := range w {
			b.WriteString("Note: " + x + "\n")
		}
	}
	return &Result{Text: strings.TrimSpace(b.String())}, nil
}

func (s *liSession) listPagesTool(ctx context.Context) (*Result, error) {
	pages, err := s.listPages(ctx, true)
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		if len(s.allow) > 0 {
			return &Result{Text: "The member has no approved role on the allowed Pages."}, nil
		}
		return &Result{Text: "The member has no approved role on a Page."}, nil
	}
	rows := make([][]any, 0, len(pages))
	for _, p := range pages {
		rows = append(rows, []any{p.ID, p.Name, p.Vanity, strings.Join(p.Roles, ", ")})
	}
	return &Result{Text: table([]string{"id", "name", "vanity", "roles"}, rows, false)}, nil
}

// liLocalized picks the text of a MultiLocaleString.
func liLocalized(v map[string]any) string {
	if v == nil {
		return ""
	}
	if loc, ok := v["localized"].(map[string]any); ok {
		keys := slices.Sorted(maps.Keys(loc))
		for _, k := range keys {
			if s, ok := loc[k].(string); ok && strings.HasPrefix(k, "en") {
				return s
			}
		}
		for _, k := range keys {
			if s, ok := loc[k].(string); ok {
				return s
			}
		}
	}
	return ""
}

func (s *liSession) getPage(ctx context.Context, a args) (*Result, error) {
	id, err := s.pageID(ctx, a.str("page"))
	if err != nil {
		return nil, err
	}
	var org struct {
		ID              int64          `json:"id"`
		Name            string         `json:"localizedName"`
		Vanity          string         `json:"vanityName"`
		Website         string         `json:"localizedWebsite"`
		Description     map[string]any `json:"description"`
		Specialties     []string       `json:"localizedSpecialties"`
		Industries      []string       `json:"industries"`
		StaffCountRange string         `json:"staffCountRange"`
		OrgType         string         `json:"organizationType"`
		PrimaryType     string         `json:"primaryOrganizationType"`
		FoundedOn       *struct {
			Year int `json:"year"`
		} `json:"foundedOn"`
		Locations []struct {
			Type    string `json:"locationType"`
			Address struct {
				City       string `json:"city"`
				Country    string `json:"country"`
				Line1      string `json:"line1"`
				PostalCode string `json:"postalCode"`
			} `json:"address"`
		} `json:"locations"`
	}
	if err := s.c.get(ctx, "/rest/organizations/"+id, liNeedOrgAdmin, &org); err != nil {
		return nil, err
	}
	s.rememberOrg(id, org.Name)
	var b strings.Builder
	line := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			b.WriteString(k + ": " + v + "\n")
		}
	}
	line("Page", fmt.Sprintf("%s (urn:li:organization:%s)", org.Name, id))
	if org.Vanity != "" {
		line("Address", "https://www.linkedin.com/company/"+org.Vanity+"/")
	}
	line("Website", org.Website)
	line("Type", strings.TrimSpace(org.OrgType+" "+org.PrimaryType))
	line("Industries", strings.Join(org.Industries, ", "))
	line("Size", org.StaffCountRange)
	if org.FoundedOn != nil && org.FoundedOn.Year > 0 {
		line("Founded", strconv.Itoa(org.FoundedOn.Year))
	}
	line("Specialties", strings.Join(org.Specialties, ", "))
	for _, l := range org.Locations {
		line("Location", strings.Trim(strings.Join([]string{l.Address.Line1, l.Address.PostalCode, l.Address.City, l.Address.Country}, ", "), ", ")+" ("+l.Type+")")
	}
	if d := liLocalized(org.Description); d != "" {
		b.WriteString("\n" + clipText(d))
	}
	return &Result{Text: clipOutput(strings.TrimSpace(b.String()))}, nil
}

func (s *liSession) followerCount(ctx context.Context, id string) (int64, error) {
	var out struct {
		Size int64 `json:"firstDegreeSize"`
	}
	err := s.c.get(ctx, "/rest/networkSizes/"+liEsc("urn:li:organization:"+id)+"?edgeType=COMPANY_FOLLOWED_BY_MEMBER", liNeedFollowers, &out)
	return out.Size, err
}

func (s *liSession) followersCount(ctx context.Context, a args) (*Result, error) {
	id, err := s.pageID(ctx, a.str("page"))
	if err != nil {
		return nil, err
	}
	n, err := s.followerCount(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("%s has %s.", s.who("urn:li:organization:"+id), plural(int(n), "follower", "followers"))}, nil
}

// liPost is a post as the Posts API returns it.
type liPost struct {
	ID             string `json:"id"`
	Author         string `json:"author"`
	Commentary     string `json:"commentary"`
	Visibility     string `json:"visibility"`
	LifecycleState string `json:"lifecycleState"`
	CreatedAt      int64  `json:"createdAt"`
	PublishedAt    int64  `json:"publishedAt"`
	LastModifiedAt int64  `json:"lastModifiedAt"`
	ReshareOff     bool   `json:"isReshareDisabledByAuthor"`
	LandingPage    string `json:"contentLandingPage"`
	CallToAction   string `json:"contentCallToActionLabel"`
	Distribution   struct {
		FeedDistribution string `json:"feedDistribution"`
	} `json:"distribution"`
	ReshareContext *struct {
		Parent string `json:"parent"`
	} `json:"reshareContext"`
	Content *struct {
		Media *struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			AltText string `json:"altText"`
		} `json:"media"`
		MultiImage *struct {
			Images []struct {
				ID string `json:"id"`
			} `json:"images"`
		} `json:"multiImage"`
		Article *struct {
			Source      string `json:"source"`
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"article"`
		Poll *struct {
			Question string `json:"question"`
			Options  []struct {
				Text      string `json:"text"`
				VoteCount *int   `json:"voteCount"`
			} `json:"options"`
			Settings struct {
				Duration string `json:"duration"`
			} `json:"settings"`
			Voters *int `json:"uniqueVotersCount"`
		} `json:"poll"`
		Reference *struct {
			ID string `json:"id"`
		} `json:"reference"`
	} `json:"content"`
}

// kind names what a post carries.
func (p *liPost) kind() string {
	switch {
	case p.ReshareContext != nil && p.ReshareContext.Parent != "":
		return "reshare"
	case p.Content == nil:
		return "text"
	case p.Content.MultiImage != nil:
		return fmt.Sprintf("%d images", len(p.Content.MultiImage.Images))
	case p.Content.Article != nil:
		return "link"
	case p.Content.Poll != nil:
		return "poll"
	case p.Content.Media != nil:
		switch m := p.Content.Media.ID; {
		case strings.HasPrefix(m, "urn:li:video:"):
			return "video"
		case strings.HasPrefix(m, "urn:li:document:"):
			return "document"
		}
		return "image"
	case p.Content.Reference != nil:
		return "reference"
	}
	return "text"
}

func liTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
}

func liPostLink(urn string) string { return "https://www.linkedin.com/feed/update/" + urn + "/" }

func (s *liSession) listPagePosts(ctx context.Context, a args) (*Result, error) {
	id, err := s.pageID(ctx, a.str("page"))
	if err != nil {
		return nil, err
	}
	if r := s.c.lacks(liNeedOrgRead); r != nil {
		return r, nil
	}
	count, start := a.integer("count", 10, 1, 100), a.integer("start", 0, 0, 100000)
	sortBy := strings.ToUpper(a.str("sortBy"))
	if sortBy != "CREATED" {
		sortBy = "LAST_MODIFIED"
	}
	q := liQuery("q", "author", "author", liEsc("urn:li:organization:"+id), "count", strconv.Itoa(count), "start", strconv.Itoa(start), "sortBy", sortBy)
	r, err := s.c.send(ctx, http.MethodGet, "/rest/posts"+q, nil, "FINDER")
	if err != nil {
		return nil, err
	}
	if r.status >= 300 {
		return nil, s.c.fail(r, liNeedOrgRead)
	}
	var out struct {
		Elements []liPost `json:"elements"`
		Paging   struct {
			Total int `json:"total"`
		} `json:"paging"`
	}
	if err := json.Unmarshal(r.data, &out); err != nil {
		return nil, errors.New("LinkedIn's answer could not be read")
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No posts."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, p := range out.Elements {
		rows = append(rows, []any{p.ID, liTime(cmp.Or(p.PublishedAt, p.CreatedAt)), p.kind(), strings.TrimSpace(p.LifecycleState + " " + p.Visibility), liSnippet(liPlain(p.Commentary), 200)})
	}
	text := table([]string{"post", "published", "kind", "state", "text"}, rows, false)
	text += fmt.Sprintf("\nNext page: start=%d", start+count)
	return &Result{Text: clipOutput(text)}, nil
}

// liSnippet is the start of a text on one line.
func liSnippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return cutBytes(s, n) + "…"
	}
	return s
}

func (s *liSession) getPost(ctx context.Context, a args) (*Result, error) {
	urn, err := liPostURN(a.str("post"))
	if err != nil {
		return nil, err
	}
	var p liPost
	if err := s.c.get(ctx, "/rest/posts/"+liEsc(urn), liNeedOrgRead, &p); err != nil {
		return nil, err
	}
	if err := s.authorAllowed(p.Author); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Post %s by %s\n", cmp.Or(p.ID, urn), s.who(p.Author))
	if t := liTime(cmp.Or(p.PublishedAt, p.CreatedAt)); t != "" {
		b.WriteString("Published: " + t)
		if p.LastModifiedAt > cmp.Or(p.PublishedAt, p.CreatedAt) {
			b.WriteString(" (modified " + liTime(p.LastModifiedAt) + ")")
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "State: %s, %s, feed %s\n", p.LifecycleState, p.Visibility, cmp.Or(p.Distribution.FeedDistribution, "?"))
	if p.ReshareContext != nil && p.ReshareContext.Parent != "" {
		b.WriteString("Reshare of: " + p.ReshareContext.Parent + "\n")
	}
	if c := p.Content; c != nil {
		switch {
		case c.Article != nil:
			fmt.Fprintf(&b, "Link: %s — %s\n", c.Article.Title, c.Article.Source)
		case c.MultiImage != nil:
			ids := make([]string, 0, len(c.MultiImage.Images))
			for _, im := range c.MultiImage.Images {
				ids = append(ids, im.ID)
			}
			b.WriteString("Images: " + strings.Join(ids, ", ") + "\n")
		case c.Poll != nil:
			fmt.Fprintf(&b, "Poll: %s (%s)\n", c.Poll.Question, c.Poll.Settings.Duration)
			for _, o := range c.Poll.Options {
				if o.VoteCount != nil {
					fmt.Fprintf(&b, "- %s: %d votes\n", o.Text, *o.VoteCount)
				} else {
					b.WriteString("- " + o.Text + "\n")
				}
			}
		case c.Media != nil:
			fmt.Fprintf(&b, "%s: %s %s\n", strings.ToUpper(p.kind()[:1])+p.kind()[1:], c.Media.ID, cmp.Or(c.Media.Title, c.Media.AltText))
		}
	}
	if p.LandingPage != "" {
		fmt.Fprintf(&b, "Call to action: %s → %s\n", p.CallToAction, p.LandingPage)
	}
	var meta struct {
		Reactions map[string]struct {
			Count int `json:"count"`
		} `json:"reactionSummaries"`
		CommentsState string `json:"commentsState"`
		Comments      struct {
			Count    int `json:"count"`
			TopLevel int `json:"topLevelCount"`
		} `json:"commentSummary"`
	}
	if s.c.get(ctx, "/rest/socialMetadata/"+liEsc(urn), liNeed{}, &meta) == nil {
		var rs []string
		for _, k := range slices.Sorted(maps.Keys(meta.Reactions)) {
			rs = append(rs, fmt.Sprintf("%s %d", k, meta.Reactions[k].Count))
		}
		if len(rs) == 0 {
			rs = []string{"none"}
		}
		fmt.Fprintf(&b, "Reactions: %s · comments %d (%d top-level), %s\n", strings.Join(rs, ", "), meta.Comments.Count, meta.Comments.TopLevel, strings.ToLower(cmp.Or(meta.CommentsState, "?")))
	}
	b.WriteString("Link: " + liPostLink(cmp.Or(p.ID, urn)) + "\n\n")
	b.WriteString(clipText(liPlain(p.Commentary)))
	return &Result{Text: clipOutput(strings.TrimSpace(b.String()))}, nil
}

func (s *liSession) listComments(ctx context.Context, a args) (*Result, error) {
	target, err := liTarget(a.str("post"))
	if err != nil {
		return nil, err
	}
	if r := s.c.lacks(liNeedFeedRead); r != nil {
		return r, nil
	}
	if err := s.checkPost(ctx, target); err != nil {
		return nil, err
	}
	count, start := a.integer("count", 10, 1, 100), a.integer("start", 0, 0, 100000)
	r, err := s.c.send(ctx, http.MethodGet, "/rest/socialActions/"+liEsc(target)+"/comments"+liQuery("start", strconv.Itoa(start), "count", strconv.Itoa(count)), nil, "")
	if err != nil {
		return nil, err
	}
	if r.status == http.StatusNotFound {
		return &Result{Text: "No comments."}, nil
	}
	if r.status >= 300 {
		return nil, s.c.fail(r, liNeedFeedRead)
	}
	var out struct {
		Elements []struct {
			URN     string `json:"commentUrn"`
			ID      string `json:"id"`
			Actor   string `json:"actor"`
			Created struct {
				Time int64 `json:"time"`
			} `json:"created"`
			Message struct {
				Text string `json:"text"`
			} `json:"message"`
			Parent string `json:"parentComment"`
		} `json:"elements"`
		Paging struct {
			Total int `json:"total"`
		} `json:"paging"`
	}
	if err := json.Unmarshal(r.data, &out); err != nil {
		return nil, errors.New("LinkedIn's answer could not be read")
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No comments."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, c := range out.Elements {
		rows = append(rows, []any{c.URN, s.who(c.Actor), liTime(c.Created.Time), c.Message.Text})
	}
	text := table([]string{"comment", "by", "at", "text"}, rows, false)
	if out.Paging.Total > start+len(out.Elements) {
		text += fmt.Sprintf("\n%d comments in all; next page: start=%d", out.Paging.Total, start+count)
	}
	return &Result{Text: clipOutput(text)}, nil
}

func (s *liSession) listReactions(ctx context.Context, a args) (*Result, error) {
	target, err := liTarget(a.str("target"))
	if err != nil {
		return nil, err
	}
	if r := s.c.lacks(liNeedFeedRead); r != nil {
		return r, nil
	}
	if err := s.checkPost(ctx, target); err != nil {
		return nil, err
	}
	count, start := a.integer("count", 10, 1, 100), a.integer("start", 0, 0, 100000)
	var out struct {
		Elements []struct {
			Actor   string `json:"actor"`
			Type    string `json:"reactionType"`
			Created struct {
				Time int64 `json:"time"`
			} `json:"created"`
		} `json:"elements"`
		Paging struct {
			Total int `json:"total"`
		} `json:"paging"`
	}
	path := "/rest/reactions/(entity:" + liEsc(target) + ")" + liQuery("q", "entity", "sort", "(value:REVERSE_CHRONOLOGICAL)", "start", strconv.Itoa(start), "count", strconv.Itoa(count))
	if err := s.c.get(ctx, path, liNeedFeedRead, &out); err != nil {
		if IsKind(err, ErrKindNotFound) {
			return &Result{Text: "No reactions."}, nil
		}
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No reactions."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, e := range out.Elements {
		rows = append(rows, []any{s.who(e.Actor), e.Type, liTime(e.Created.Time)})
	}
	text := table([]string{"by", "reaction", "at"}, rows, false)
	if out.Paging.Total > start+len(out.Elements) {
		text += fmt.Sprintf("\n%d reactions in all; next page: start=%d", out.Paging.Total, start+count)
	}
	return &Result{Text: clipOutput(text)}, nil
}

// liSpan reads from/to (YYYY-MM-DD, to inclusive and by default today) as
// epoch milliseconds, the end exclusive.
func liSpan(a args) (from, to time.Time, err error) {
	if from, err = liParseDay(a.str("from")); err != nil {
		return
	}
	to = time.Now().UTC().Truncate(24 * time.Hour)
	if v := strings.TrimSpace(a.str("to")); v != "" {
		if to, err = liParseDay(v); err != nil {
			return
		}
	}
	to = to.Add(24 * time.Hour)
	if !to.After(from) {
		err = errors.New("to must not be before from")
	}
	return
}

func liIntervals(from, to time.Time, granularity string) string {
	return fmt.Sprintf("(timeRange:(start:%d,end:%d),timeGranularityType:%s)", from.UnixMilli(), to.UnixMilli(), granularity)
}

// term names a function or seniority URN, from LinkedIn's standardized
// data read once per session; any other URN is returned as is.
func (s *liSession) term(ctx context.Context, urn string) string {
	if !strings.HasPrefix(urn, "urn:li:function:") && !strings.HasPrefix(urn, "urn:li:seniority:") {
		return urn
	}
	s.mu.Lock()
	terms := s.terms
	s.mu.Unlock()
	if terms == nil {
		terms = map[string]string{}
		for _, kind := range []string{"functions", "seniorities"} {
			var out struct {
				Elements []struct {
					URN  string         `json:"$URN"`
					Name map[string]any `json:"name"`
				} `json:"elements"`
			}
			if s.c.get(ctx, "/v2/"+kind+"?count=100", liNeed{}, &out) == nil {
				for _, e := range out.Elements {
					terms[e.URN] = liLocalized(e.Name)
				}
			}
		}
		s.mu.Lock()
		s.terms = terms
		s.mu.Unlock()
	}
	if n := terms[urn]; n != "" {
		return n
	}
	return urn
}

// facetTop renders the top entries of a statistics breakdown: a list of
// objects with one dimension (a URN or a value) and a count found by
// count.
func (s *liSession) facetTop(ctx context.Context, b *strings.Builder, title string, list []map[string]any, count func(map[string]any) float64) {
	if len(list) == 0 {
		return
	}
	sort.SliceStable(list, func(i, j int) bool { return count(list[i]) > count(list[j]) })
	var parts []string
	for i, e := range list {
		if i == 10 {
			break
		}
		dim := ""
		for _, k := range slices.Sorted(maps.Keys(e)) {
			if v, ok := e[k].(string); ok {
				dim = s.term(ctx, v)
				break
			}
		}
		parts = append(parts, fmt.Sprintf("%s %s", dim, thousands(int(count(e)))))
	}
	fmt.Fprintf(b, "%s: %s\n", title, strings.Join(parts, " · "))
}

// liNum reads a number at a path of nested objects.
func liNum(v any, path ...string) float64 {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return 0
		}
		v = m[p]
	}
	f, _ := v.(float64)
	return f
}

func liMaps(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func liFacetTitle(key, prefix string) string {
	t := strings.TrimPrefix(key, prefix)
	return "By " + strings.ToLower(t[:1]) + t[1:]
}

func (s *liSession) pageStats(ctx context.Context, a args) (*Result, error) {
	id, err := s.pageID(ctx, a.str("page"))
	if err != nil {
		return nil, err
	}
	if r := s.c.lacks(liNeedOrgStats); r != nil {
		return r, nil
	}
	org := liEsc("urn:li:organization:" + id)
	report := strings.ToLower(strings.TrimSpace(a.str("report")))
	granularity := strings.ToUpper(cmp.Or(strings.TrimSpace(a.str("granularity")), "DAY"))
	timed := strings.TrimSpace(a.str("from")) != ""
	var from, to time.Time
	if timed {
		if from, to, err = liSpan(a); err != nil {
			return nil, err
		}
		if granularity != "DAY" && granularity != "MONTH" && !(granularity == "WEEK" && report == "followers") {
			return nil, errors.New("granularity must be DAY or MONTH (WEEK for followers)")
		}
	}
	var path string
	switch report {
	case "followers":
		path = "/rest/organizationalEntityFollowerStatistics" + liQuery("q", "organizationalEntity", "organizationalEntity", org)
	case "visitors":
		path = "/rest/organizationPageStatistics" + liQuery("q", "organization", "organization", org)
	case "posts":
		path = "/rest/organizationalEntityShareStatistics" + liQuery("q", "organizationalEntity", "organizationalEntity", org)
	default:
		return nil, errors.New("report must be followers, visitors or posts")
	}
	if timed {
		path += "&timeIntervals=" + liIntervals(from, to, granularity)
	}
	var out struct {
		Elements []map[string]any `json:"elements"`
	}
	if err := s.c.get(ctx, path, liNeedOrgStats, &out); err != nil {
		return nil, err
	}
	name := s.who("urn:li:organization:" + id)
	var b strings.Builder
	if timed {
		fmt.Fprintf(&b, "%s — %s per %s, %s to %s\n\n", name, report, strings.ToLower(granularity), from.Format("2006-01-02"), to.Add(-24*time.Hour).Format("2006-01-02"))
		var cols []string
		var rows [][]any
		for _, e := range out.Elements {
			start := time.UnixMilli(int64(liNum(e, "timeRange", "start"))).UTC().Format("2006-01-02")
			switch report {
			case "followers":
				cols = []string{"period", "organic gained", "paid gained"}
				rows = append(rows, []any{start, int(liNum(e, "followerGains", "organicFollowerGain")), int(liNum(e, "followerGains", "paidFollowerGain"))})
			case "visitors":
				cols = []string{"period", "page views", "unique visitors"}
				rows = append(rows, []any{start, int(liNum(e, "totalPageStatistics", "views", "allPageViews", "pageViews")), int(liNum(e, "totalPageStatistics", "views", "allPageViews", "uniquePageViews"))})
			case "posts":
				cols = []string{"period", "impressions", "unique", "clicks", "reactions", "comments", "shares", "engagement"}
				st := e["totalShareStatistics"]
				rows = append(rows, []any{start, int(liNum(st, "impressionCount")), int(liNum(st, "uniqueImpressionsCount")), int(liNum(st, "clickCount")), int(liNum(st, "likeCount")), int(liNum(st, "commentCount")), int(liNum(st, "shareCount")), fmt.Sprintf("%.2f%%", 100*liNum(st, "engagement"))})
			}
		}
		if len(rows) == 0 {
			b.WriteString("No data for this period (LinkedIn keeps the last 12 months, up to 2 days ago).")
		} else {
			b.WriteString(table(cols, rows, false))
		}
		return &Result{Text: clipOutput(b.String())}, nil
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "LinkedIn has no " + report + " statistics for this Page."}, nil
	}
	e := out.Elements[0]
	fmt.Fprintf(&b, "%s — %s, lifetime\n", name, report)
	switch report {
	case "followers":
		if n, err := s.followerCount(ctx, id); err == nil {
			fmt.Fprintf(&b, "Followers: %s\n", thousands(int(n)))
		}
		count := func(m map[string]any) float64 {
			return liNum(m, "followerCounts", "organicFollowerCount") + liNum(m, "followerCounts", "paidFollowerCount")
		}
		for _, k := range slices.Sorted(maps.Keys(e)) {
			if strings.HasPrefix(k, "followerCountsBy") {
				s.facetTop(ctx, &b, liFacetTitle(k, "followerCountsBy"), liMaps(e[k]), count)
			}
		}
	case "visitors":
		if m, ok := e["totalPageStatistics"].(map[string]any); ok {
			if v, ok := m["views"].(map[string]any); ok {
				for _, k := range slices.Sorted(maps.Keys(v)) {
					if n := liNum(v[k], "pageViews"); n > 0 {
						fmt.Fprintf(&b, "%s: %s views", k, thousands(int(n)))
						if u := liNum(v[k], "uniquePageViews"); u > 0 {
							fmt.Fprintf(&b, ", %s unique", thousands(int(u)))
						}
						b.WriteByte('\n')
					}
				}
			}
		}
		count := func(m map[string]any) float64 {
			return liNum(m, "pageStatistics", "views", "allPageViews", "pageViews")
		}
		for _, k := range slices.Sorted(maps.Keys(e)) {
			if strings.HasPrefix(k, "pageStatisticsBy") {
				s.facetTop(ctx, &b, liFacetTitle(k, "pageStatisticsBy"), liMaps(e[k]), count)
			}
		}
	case "posts":
		st := e["totalShareStatistics"]
		fmt.Fprintf(&b, "Impressions %s (unique %s) · clicks %s · reactions %s · comments %s · shares %s · engagement %.2f%%\n",
			thousands(int(liNum(st, "impressionCount"))), thousands(int(liNum(st, "uniqueImpressionsCount"))), thousands(int(liNum(st, "clickCount"))),
			thousands(int(liNum(st, "likeCount"))), thousands(int(liNum(st, "commentCount"))), thousands(int(liNum(st, "shareCount"))), 100*liNum(st, "engagement"))
	}
	return &Result{Text: clipOutput(strings.TrimSpace(b.String()))}, nil
}

func (s *liSession) postStats(ctx context.Context, a args) (*Result, error) {
	id, err := s.pageID(ctx, a.str("page"))
	if err != nil {
		return nil, err
	}
	if r := s.c.lacks(liNeedOrgStats); r != nil {
		return r, nil
	}
	var shares, ugc, order []string
	for _, p := range a.strings("posts") {
		urn, err := liPostURN(p)
		if err != nil {
			return nil, err
		}
		switch {
		case strings.HasPrefix(urn, "urn:li:share:"):
			shares = append(shares, urn)
		case strings.HasPrefix(urn, "urn:li:ugcPost:"):
			ugc = append(ugc, urn)
		default:
			return nil, fmt.Errorf("%s: give the post's share or ugcPost URN", urn)
		}
		order = append(order, urn)
	}
	if len(order) == 0 || len(order) > 50 {
		return nil, errors.New("posts: give 1 to 50 post URNs of the Page")
	}
	path := "/rest/organizationalEntityShareStatistics" + liQuery("q", "organizationalEntity", "organizationalEntity", liEsc("urn:li:organization:"+id))
	if len(shares) > 0 {
		path += "&shares=" + liURNList(shares)
	}
	if len(ugc) > 0 {
		path += "&ugcPosts=" + liURNList(ugc)
	}
	var out struct {
		Elements []struct {
			Share   string         `json:"share"`
			UGCPost string         `json:"ugcPost"`
			Stats   map[string]any `json:"totalShareStatistics"`
		} `json:"elements"`
	}
	if err := s.c.get(ctx, path, liNeedOrgStats, &out); err != nil {
		return nil, err
	}
	stats := map[string]map[string]any{}
	for _, e := range out.Elements {
		stats[cmp.Or(e.Share, e.UGCPost)] = e.Stats
	}
	rows := make([][]any, 0, len(order))
	for _, urn := range order {
		st := stats[urn]
		rows = append(rows, []any{urn, int(liNum(st, "impressionCount")), int(liNum(st, "uniqueImpressionsCount")), int(liNum(st, "clickCount")), int(liNum(st, "likeCount")), int(liNum(st, "commentCount")), int(liNum(st, "shareCount")), fmt.Sprintf("%.2f%%", 100*liNum(st, "engagement"))})
	}
	text := table([]string{"post", "impressions", "unique", "clicks", "reactions", "comments", "shares", "engagement"}, rows, false)
	return &Result{Text: text + "\nOrganic only; a post with no activity in the last 12 months shows zeros."}, nil
}

// liVideoMetrics are served by memberCreatorVideoAnalytics.
var liVideoMetrics = map[string]bool{"VIDEO_PLAY": true, "VIDEO_VIEWER": true, "VIDEO_WATCH_TIME": true}

// liNoDaily are the post metrics LinkedIn only gives as a total.
var liNoDaily = map[string]bool{"MEMBERS_REACHED": true, "LINK_CLICKS": true, "FOLLOWER_GAINED_FROM_CONTENT": true, "PROFILE_VIEW_FROM_CONTENT": true}

func (s *liSession) memberPostStats(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedPostStats); r != nil {
		return r, nil
	}
	entity := ""
	if p := strings.TrimSpace(a.str("post")); p != "" {
		urn, err := liPostURN(p)
		if err != nil {
			return nil, err
		}
		switch {
		case strings.HasPrefix(urn, "urn:li:share:"):
			entity = "(share:" + liEsc(urn) + ")"
		case strings.HasPrefix(urn, "urn:li:ugcPost:"):
			entity = "(ugc:" + liEsc(urn) + ")"
		default:
			return nil, errors.New("post: give the share or ugcPost URN")
		}
	}
	metrics := a.strings("metrics")
	if len(metrics) == 0 {
		metrics = []string{"IMPRESSION", "MEMBERS_REACHED", "REACTION", "COMMENT", "RESHARE"}
	}
	if len(metrics) > 12 {
		return nil, errors.New("at most 12 metrics at once")
	}
	daily := a.boolean("daily")
	dateRange := ""
	if strings.TrimSpace(a.str("from")) != "" {
		from, to, err := liSpan(a)
		if err != nil {
			return nil, err
		}
		dateRange = "(start:" + liDate(from) + ",end:" + liDate(to) + ")"
	} else if daily {
		return nil, errors.New("daily figures need from (and to)")
	}
	var rows [][]any
	var notes []string
	for _, m := range metrics {
		m = strings.ToUpper(strings.TrimSpace(m))
		if !liUpperRe.MatchString(m) {
			return nil, fmt.Errorf("unknown metric %q", m)
		}
		agg := "TOTAL"
		if daily && !liNoDaily[m] && !liVideoMetrics[m] {
			agg = "DAILY"
		} else if daily {
			notes = append(notes, m+" is given as a total only")
		}
		var path string
		if liVideoMetrics[m] {
			if entity == "" {
				return nil, fmt.Errorf("%s needs a post (a video of the member)", m)
			}
			path = "/rest/memberCreatorVideoAnalytics" + liQuery("q", "entity", "entity", entity, "queryType", m)
		} else if entity != "" {
			path = "/rest/memberCreatorPostAnalytics" + liQuery("q", "entity", "entity", entity, "queryType", m, "aggregation", agg, "dateRange", dateRange)
		} else {
			path = "/rest/memberCreatorPostAnalytics" + liQuery("q", "me", "queryType", m, "aggregation", agg, "dateRange", dateRange)
		}
		var out struct {
			Elements []struct {
				Count     float64 `json:"count"`
				Value     float64 `json:"value"`
				DateRange *struct {
					Start struct{ Year, Month, Day int } `json:"start"`
				} `json:"dateRange"`
			} `json:"elements"`
		}
		if err := s.c.get(ctx, path, liNeedPostStats, &out); err != nil {
			return nil, fmt.Errorf("%s: %w", m, err)
		}
		if len(out.Elements) == 0 {
			rows = append(rows, []any{m, "total", 0})
		}
		for _, e := range out.Elements {
			period := "total"
			if agg == "DAILY" && e.DateRange != nil {
				period = fmt.Sprintf("%04d-%02d-%02d", e.DateRange.Start.Year, e.DateRange.Start.Month, e.DateRange.Start.Day)
			}
			rows = append(rows, []any{m, period, cmp.Or(e.Count, e.Value)})
		}
	}
	text := table([]string{"metric", "period", "value"}, rows, false)
	if len(notes) > 0 {
		text += "\n" + strings.Join(notes, "; ") + "."
	}
	return &Result{Text: clipOutput(text)}, nil
}

func (s *liSession) profileStats(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedProfStats); r != nil {
		return r, nil
	}
	var out struct {
		Elements []struct {
			Count     int `json:"memberFollowersCount"`
			DateRange *struct {
				Start struct{ Year, Month, Day int } `json:"start"`
			} `json:"dateRange"`
		} `json:"elements"`
	}
	if err := s.c.get(ctx, "/rest/memberFollowersCount?q=me", liNeedProfStats, &out); err != nil {
		return nil, err
	}
	total := 0
	if len(out.Elements) > 0 {
		total = out.Elements[0].Count
	}
	text := fmt.Sprintf("%s has %s.", cmp.Or(s.who(s.memberURN()), "The member"), plural(total, "follower", "followers"))
	if strings.TrimSpace(a.str("from")) == "" {
		return &Result{Text: text}, nil
	}
	from, to, err := liSpan(a)
	if err != nil {
		return nil, err
	}
	out.Elements = nil
	if err := s.c.get(ctx, "/rest/memberFollowersCount"+liQuery("q", "dateRange", "dateRange", "(start:"+liDate(from)+",end:"+liDate(to)+")"), liNeedProfStats, &out); err != nil {
		return nil, err
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, e := range out.Elements {
		day := ""
		if e.DateRange != nil {
			day = fmt.Sprintf("%04d-%02d-%02d", e.DateRange.Start.Year, e.DateRange.Start.Month, e.DateRange.Start.Day)
		}
		rows = append(rows, []any{day, e.Count})
	}
	return &Result{Text: clipOutput(text + "\n\nFollowers gained per day:\n" + table([]string{"day", "followers"}, rows, false))}, nil
}

func (s *liSession) createPost(ctx context.Context, a args) (*Result, error) {
	author, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	need := liNeedMemberPost
	if org != "" {
		need = liNeedOrgPost
	}
	if r := s.c.lacks(need); r != nil {
		return r, nil
	}
	text := a.str("text")
	vis := strings.ToUpper(strings.TrimSpace(a.str("visibility")))
	if vis == "" {
		vis = s.cfg.str("defaultVisibility", "PUBLIC")
	}
	if !slices.Contains([]string{"PUBLIC", "CONNECTIONS", "LOGGED_IN"}, vis) {
		return nil, errors.New("visibility must be PUBLIC, CONNECTIONS or LOGGED_IN")
	}
	has := func(k string) bool {
		v, ok := a[k]
		return ok && len(v) > 0 && string(v) != "null" && string(v) != `""` && string(v) != "[]"
	}
	var kinds []string
	for _, k := range []string{"link", "images", "video", "document", "poll", "reshareOf", "mediaUrn"} {
		if has(k) {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) > 1 {
		return nil, fmt.Errorf("one kind of content per post: got %s", strings.Join(kinds, " and "))
	}
	if strings.TrimSpace(text) == "" && !has("reshareOf") {
		return nil, errors.New("text is required")
	}
	body := map[string]any{
		"author": author, "commentary": liLittle(text), "visibility": vis,
		"distribution":   map[string]any{"feedDistribution": "MAIN_FEED", "targetEntities": []any{}, "thirdPartyDistributionChannels": []any{}},
		"lifecycleState": "PUBLISHED", "isReshareDisabledByAuthor": a.boolean("disableReshare"),
	}
	var notes []string
	content := map[string]any{}
	switch {
	case has("images"):
		var imgs []struct {
			URL     string `json:"url"`
			AltText string `json:"altText"`
		}
		if json.Unmarshal(a["images"], &imgs) != nil {
			// A list of plain URLs.
			imgs = nil
			for _, u := range a.strings("images") {
				imgs = append(imgs, struct {
					URL     string `json:"url"`
					AltText string `json:"altText"`
				}{URL: u})
			}
		}
		if len(imgs) == 0 || len(imgs) > 20 {
			return nil, errors.New("images: give 1 to 20 images")
		}
		list := make([]map[string]any, 0, len(imgs))
		for i, im := range imgs {
			urn, err := s.c.uploadFile(ctx, "images", author, im.URL, liMaxImage)
			if err != nil {
				return nil, fmt.Errorf("image %d: %w", i+1, err)
			}
			e := map[string]any{"id": urn}
			if im.AltText != "" {
				e["altText"] = cutBytes(im.AltText, 4000)
			}
			list = append(list, e)
		}
		if st := s.c.mediaStatus(ctx, list[len(list)-1]["id"].(string), liMediaWait/3); strings.HasPrefix(st, "PROCESSING_FAILED") {
			return nil, errors.New("LinkedIn could not process the image: " + st)
		}
		if len(list) == 1 {
			content["media"] = list[0]
		} else {
			content["multiImage"] = map[string]any{"images": list}
		}
	case has("video"), has("document"):
		key, kind := "video", "video"
		if has("document") {
			key, kind = "document", "document"
		}
		var m struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		if json.Unmarshal(a[key], &m) != nil || strings.TrimSpace(m.URL) == "" {
			return nil, fmt.Errorf("%s: give its url", key)
		}
		if kind == "document" && strings.TrimSpace(m.Title) == "" {
			return nil, errors.New("document: a title is required")
		}
		var urn string
		if kind == "video" {
			urn, err = s.c.uploadVideo(ctx, author, m.URL)
		} else {
			urn, err = s.c.uploadFile(ctx, "documents", author, m.URL, liMaxDocument)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", kind, err)
		}
		switch st := s.c.mediaStatus(ctx, urn, liMediaWait); {
		case strings.HasPrefix(st, "PROCESSING_FAILED"):
			return nil, fmt.Errorf("LinkedIn could not process the %s: %s", kind, st)
		case st == "PROCESSING" || st == "WAITING_UPLOAD":
			return &Result{Text: fmt.Sprintf("The %s is uploaded (%s) and LinkedIn is still processing it, so nothing was posted yet. In a minute, call create_post again with the same text and mediaUrn=%s instead of %s.", kind, urn, urn, key)}, nil
		}
		media := map[string]any{"id": urn}
		if m.Title != "" {
			media["title"] = m.Title
		}
		content["media"] = media
	case has("mediaUrn"):
		urn := strings.TrimSpace(a.str("mediaUrn"))
		media := map[string]any{"id": urn}
		switch {
		case strings.HasPrefix(urn, "urn:li:image:"):
			if t := a.str("mediaTitle"); t != "" {
				media["altText"] = t
			}
		case strings.HasPrefix(urn, "urn:li:video:"), strings.HasPrefix(urn, "urn:li:document:"):
			if t := a.str("mediaTitle"); t != "" {
				media["title"] = t
			} else if strings.HasPrefix(urn, "urn:li:document:") {
				return nil, errors.New("mediaTitle is required for a document")
			}
			if st := s.c.mediaStatus(ctx, urn, 0); st == "PROCESSING" {
				return &Result{Text: fmt.Sprintf("LinkedIn is still processing %s; nothing was posted. Try again in a minute.", urn)}, nil
			}
		default:
			return nil, errors.New("mediaUrn must be an urn:li:image, urn:li:video or urn:li:document")
		}
		content["media"] = media
	case has("link"):
		var l struct {
			URL          string `json:"url"`
			Title        string `json:"title"`
			Description  string `json:"description"`
			ThumbnailURL string `json:"thumbnailUrl"`
		}
		if json.Unmarshal(a["link"], &l) != nil {
			l.URL = a.str("link")
		}
		l.URL = strings.TrimSpace(l.URL)
		if !strings.HasPrefix(l.URL, "https://") && !strings.HasPrefix(l.URL, "http://") {
			return nil, errors.New("link: give the page's URL")
		}
		if l.Title == "" || l.ThumbnailURL == "" || l.Description == "" {
			t, d, img := s.c.preview(ctx, l.URL)
			l.Title, l.Description, l.ThumbnailURL = cmp.Or(l.Title, t), cmp.Or(l.Description, d), cmp.Or(l.ThumbnailURL, img)
		}
		if l.Title == "" {
			if u, err := url.Parse(l.URL); err == nil {
				l.Title = u.Host
			}
		}
		article := map[string]any{"source": l.URL, "title": cutBytes(l.Title, 390)}
		if l.Description != "" {
			article["description"] = cutBytes(l.Description, 4000)
		}
		if l.ThumbnailURL != "" {
			if urn, err := s.c.uploadFile(ctx, "images", author, l.ThumbnailURL, liMaxImage); err == nil {
				article["thumbnail"] = urn
			} else {
				notes = append(notes, "the link's image could not be used ("+err.Error()+"), so the card has none")
			}
		}
		content["article"] = article
	case has("poll"):
		var p struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
			Duration string   `json:"duration"`
		}
		if json.Unmarshal(a["poll"], &p) != nil {
			return nil, errors.New("poll: give question and options")
		}
		if q := strings.TrimSpace(p.Question); q == "" || utf8.RuneCountInString(q) > 140 {
			return nil, errors.New("poll: the question is required, up to 140 characters")
		}
		if len(p.Options) < 2 || len(p.Options) > 4 {
			return nil, errors.New("poll: give 2 to 4 options")
		}
		opts := make([]map[string]any, 0, len(p.Options))
		for _, o := range p.Options {
			if o = strings.TrimSpace(o); o == "" || utf8.RuneCountInString(o) > 30 {
				return nil, errors.New("poll: each option is 1 to 30 characters")
			}
			opts = append(opts, map[string]any{"text": o})
		}
		d := strings.ToUpper(cmp.Or(p.Duration, "THREE_DAYS"))
		if !slices.Contains([]string{"ONE_DAY", "THREE_DAYS", "SEVEN_DAYS", "FOURTEEN_DAYS"}, d) {
			return nil, errors.New("poll: duration is ONE_DAY, THREE_DAYS, SEVEN_DAYS or FOURTEEN_DAYS")
		}
		content["poll"] = map[string]any{"question": strings.TrimSpace(p.Question), "options": opts, "settings": map[string]any{"duration": d}}
	case has("reshareOf"):
		parent, err := liPostURN(a.str("reshareOf"))
		if err != nil {
			return nil, err
		}
		body["reshareContext"] = map[string]any{"parent": parent}
	}
	if len(content) > 0 {
		body["content"] = content
	}
	r, err := s.c.write(ctx, http.MethodPost, "/rest/posts", body, "", need)
	if err != nil {
		return nil, err
	}
	id := r.id()
	text = fmt.Sprintf("Posted as %s: %s", s.who(author), cmp.Or(id, "(LinkedIn gave no id)"))
	if id != "" {
		text += "\n" + liPostLink(id)
	}
	if len(notes) > 0 {
		text += "\nNote: " + strings.Join(notes, "; ")
	}
	return &Result{Text: text}, nil
}

func (s *liSession) editPost(ctx context.Context, a args) (*Result, error) {
	urn, err := liPostURN(a.str("post"))
	if err != nil {
		return nil, err
	}
	set := map[string]any{}
	if _, ok := a["text"]; ok {
		set["commentary"] = liLittle(a.str("text"))
	}
	if v := strings.ToUpper(strings.TrimSpace(a.str("callToAction"))); v != "" {
		set["contentCallToActionLabel"] = v
	}
	if v := strings.TrimSpace(a.str("landingPage")); v != "" {
		set["contentLandingPage"] = v
	}
	if len(set) == 0 {
		return nil, errors.New("nothing to change: give text, callToAction or landingPage")
	}
	if err := s.checkPost(ctx, urn); err != nil {
		return nil, err
	}
	if _, err := s.c.write(ctx, http.MethodPost, "/rest/posts/"+liEsc(urn), map[string]any{"patch": map[string]any{"$set": set}}, "PARTIAL_UPDATE", liNeedAnyPost); err != nil {
		return nil, err
	}
	return &Result{Text: "Post " + urn + " updated."}, nil
}

func (s *liSession) deletePost(ctx context.Context, a args) (*Result, error) {
	urn, err := liPostURN(a.str("post"))
	if err != nil {
		return nil, err
	}
	if err := s.checkPost(ctx, urn); err != nil {
		return nil, err
	}
	if _, err := s.c.write(ctx, http.MethodDelete, "/rest/posts/"+liEsc(urn), nil, "DELETE", liNeedAnyPost); err != nil {
		return nil, err
	}
	return &Result{Text: "Post " + urn + " deleted."}, nil
}

// feedNeed is what commenting or reacting as an actor needs.
func liFeedNeed(org string) liNeed {
	if org != "" {
		return liNeedOrgFeed
	}
	return liNeedMemberFeed
}

func (s *liSession) comment(ctx context.Context, a args) (*Result, error) {
	actor, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	need := liFeedNeed(org)
	if r := s.c.lacks(need); r != nil {
		return r, nil
	}
	text := strings.TrimSpace(a.str("text"))
	if text == "" {
		return nil, errors.New("text is required")
	}
	var object, target, parent string
	if p := strings.TrimSpace(a.str("post")); p != "" {
		if object, err = liPostURN(p); err != nil {
			return nil, err
		}
		target = object
	}
	if rt := strings.TrimSpace(a.str("replyTo")); rt != "" {
		thread, _, ok := liCommentKey(rt)
		if !ok {
			return nil, errors.New("replyTo must be a comment URN, urn:li:comment:(…)")
		}
		parent, target = rt, rt
		object = cmp.Or(object, thread)
	}
	if target == "" {
		return nil, errors.New("post is required (or replyTo, to answer a comment)")
	}
	body := map[string]any{"actor": actor, "object": object, "message": map[string]any{"text": text}}
	if parent != "" {
		body["parentComment"] = parent
	}
	r, err := s.c.write(ctx, http.MethodPost, "/rest/socialActions/"+liEsc(target)+"/comments", body, "", need)
	if err != nil {
		return nil, err
	}
	var out struct {
		URN string `json:"commentUrn"`
	}
	_ = json.Unmarshal(r.data, &out)
	what := "Commented"
	if parent != "" {
		what = "Replied"
	}
	return &Result{Text: fmt.Sprintf("%s as %s on %s: %s", what, s.who(actor), object, cmp.Or(out.URN, r.id()))}, nil
}

func (s *liSession) editComment(ctx context.Context, a args) (*Result, error) {
	thread, id, ok := liCommentKey(a.str("comment"))
	if !ok {
		return nil, errors.New("comment must be a comment URN, urn:li:comment:(…)")
	}
	actor, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(a.str("text"))
	if text == "" {
		return nil, errors.New("text is required")
	}
	path := "/rest/socialActions/" + liEsc(thread) + "/comments/" + liEsc(id) + liQuery("actor", liEsc(actor))
	if _, err := s.c.write(ctx, http.MethodPost, path, map[string]any{"patch": map[string]any{"message": map[string]any{"$set": map[string]any{"text": text}}}}, "PARTIAL_UPDATE", liFeedNeed(org)); err != nil {
		return nil, err
	}
	return &Result{Text: "Comment updated."}, nil
}

func (s *liSession) deleteComment(ctx context.Context, a args) (*Result, error) {
	thread, id, ok := liCommentKey(a.str("comment"))
	if !ok {
		return nil, errors.New("comment must be a comment URN, urn:li:comment:(…)")
	}
	actor, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	path := "/rest/socialActions/" + liEsc(thread) + "/comments/" + liEsc(id)
	if org != "" {
		path += liQuery("actor", liEsc(actor))
	}
	if _, err := s.c.write(ctx, http.MethodDelete, path, nil, "DELETE", liFeedNeed(org)); err != nil {
		return nil, err
	}
	return &Result{Text: "Comment deleted."}, nil
}

var liReactionTypes = []string{"LIKE", "PRAISE", "EMPATHY", "INTEREST", "APPRECIATION", "ENTERTAINMENT"}

func (s *liSession) react(ctx context.Context, a args) (*Result, error) {
	target, err := liTarget(a.str("target"))
	if err != nil {
		return nil, err
	}
	actor, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	need := liFeedNeed(org)
	if r := s.c.lacks(need); r != nil {
		return r, nil
	}
	typ := strings.ToUpper(cmp.Or(strings.TrimSpace(a.str("type")), "LIKE"))
	if !slices.Contains(liReactionTypes, typ) {
		return nil, errors.New("type must be one of " + strings.Join(liReactionTypes, ", "))
	}
	if _, err := s.c.write(ctx, http.MethodPost, "/rest/reactions"+liQuery("actor", liEsc(actor)), map[string]any{"root": target, "reactionType": typ}, "", need); err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Reacted %s to %s as %s.", typ, target, s.who(actor))}, nil
}

func (s *liSession) unreact(ctx context.Context, a args) (*Result, error) {
	target, err := liTarget(a.str("target"))
	if err != nil {
		return nil, err
	}
	actor, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	path := "/rest/reactions/(actor:" + liEsc(actor) + ",entity:" + liEsc(target) + ")"
	if _, err := s.c.write(ctx, http.MethodDelete, path, nil, "DELETE", liFeedNeed(org)); err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Reaction removed from %s.", target)}, nil
}

func (s *liSession) setComments(ctx context.Context, a args) (*Result, error) {
	urn, err := liPostURN(a.str("post"))
	if err != nil {
		return nil, err
	}
	if _, ok := a["open"]; !ok {
		return nil, errors.New("open is required: true to allow comments, false to disable them")
	}
	actor, org, err := s.actor(ctx, a.str("as"))
	if err != nil {
		return nil, err
	}
	if err := s.checkPost(ctx, urn); err != nil {
		return nil, err
	}
	state := "CLOSED"
	if a.boolean("open") {
		state = "OPEN"
	}
	if _, err := s.c.write(ctx, http.MethodPost, "/rest/socialMetadata/"+liEsc(urn)+liQuery("actor", liEsc(actor)), map[string]any{"patch": map[string]any{"$set": map[string]any{"commentsState": state}}}, "PARTIAL_UPDATE", liFeedNeed(org)); err != nil {
		return nil, err
	}
	if state == "OPEN" {
		return &Result{Text: "Comments are open on " + urn + "."}, nil
	}
	return &Result{Text: "Comments are disabled on " + urn + " (LinkedIn deletes the existing ones)."}, nil
}

func (s *liSession) apiRequest(ctx context.Context, a args) (*Result, error) {
	pr, err := liPrepare(a)
	if err != nil {
		return nil, err
	}
	if len(s.allow) > 0 {
		for _, id := range liMentioned("organization", pr.path, string(pr.body)) {
			if !s.allow[id] {
				return nil, fmt.Errorf("the Page %s is not among this connector's allowed Pages", id)
			}
		}
		for _, id := range liMentioned("organizationBrand", pr.path, string(pr.body)) {
			if !s.allow[id] {
				return nil, fmt.Errorf("the Page %s is not among this connector's allowed Pages", id)
			}
		}
		if m := liOrgPathRe.FindStringSubmatch(pr.path); m != nil && !s.allow[m[1]] {
			return nil, fmt.Errorf("the Page %s is not among this connector's allowed Pages", m[1])
		}
	}
	return s.c.do(ctx, pr, liNeed{}), nil
}
