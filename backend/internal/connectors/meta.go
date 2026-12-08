package connectors

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Meta: Facebook Pages, Instagram professional accounts and the Marketing
// API, on the Graph API with the customer's own token. Exorails has no Meta
// app here: the customer creates one in their own business portfolio and
// pastes a system user's token (it does not expire) and, optionally, the
// app secret, which signs every call with appsecret_proof. One token can
// serve the three connectors. What they share lives in this file: the
// client, the error mapping, the facts learnt at connection time and the
// generic api_request tool, with the guard that keeps an agent from making
// ads spend through it.

// metaGraphVersion is the Graph API version every Meta connector calls.
// Meta keeps a version for about two years: bump it here, once.
const metaGraphVersion = "v26.0"

// metaGraphAPI is the Graph API's root for that version.
const metaGraphAPI = "https://graph.facebook.com/" + metaGraphVersion

// metaMaxAnswer bounds one Graph answer read for decoding; what reaches
// the agent is bounded again by clipOutput.
const metaMaxAnswer = 4 << 20

// metaSecretParts is the credential of the three connectors: one shape, so
// one token can serve them all.
func metaSecretParts() []Field {
	return []Field{
		{Key: "accessToken", Label: "Access token", Type: "password", Placeholder: "EAA…", Required: true, Hint: "A system user token from your business portfolio (Business settings > Users > System users > Generate new token), generated on your own Meta app with the permissions ticked; it does not expire. A long-lived user token also works."},
		{Key: "appSecret", Label: "App secret", Type: "password", Hint: "Optional. Your Meta app's secret (App settings > Basic). With it, every call is signed (appsecret_proof) and the gateway reads the token's permissions and expiry."},
	}
}

type metaSecret struct {
	AccessToken string `json:"accessToken"`
	AppSecret   string `json:"appSecret"`
}

// parseMetaSecret reads the stored credential: the JSON object of the
// setup form, or a bare token.
func parseMetaSecret(secret []byte) metaSecret {
	raw := strings.TrimSpace(string(secret))
	var s metaSecret
	if strings.HasPrefix(raw, "{") && json.Unmarshal([]byte(raw), &s) == nil {
		s.AccessToken = strings.TrimSpace(s.AccessToken)
		s.AppSecret = strings.TrimSpace(s.AppSecret)
		return s
	}
	return metaSecret{AccessToken: raw}
}

// metaProof is the appsecret_proof of a token: HMAC-SHA256 of the token
// keyed with the app secret, in hex. A Page token gets its own proof.
func metaProof(token, appSecret string) string {
	m := hmac.New(sha256.New, []byte(appSecret))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

// ---- the Graph client ----

// metaGraph is a client on the Graph API with the customer's token. Page
// tokens it learns are kept here too, only to be stripped from every text
// that leaves the gateway.
type metaGraph struct {
	h         *httpBase
	token     string
	appSecret string

	mu      sync.Mutex
	secrets []string
}

func openMetaGraph(d Dialer, base string, secret []byte) (*metaGraph, error) {
	sec := parseMetaSecret(secret)
	if sec.AccessToken == "" {
		return nil, errors.New("authentication failed: no access token; paste your system user token")
	}
	if strings.ContainsAny(sec.AccessToken, " \t\r\n\"'{}") {
		return nil, errors.New("authentication failed: the access token must be the token alone, on one line")
	}
	if base == "" {
		base = metaGraphAPI
	}
	h, err := newHTTPBase(d, base, 90*time.Second)
	if err != nil {
		return nil, err
	}
	h.limit = metaMaxAnswer
	g := &metaGraph{h: h, token: sec.AccessToken, appSecret: sec.AppSecret}
	g.remember(sec.AccessToken, sec.AppSecret)
	return g, nil
}

// remember adds values to strip from every text.
func (g *metaGraph) remember(vals ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, v := range vals {
		if len(v) >= 8 {
			g.secrets = append(g.secrets, v)
		}
	}
}

// metaTokenLike is the shape of a Meta access token, stripped from any
// text even when this session never held it.
var metaTokenLike = regexp.MustCompile(`EAA[A-Za-z0-9]{20,}`)

// redact strips the tokens and the app secret from a text.
func (g *metaGraph) redact(s string) string {
	g.mu.Lock()
	secrets := append([]string(nil), g.secrets...)
	g.mu.Unlock()
	for _, v := range secrets {
		s = strings.ReplaceAll(s, v, "<token>")
	}
	return metaTokenLike.ReplaceAllString(s, "<token>")
}

// metaCall is one Graph request.
type metaCall struct {
	method string     // GET when empty
	path   string     // under the version root: /me/accounts
	query  url.Values // the query string
	form   url.Values // a POST's parameters, sent form-encoded
	body   []byte     // or a JSON body (api_request)
	token  string     // a Page token instead of the connector's
	app    bool       // token is an app token: no appsecret_proof
}

// do sends one request and returns the answer, or the classified error.
// Nothing is retried: a write that timed out may have happened, and a
// second post is worse than an error.
func (g *metaGraph) do(ctx context.Context, c metaCall) ([]byte, error) {
	tok := c.token
	if tok == "" {
		tok = g.token
	}
	// The token goes in the access_token parameter, the way every Graph
	// reference documents it. Transport errors never carry the URL.
	q := url.Values{}
	for k, v := range c.query {
		q[k] = v
	}
	q.Set("access_token", tok)
	if g.appSecret != "" && !c.app {
		q.Set("appsecret_proof", metaProof(tok, g.appSecret))
	}
	method := c.method
	if method == "" {
		method = http.MethodGet
	}
	var body []byte
	extra := map[string]string{}
	switch {
	case c.body != nil:
		body = c.body
	case c.form != nil:
		body = []byte(c.form.Encode())
		extra["Content-Type"] = "application/x-www-form-urlencoded"
	}
	st, data, hdr, truncated, err := g.h.fetchWith(ctx, method, c.path, q, body, metaMaxAnswer, extra, nil)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			msg := "Meta did not answer in time"
			if method != http.MethodGet {
				msg += ": the change may still have been made, check before trying again"
			}
			return nil, &ProviderError{Kind: ErrKindTransient, Msg: msg}
		}
		return nil, err
	}
	if st >= 300 || st < 200 {
		return nil, g.fail(st, data, hdr)
	}
	if truncated {
		return nil, &ProviderError{Status: st, Kind: ErrKindTooLarge, Msg: "Meta's answer is larger than 4 MB: ask for fewer fields or a smaller limit"}
	}
	return data, nil
}

// get decodes a GET into out.
func (g *metaGraph) get(ctx context.Context, path string, q url.Values, out any) error {
	data, err := g.do(ctx, metaCall{path: path, query: q})
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// metaAPIError is a Graph error, classified, with Meta's code kept for the
// tool that called (a missing permission is named with what the tool
// needs).
type metaAPIError struct {
	pe      *ProviderError
	code    int
	subcode int
	perm    bool
}

func (e *metaAPIError) Error() string { return e.pe.Error() }
func (e *metaAPIError) Unwrap() error { return e.pe }

// metaTokenReason says why Meta refused a token (code 190's subcodes).
func metaTokenReason(sub int) string {
	switch sub {
	case 463:
		return "it has expired"
	case 460:
		return "the password of the account that made it changed"
	case 458:
		return "the app was removed from the account"
	case 459, 464:
		return "the account must log in to Facebook to fix a checkpoint"
	case 467:
		return "it was invalidated"
	case 492:
		return "the account lost its role on the Page"
	}
	return "it was revoked or is invalid"
}

// metaRateLimited reports the codes of Meta's rate limits: app (4), user
// (17), Page (32), custom (613), application (341) and business use case
// (80000 to 80014).
func metaRateLimited(code int) bool {
	switch code {
	case 4, 17, 32, 341, 613:
		return true
	}
	return code >= 80000 && code <= 80014
}

// fail classifies a Graph error answer into an actionable error. Meta's
// own message is kept (it says which field is wrong), without URLs or
// tokens.
func (g *metaGraph) fail(status int, body []byte, hdr http.Header) error {
	var env struct {
		Error *struct {
			Message   string `json:"message"`
			Type      string `json:"type"`
			Code      int    `json:"code"`
			Subcode   int    `json:"error_subcode"`
			UserTitle string `json:"error_user_title"`
			UserMsg   string `json:"error_user_msg"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil || env.Error == nil {
		pe := classify(status, body, hdr)
		pe.Msg = g.redact(pe.Msg)
		return pe
	}
	e := env.Error
	msg := strings.TrimSpace(e.Message)
	if e.UserMsg != "" && !strings.Contains(msg, e.UserMsg) {
		user := e.UserMsg
		if e.UserTitle != "" {
			user = e.UserTitle + ": " + user
		}
		msg = strings.TrimSuffix(msg, ".") + ". " + user
	}
	msg = cutBytes(g.redact(urlInText.ReplaceAllString(msg, "<url>")), maxErrorMessage)
	code := strconv.Itoa(e.Code)
	if e.Subcode != 0 {
		code += "/" + strconv.Itoa(e.Subcode)
	}
	pe := &ProviderError{Status: status, Reason: "meta_" + strings.ReplaceAll(code, "/", "_")}
	ae := &metaAPIError{pe: pe, code: e.Code, subcode: e.Subcode}
	switch {
	case e.Code == 190 || e.Code == 102:
		pe.Kind = ErrKindAuth
		pe.Msg = fmt.Sprintf("Meta no longer accepts this access token: %s (code %s). Generate a new token (a system user token does not expire) and update the connector's secret. Meta says: %s", metaTokenReason(e.Subcode), code, msg)
	case strings.Contains(strings.ToLower(e.Message), "appsecret_proof"):
		// A wrong app secret fails every call: the credential is at fault.
		pe.Kind = ErrKindAuth
		pe.Msg = fmt.Sprintf("Meta refused the call's signature (code %s): the app secret is not the secret of the app the token was generated on. Copy it again from App settings → Basic, or leave it empty. Meta says: %s", code, msg)
	case metaRateLimited(e.Code):
		pe.Kind = ErrKindThrottle
		pe.RetryAfter = metaRegain(hdr)
		wait := "; Meta gives no time to wait, try again in a few minutes"
		if pe.RetryAfter > 0 {
			wait = "; try again in about " + metaDuration(pe.RetryAfter)
		}
		pe.Msg = fmt.Sprintf("Meta's rate limit is reached (code %s)%s. Meta says: %s", code, wait, msg)
		if use := metaAppUsage(hdr); use != "" {
			pe.Msg += " (" + use + ")"
		}
	case e.Code == 3 || e.Code == 10 || (e.Code >= 200 && e.Code <= 299):
		pe.Kind = ErrKindDenied
		ae.perm = true
		pe.Msg = fmt.Sprintf("Meta refused for lack of a permission (code %s): %s", code, msg)
	case e.Code == 100 && e.Subcode == 33:
		pe.Kind = ErrKindNotFound
		pe.Msg = "this object does not exist, or the token may not see it: check the id, and that the system user is assigned the asset (code 100/33). Meta says: " + msg
	case e.Code == 803:
		pe.Kind = ErrKindNotFound
		pe.Msg = "Meta knows no object by that id or name (code 803): " + msg
	case e.Code == 1 || e.Code == 2 || status >= 500:
		pe.Kind = ErrKindTransient
		pe.Msg = fmt.Sprintf("Meta could not answer right now (code %s); try again in a moment. Meta says: %s", code, msg)
	case e.Code == 368:
		pe.Kind = ErrKindDenied
		pe.Msg = "Meta has blocked this action for now, for a policy reason (code 368): " + msg
	default:
		pe.Kind = ErrKindInvalid
		pe.Msg = fmt.Sprintf("Meta refused the request (code %s): %s", code, msg)
	}
	return ae
}

// metaRegain reads how long Meta asks to wait: the business use case
// header gives minutes per business, the ad account header seconds.
func metaRegain(hdr http.Header) time.Duration {
	if hdr == nil {
		return 0
	}
	var wait time.Duration
	if v := hdr.Get("X-Business-Use-Case-Usage"); v != "" {
		var buc map[string][]struct {
			Minutes json.Number `json:"estimated_time_to_regain_access"`
		}
		if json.Unmarshal([]byte(v), &buc) == nil {
			for _, list := range buc {
				for _, u := range list {
					if m, err := u.Minutes.Float64(); err == nil && time.Duration(m*float64(time.Minute)) > wait {
						wait = time.Duration(m * float64(time.Minute))
					}
				}
			}
		}
	}
	if v := hdr.Get("X-Ad-Account-Usage"); v != "" {
		var acc struct {
			Reset json.Number `json:"reset_time_duration"`
		}
		if json.Unmarshal([]byte(v), &acc) == nil {
			if s, err := acc.Reset.Float64(); err == nil && time.Duration(s*float64(time.Second)) > wait {
				wait = time.Duration(s * float64(time.Second))
			}
		}
	}
	if wait == 0 {
		wait = parseRetryAfter(hdr.Get("Retry-After"), time.Now())
	}
	return wait
}

// metaAppUsage summarizes X-App-Usage (percentages of the app's budget).
func metaAppUsage(hdr http.Header) string {
	if hdr == nil {
		return ""
	}
	var u struct {
		Calls json.Number `json:"call_count"`
		CPU   json.Number `json:"total_cputime"`
		Time  json.Number `json:"total_time"`
	}
	v := hdr.Get("X-App-Usage")
	if v == "" || json.Unmarshal([]byte(v), &u) != nil {
		return ""
	}
	return fmt.Sprintf("app usage: calls %s%%, CPU %s%%, time %s%%", metaNum(u.Calls), metaNum(u.CPU), metaNum(u.Time))
}

func metaNum(n json.Number) string {
	if n == "" {
		return "0"
	}
	return n.String()
}

// metaDuration writes a wait for a person: "40 seconds", "15 minutes".
func metaDuration(d time.Duration) string {
	if d < time.Minute {
		return plural(int(d.Seconds()+0.5), "second", "seconds")
	}
	return plural(int(d.Minutes()+0.5), "minute", "minutes")
}

// metaPermission finds the permission Meta names in a refusal.
var metaPermission = regexp.MustCompile(`\b(pages_[a-z_]+|instagram_[a-z_]+|ads_(?:read|management)|business_management|read_insights|leads_retrieval|catalog_management|publish_video|page_events)\b`)

// metaFailure turns a failed call into the tool's error result. A missing
// permission is named (Meta's, else the tool's) with what to do about it.
func (g *metaGraph) metaFailure(err error, need string) *Result {
	text := g.redact(err.Error())
	var ae *metaAPIError
	if errors.As(err, &ae) && ae.perm {
		perm := metaPermission.FindString(ae.pe.Msg)
		if perm == "" {
			perm = need
		}
		if perm != "" {
			text += " This needs the permission " + perm + ": generate the system user's token again with it ticked (Business settings > Users > System users > Generate new token), check the system user is assigned this asset, then update the connector's secret."
		} else {
			text += " Check the token's permissions and that the system user is assigned this asset."
		}
	}
	return &Result{Text: text, IsError: true}
}

// ---- rendering ----

// metaDecode reads JSON keeping numbers as written (ids, amounts).
func metaDecode(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// scrub removes every access token from an answer: the access_token
// fields (Page tokens) and any value shaped like a token.
func (g *metaGraph) scrub(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if k == "access_token" || k == "page_access_token" {
				delete(x, k)
				continue
			}
			x[k] = g.scrub(val)
		}
		return x
	case []any:
		for i := range x {
			x[i] = g.scrub(x[i])
		}
		return x
	case string:
		return g.redact(x)
	}
	return v
}

// object renders an answer as indented JSON, without tokens.
func (g *metaGraph) object(data []byte) string {
	v, err := metaDecode(data)
	if err != nil {
		return clipOutput(g.redact(string(data)))
	}
	b, err := json.MarshalIndent(g.scrub(v), "", "  ")
	if err != nil {
		return clipOutput(g.redact(string(data)))
	}
	return clipOutput(string(b))
}

// metaCol is one column of a listing: a label and a dotted path in the
// item ("reactions.summary.total_count").
type metaCol struct{ label, path string }

// metaCols builds columns from "label=path" or "path".
func metaCols(spec ...string) []metaCol {
	out := make([]metaCol, 0, len(spec))
	for _, s := range spec {
		if l, p, ok := strings.Cut(s, "="); ok {
			out = append(out, metaCol{l, p})
		} else {
			out = append(out, metaCol{s, s})
		}
	}
	return out
}

func metaPick(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// metaPage is a Graph listing: data, paging and an optional summary.
type metaListing struct {
	Data   []any `json:"data"`
	Paging *struct {
		Cursors struct {
			After string `json:"after"`
		} `json:"cursors"`
		Next string `json:"next"`
	} `json:"paging"`
	Summary map[string]any `json:"summary"`
}

// table renders a listing as a markdown table with the columns asked,
// then the summary and how to get the next page.
func (g *metaGraph) table(data []byte, cols []metaCol, empty string) string {
	var l metaListing
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&l); err != nil {
		return g.object(data)
	}
	var b strings.Builder
	if len(l.Data) == 0 {
		b.WriteString(empty)
	} else {
		labels := make([]string, len(cols))
		for i, c := range cols {
			labels[i] = c.label
		}
		rows := make([][]any, 0, len(l.Data))
		for _, item := range l.Data {
			item = g.scrub(item)
			row := make([]any, len(cols))
			for i, c := range cols {
				v := metaPick(item, c.path)
				if v == nil {
					v = ""
				}
				row[i] = v
			}
			rows = append(rows, row)
		}
		b.WriteString(table(labels, rows, false))
	}
	if len(l.Summary) > 0 {
		s, _ := json.Marshal(g.scrub(map[string]any(l.Summary)))
		b.WriteString("\nSummary: " + string(s))
	}
	b.WriteString(metaMore(l.Paging))
	return clipOutput(b.String())
}

// metaMore says how to get the next page of a listing.
func metaMore(p *struct {
	Cursors struct {
		After string `json:"after"`
	} `json:"cursors"`
	Next string `json:"next"`
}) string {
	if p == nil || p.Next == "" {
		return ""
	}
	if p.Cursors.After != "" {
		return "\nMore results: call again with after=" + strconv.Quote(p.Cursors.After) + "."
	}
	if u, err := url.Parse(p.Next); err == nil {
		for _, k := range []string{"after", "until", "offset"} {
			if v := u.Query().Get(k); v != "" {
				return "\nMore results: call again with " + k + "=" + strconv.Quote(v) + "."
			}
		}
	}
	return "\nMore results exist: narrow the request."
}

// ---- arguments ----

// metaIDPattern is what a Graph id looks like: digits, act_ ids, post ids
// (page_post), conversation and message ids (t_…, m_…).
var metaIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:=\-]{0,199}$`)

// metaID checks an id given by the agent before it goes in a path.
func metaID(name, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	if !metaIDPattern.MatchString(id) || strings.Contains(id, "..") {
		return "", fmt.Errorf("%s %q is not a Meta id", name, id)
	}
	return id, nil
}

// metaLimit reads the page size of a listing.
func metaLimit(a args, def int) string {
	return strconv.Itoa(a.integer("limit", def, 1, 100))
}

// metaPaging adds limit and the cursor of a listing.
func metaPaging(q url.Values, a args, def int) url.Values {
	q.Set("limit", metaLimit(a, def))
	if v := strings.TrimSpace(a.str("after")); v != "" {
		q.Set("after", v)
	}
	if v := strings.TrimSpace(a.str("before")); v != "" {
		q.Set("before", v)
	}
	return q
}

// metaUnix reads a moment as Unix seconds: RFC 3339, a date, or seconds.
func metaUnix(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1e9 {
		return n, nil
	}
	t, _, err := when(s)
	if err != nil {
		return 0, err
	}
	return t.Unix(), nil
}

// metaObj reads an object argument (a JSON object, or a string holding
// one).
func metaObj(a args, key string) (map[string]any, error) {
	raw, ok := a[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		raw = json.RawMessage(s)
	}
	v, err := metaDecode(raw)
	if err != nil {
		return nil, fmt.Errorf("%s must be a JSON object", key)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be a JSON object", key)
	}
	return m, nil
}

// metaValue writes a parameter as Graph expects it in a query or a form:
// text as is, objects and arrays as JSON.
func metaValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// metaJSON writes a value as JSON for a form parameter.
func metaJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// metaAllowSet is an allow-list of ids; nil allows everything.
func metaAllowSet(ids []string) map[string]bool {
	if len(ids) == 0 {
		return nil
	}
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// ---- the session the three connectors share ----

// metaSession holds the Graph client, what Ping learnt and the Pages the
// token reaches, with their Page tokens: those are fetched here, used for
// the Pages' own calls and never returned to the agent.
type metaSession struct {
	g    *metaGraph
	cfg  Config
	kind string   // facebook | instagram | meta_ads
	need []string // the permissions the connector's tools use

	mu        sync.Mutex
	facts     map[string]any
	pages     map[string]*metaPage
	pageOrder []string
}

type metaPage struct {
	ID       string
	Name     string
	Category string
	Tasks    []string
	IGID     string
	IGName   string
	token    string
}

func openMetaSession(ctx context.Context, d Dialer, base string, cfg Config, secret []byte, kind string, need []string) (*metaSession, error) {
	g, err := openMetaGraph(d, base, secret)
	if err != nil {
		return nil, err
	}
	s := &metaSession{g: g, cfg: cfg, kind: kind, need: need}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var me struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := g.get(pctx, "/me", url.Values{"fields": {"id,name"}}, &me); err != nil {
		return nil, err
	}
	s.facts = map[string]any{"account": me.Name, "accountId": me.ID}
	return s, nil
}

func (s *metaSession) Close() error { return nil }

func (s *metaSession) Facts() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.facts) == 0 {
		return nil
	}
	out := make(map[string]any, len(s.facts))
	for k, v := range s.facts {
		out[k] = v
	}
	return out
}

// Ping checks the token and learns what it reaches: the account, its
// permissions and expiry, and the Pages, Instagram accounts or ad accounts
// of this connector. Only reaching /me is required; the rest is told.
func (s *metaSession) Ping(ctx context.Context) error {
	facts, err := s.learn(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.facts = facts
	s.mu.Unlock()
	return nil
}

// metaTokenInfo is what Meta says about the token.
type metaTokenInfo struct {
	Type        string
	App         string
	Expires     int64
	DataExpires int64
	Scopes      []string
}

// tokenInfo asks debug_token: with the app's own token (app id|app secret)
// when the app secret is known, else with the token itself, which Meta
// accepts from the app's developers. When neither answers, the token's
// granted permissions are what is known.
func (g *metaGraph) tokenInfo(ctx context.Context) (*metaTokenInfo, error) {
	debug := func(c metaCall) *metaTokenInfo {
		var dbg struct {
			Data struct {
				Type        string   `json:"type"`
				Application string   `json:"application"`
				ExpiresAt   int64    `json:"expires_at"`
				DataExpires int64    `json:"data_access_expires_at"`
				Scopes      []string `json:"scopes"`
			} `json:"data"`
		}
		c.path, c.query = "/debug_token", url.Values{"input_token": {g.token}}
		data, err := g.do(ctx, c)
		if err != nil || json.Unmarshal(data, &dbg) != nil || len(dbg.Data.Scopes) == 0 {
			return nil
		}
		return &metaTokenInfo{Type: dbg.Data.Type, App: dbg.Data.Application, Expires: dbg.Data.ExpiresAt, DataExpires: dbg.Data.DataExpires, Scopes: dbg.Data.Scopes}
	}
	if g.appSecret != "" {
		// The app behind the token: /app answers with the token's own app.
		var app struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := g.get(ctx, "/app", url.Values{"fields": {"id,name"}}, &app); err == nil && metaIDPattern.MatchString(app.ID) {
			if info := debug(metaCall{token: app.ID + "|" + g.appSecret, app: true}); info != nil {
				if info.App == "" {
					info.App = app.Name
				}
				return info, nil
			}
		}
	}
	if info := debug(metaCall{}); info != nil {
		return info, nil
	}
	var perms struct {
		Data []struct {
			Permission string `json:"permission"`
			Status     string `json:"status"`
		} `json:"data"`
	}
	if err := g.get(ctx, "/me/permissions", url.Values{"limit": {"200"}}, &perms); err != nil {
		return nil, err
	}
	info := &metaTokenInfo{Expires: -1}
	for _, p := range perms.Data {
		if p.Status == "granted" {
			info.Scopes = append(info.Scopes, p.Permission)
		}
	}
	return info, nil
}

// learn gathers the facts of the token for this connector.
func (s *metaSession) learn(ctx context.Context) (map[string]any, error) {
	var me struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := s.g.get(ctx, "/me", url.Values{"fields": {"id,name"}}, &me); err != nil {
		return nil, err
	}
	facts := map[string]any{"account": me.Name, "accountId": me.ID}
	if info, err := s.g.tokenInfo(ctx); err == nil {
		if info.Type != "" {
			facts["tokenType"] = info.Type
		}
		if info.App != "" {
			facts["app"] = info.App
		}
		switch {
		case info.Expires == 0:
			facts["tokenExpires"] = "never"
		case info.Expires > 0:
			facts["tokenExpires"] = time.Unix(info.Expires, 0).UTC().Format("2006-01-02")
		}
		if info.DataExpires > 0 {
			facts["dataAccessExpires"] = time.Unix(info.DataExpires, 0).UTC().Format("2006-01-02")
		}
		if len(info.Scopes) > 0 {
			sort.Strings(info.Scopes)
			facts["permissions"] = info.Scopes
			have := map[string]bool{}
			for _, p := range info.Scopes {
				have[p] = true
			}
			missing := []string{}
			for _, p := range s.need {
				if !have[p] {
					missing = append(missing, p)
				}
			}
			facts["missingPermissions"] = missing
		}
	}
	type asset struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	switch s.kind {
	case "facebook", "instagram":
		pages, err := s.loadPages(ctx, true)
		if err != nil {
			facts["note"] = "the Pages could not be listed: " + s.g.redact(err.Error())
			break
		}
		var list []asset
		for _, p := range pages {
			if s.kind == "facebook" {
				list = append(list, asset{p.ID, p.Name})
			} else if p.IGID != "" {
				list = append(list, asset{p.IGID, "@" + p.IGName + " (Page " + p.Name + ")"})
			}
		}
		if len(list) > 50 {
			list = list[:50]
		}
		key := "pages"
		if s.kind == "instagram" {
			key = "instagramAccounts"
		}
		facts[key] = list
		if len(list) == 0 {
			if s.kind == "facebook" {
				facts["note"] = "the token reaches no Page: assign the Pages to the system user (Business settings > System users > Assign assets)"
			} else {
				facts["note"] = "the token reaches no Instagram account: link the account to a Facebook Page and assign that Page and the account to the system user"
			}
		}
	case "meta_ads":
		var out struct {
			Data []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Currency string `json:"currency"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/me/adaccounts", url.Values{"fields": {"id,name,currency"}, "limit": {"100"}}, &out); err != nil {
			facts["note"] = "the ad accounts could not be listed: " + s.g.redact(err.Error())
			break
		}
		list := []asset{}
		for _, a := range out.Data {
			list = append(list, asset{a.ID, a.Name + " (" + a.Currency + ")"})
		}
		if len(list) > 50 {
			list = list[:50]
		}
		facts["adAccounts"] = list
		if len(list) == 0 {
			facts["note"] = "the token reaches no ad account: assign the ad accounts to the system user (Business settings > System users > Assign assets)"
		}
	}
	return facts, nil
}

// loadPages lists the Pages the token reaches, with their Page tokens.
// The list is kept for the session; force reads it again.
func (s *metaSession) loadPages(ctx context.Context, force bool) ([]*metaPage, error) {
	s.mu.Lock()
	if s.pages != nil && !force {
		out := s.orderedPages()
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()
	pages := map[string]*metaPage{}
	var order []string
	q := url.Values{"fields": {"id,name,category,tasks,access_token,instagram_business_account{id,username}"}, "limit": {"100"}}
	for i := 0; i < 10; i++ {
		var out struct {
			Data []struct {
				ID       string   `json:"id"`
				Name     string   `json:"name"`
				Category string   `json:"category"`
				Tasks    []string `json:"tasks"`
				Token    string   `json:"access_token"`
				IG       *struct {
					ID       string `json:"id"`
					Username string `json:"username"`
				} `json:"instagram_business_account"`
			} `json:"data"`
			Paging struct {
				Cursors struct {
					After string `json:"after"`
				} `json:"cursors"`
				Next string `json:"next"`
			} `json:"paging"`
		}
		if err := s.g.get(ctx, "/me/accounts", q, &out); err != nil {
			return nil, err
		}
		for _, d := range out.Data {
			p := &metaPage{ID: d.ID, Name: d.Name, Category: d.Category, Tasks: d.Tasks, token: d.Token}
			if d.IG != nil {
				p.IGID, p.IGName = d.IG.ID, d.IG.Username
			}
			s.g.remember(d.Token)
			if _, dup := pages[d.ID]; !dup {
				order = append(order, d.ID)
			}
			pages[d.ID] = p
		}
		if out.Paging.Next == "" || out.Paging.Cursors.After == "" {
			break
		}
		q.Set("after", out.Paging.Cursors.After)
	}
	s.mu.Lock()
	s.pages, s.pageOrder = pages, order
	out := s.orderedPages()
	s.mu.Unlock()
	return out, nil
}

// orderedPages lists the cached Pages; s.mu is held.
func (s *metaSession) orderedPages() []*metaPage {
	out := make([]*metaPage, 0, len(s.pageOrder))
	for _, id := range s.pageOrder {
		out = append(out, s.pages[id])
	}
	return out
}

// pageToken is the Page token of a Page the token manages, fetched once.
func (s *metaSession) pageToken(ctx context.Context, pageID string) (string, error) {
	if _, err := s.loadPages(ctx, false); err != nil {
		return "", err
	}
	s.mu.Lock()
	p := s.pages[pageID]
	s.mu.Unlock()
	if p != nil && p.token != "" {
		return p.token, nil
	}
	var out struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"access_token"`
	}
	if err := s.g.get(ctx, "/"+pageID, url.Values{"fields": {"id,name,access_token"}}, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", fmt.Errorf("the token cannot act as the Page %s: assign the Page to the system user (Business settings > System users > Assign assets) with the tasks the tool needs", pageID)
	}
	s.g.remember(out.Token)
	s.mu.Lock()
	if s.pages == nil {
		s.pages = map[string]*metaPage{}
	}
	if s.pages[pageID] == nil {
		s.pageOrder = append(s.pageOrder, pageID)
		s.pages[pageID] = &metaPage{ID: pageID, Name: out.Name}
	}
	s.pages[pageID].token = out.Token
	s.mu.Unlock()
	return out.Token, nil
}

// asPage sends a call with a Page's token. A refused Page token is
// forgotten, so that the next call fetches it again.
func (s *metaSession) asPage(ctx context.Context, pageID string, c metaCall) ([]byte, error) {
	tok, err := s.pageToken(ctx, pageID)
	if err != nil {
		return nil, err
	}
	c.token = tok
	data, err := s.g.do(ctx, c)
	if IsKind(err, ErrKindAuth) {
		s.mu.Lock()
		s.pages = nil
		s.mu.Unlock()
	}
	return data, err
}

// whoami renders what the token is and reaches.
func (s *metaSession) whoami(ctx context.Context) (*Result, error) {
	facts, err := s.learn(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.facts = facts
	s.mu.Unlock()
	b, _ := json.MarshalIndent(facts, "", "  ")
	return &Result{Text: clipOutput(s.g.redact(string(b)))}, nil
}

// ---- api_request ----

// metaRequestTool is the generic Graph call of a connector.
func metaRequestTool(examples string) model.ToolSnapshot {
	return tool("api_request", "Call the Graph API",
		"Any Graph API "+metaGraphVersion+" call the other tools do not cover, authenticated with the connector's token. `path` is relative to the Graph API root ("+examples+"); a host or full URL is refused. `params` go in the query string (fields, limit, after…), `body` holds a POST's parameters (sent form-encoded, objects and arrays as JSON; `json: true` sends a JSON body). `pageId` sends the call with that Page's own token, which Page publishing, comments and Messenger need. Requests that would activate ads or set a budget or spending cap are refused: use the Meta Ads connector's activate_* and update_budget tools. Ad objects created here are created paused.",
		`{"type":"object","properties":{"method":{"type":"string","enum":["GET","POST","DELETE"],"description":"default GET"},"path":{"type":"string","description":"relative to https://graph.facebook.com/`+metaGraphVersion+`, e.g. /me/accounts"},"params":{"type":"object","description":"query string parameters"},"body":{"type":"object","description":"POST parameters"},"json":{"type":"boolean","description":"send body as JSON instead of a form"},"pageId":{"type":"string","description":"send with this Page's token"}},"required":["path"]}`,
		false, true)
}

// metaVersionPrefix is a version segment the agent may have put first.
var metaVersionPrefix = regexp.MustCompile(`^/v\d+\.\d+(/|$)`)

// metaCleanPath checks a path given to api_request: relative to the
// version root, no host, no query, nothing that climbs out.
func metaCleanPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	bad := errors.New("path must be relative to the Graph API root, like /me/accounts or act_123/insights: no host, scheme or query string (put parameters in params)")
	if p == "" {
		return "", errors.New("path is required")
	}
	if strings.Contains(p, "://") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "?#\\%@ \t\r\n") {
		return "", bad
	}
	if strings.Contains(strings.ToLower(p), "graph.facebook.com") || strings.Contains(strings.ToLower(p), "facebook.com") {
		return "", bad
	}
	p = "/" + strings.TrimLeft(p, "/")
	if m := metaVersionPrefix.FindString(p); m != "" {
		p = "/" + strings.TrimLeft(strings.TrimPrefix(p, strings.TrimSuffix(m, "/")), "/")
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", errors.New("path must name an object or an edge (the batch endpoint is not available)")
	}
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", bad
		}
	}
	return p, nil
}

// metaReservedParam names the parameters api_request never passes on:
// the credential, and what would turn a GET into a write or bundle calls.
func metaReservedParam(k string) bool {
	switch strings.ToLower(k) {
	case "access_token", "appsecret_proof", "appsecret_time", "method", "batch", "adbatch", "include_headers":
		return true
	}
	return false
}

// errMetaActivate and errMetaBudget are the guard's refusals.
var (
	errMetaActivate = errors.New("this request would activate ads, and the gateway does not let an agent do that through api_request: use the Meta Ads connector's activate_campaign, activate_ad_set or activate_ad tool, only when the user asked for it")
	errMetaBudget   = errors.New("this request sets a budget or a spending cap, which the gateway does not let an agent do through api_request: use the Meta Ads connector's update_budget tool (or activate_* with its daily budget), only when the user asked for it")
)

// metaSpendKey names a parameter that sets how much may be spent.
func metaSpendKey(k string) bool {
	k = strings.ToLower(k)
	return strings.Contains(k, "budget") || strings.Contains(k, "spend_cap") || strings.Contains(k, "spend_target")
}

// metaActivating reports a status parameter that would turn delivery on.
func metaActivating(k string, v any) bool {
	switch strings.ToLower(k) {
	case "status", "effective_status", "configured_status":
		return metaHasActive(v)
	case "status_option":
		return !strings.EqualFold(strings.TrimSpace(metaValue(v)), "PAUSED")
	}
	return false
}

func metaHasActive(v any) bool {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{") {
			if d, err := metaDecode([]byte(s)); err == nil {
				return metaHasActive(d)
			}
		}
		return strings.EqualFold(s, "ACTIVE")
	case []any:
		for _, e := range x {
			if metaHasActive(e) {
				return true
			}
		}
	}
	return false
}

// metaSpendCheck walks a request's parameters, nested objects and JSON
// strings included, for an activation or a budget.
func metaSpendCheck(v any) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if metaSpendKey(k) {
				return errMetaBudget
			}
			if metaActivating(k, val) {
				return errMetaActivate
			}
			if err := metaSpendCheck(val); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range x {
			if err := metaSpendCheck(e); err != nil {
				return err
			}
		}
	case string:
		s := strings.TrimSpace(x)
		if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			if d, err := metaDecode([]byte(s)); err == nil {
				return metaSpendCheck(d)
			}
		}
	}
	return nil
}

// metaCreatesAds reports a POST that creates ad objects: they are created
// paused whatever the request says (a missing status is ACTIVE at Meta).
func metaCreatesAds(path string) (key string, ok bool) {
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	last := segs[len(segs)-1]
	switch last {
	case "campaigns", "adsets", "ads":
		if len(segs) == 2 && strings.HasPrefix(segs[0], "act_") {
			return "status", true
		}
	case "copies":
		return "status_option", true
	}
	return "", false
}

// apiRequest runs the api_request tool. allow is the connector's
// allow-list check on the path (and on the Page given).
func (s *metaSession) apiRequest(ctx context.Context, a args, allow func(ctx context.Context, path, pageID string) error) (*Result, error) {
	method := strings.ToUpper(strings.TrimSpace(a.str("method")))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost && method != http.MethodDelete {
		return errResult("method must be GET, POST or DELETE"), nil
	}
	path, err := metaCleanPath(a.str("path"))
	if err != nil {
		return errResult("%v", err), nil
	}
	params, err := metaObj(a, "params")
	if err != nil {
		return errResult("%v", err), nil
	}
	body, err := metaObj(a, "body")
	if err != nil {
		return errResult("%v", err), nil
	}
	if body != nil && method != http.MethodPost {
		return errResult("body is for POST; a %s takes params", method), nil
	}
	for _, m := range []map[string]any{params, body} {
		for k := range m {
			if metaReservedParam(k) {
				return errResult("the parameter %s is not accepted: the gateway authenticates the call itself and sends one call at a time", k), nil
			}
		}
	}
	if strings.Contains(path, "async_batch_requests") {
		return errResult("batch requests are not available through api_request: send the calls one by one"), nil
	}
	if method == http.MethodPost {
		if err := metaSpendCheck(map[string]any{"params": params, "body": body}); err != nil {
			return errResult("%v", err), nil
		}
		if key, ok := metaCreatesAds(path); ok {
			if body == nil {
				body = map[string]any{}
			}
			if _, set := params[key]; !set {
				body[key] = "PAUSED"
			}
		}
	}
	pageID := strings.TrimSpace(a.str("pageId"))
	if pageID != "" {
		if pageID, err = metaID("pageId", pageID); err != nil {
			return errResult("%v", err), nil
		}
	}
	if allow != nil {
		if err := allow(ctx, path, pageID); err != nil {
			return errResult("%v", err), nil
		}
	}
	c := metaCall{method: method, path: path, query: url.Values{}}
	for k, v := range params {
		c.query.Set(k, metaValue(v))
	}
	if body != nil {
		if a.boolean("json") {
			c.body, _ = json.Marshal(body)
		} else {
			c.form = url.Values{}
			for k, v := range body {
				c.form.Set(k, metaValue(v))
			}
		}
	}
	var data []byte
	if pageID != "" {
		data, err = s.asPage(ctx, pageID, c)
	} else {
		data, err = s.g.do(ctx, c)
	}
	if err != nil {
		return nil, err
	}
	out := s.g.object(data)
	var l metaListing
	if json.Unmarshal(data, &l) == nil {
		out = clipOutput(out + metaMore(l.Paging))
	}
	return &Result{Text: out}, nil
}

// metaFirstSegment is the object a path starts at ("act_1", "123_456").
func metaFirstSegment(path string) string {
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return seg
}
