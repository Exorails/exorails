package connectors

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// A fake Graph API: routes by method and path, records every request, and
// checks every call the way Meta does when "Require App Secret" is on: the
// token in access_token, and its own appsecret_proof.

const (
	metaTestToken  = "EAAUSERTOKEN0000000000000000000000000000"
	metaTestSecret = "0123456789abcdef0123456789abcdef"
	metaTestPage1  = "EAAPAGEONE11111111111111111111111111111"
	metaTestPage2  = "EAAPAGETWO22222222222222222222222222222"
)

type metaSeen struct {
	Method string
	Path   string
	Query  url.Values
	Form   url.Values
}

func (r metaSeen) token() string { return r.Query.Get("access_token") }

type metaReply struct {
	status int
	body   any
	header map[string]string
}

func metaOK(v any) metaReply { return metaReply{status: 200, body: v} }

func metaGraphErr(status, code, sub int, msg string) metaReply {
	return metaReply{status: status, body: map[string]any{"error": map[string]any{"message": msg, "type": "OAuthException", "code": code, "error_subcode": sub, "fbtrace_id": "Axyz"}}}
}

type metaFake struct {
	t      *testing.T
	secret string
	mu     sync.Mutex
	seen   []metaSeen
	routes map[string]func(metaSeen) metaReply
}

func newMetaFake(t *testing.T, secret string) (*metaFake, *httptest.Server) {
	t.Helper()
	f := &metaFake{t: t, secret: secret, routes: map[string]func(metaSeen) metaReply{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form := url.Values{}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			form, _ = url.ParseQuery(string(body))
		}
		req := metaSeen{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Form: form}
		f.mu.Lock()
		f.seen = append(f.seen, req)
		h := f.routes[r.Method+" "+r.URL.Path]
		f.mu.Unlock()
		var rep metaReply
		tok := req.token()
		switch {
		case r.Header.Get("Authorization") != "":
			rep = metaGraphErr(400, 100, 0, "unexpected Authorization header")
		case tok == "":
			rep = metaGraphErr(400, 104, 0, "An access token is required to request this resource.")
		case f.secret != "" && !strings.Contains(tok, "|") && req.Query.Get("appsecret_proof") != metaProof(tok, f.secret):
			rep = metaGraphErr(400, 100, 0, "Invalid appsecret_proof provided in the API argument")
		case h == nil:
			rep = metaGraphErr(400, 100, 33, "Unsupported "+strings.ToLower(r.Method)+" request. Object with ID does not exist, cannot be loaded due to missing permissions, or does not support this operation.")
		default:
			rep = h(req)
		}
		for k, v := range rep.header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.status)
		_ = json.NewEncoder(w).Encode(rep.body)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *metaFake) on(method, path string, h func(metaSeen) metaReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[method+" "+path] = h
}

// writes lists the POST and DELETE requests seen, in order.
func (f *metaFake) writes() []metaSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []metaSeen
	for _, r := range f.seen {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

func (f *metaFake) reset() {
	f.mu.Lock()
	f.seen = nil
	f.mu.Unlock()
}

// all lists every request seen.
func (f *metaFake) all() []metaSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]metaSeen(nil), f.seen...)
}

// metaBasics are the routes every connector reads: the account, its app,
// debug_token, permissions, the Pages (with their Page tokens, linked
// Instagram accounts) and the ad accounts.
func metaBasics(f *metaFake) {
	f.on("GET", "/me", func(r metaSeen) metaReply {
		if r.token() != metaTestToken {
			return metaGraphErr(400, 190, 463, "Error validating access token: Session has expired. Malformed access token "+r.token())
		}
		return metaOK(map[string]any{"id": "9001", "name": "Exorails Bot"})
	})
	f.on("GET", "/app", func(metaSeen) metaReply { return metaOK(map[string]any{"id": "777", "name": "Exorails Social"}) })
	f.on("GET", "/debug_token", func(r metaSeen) metaReply {
		if r.token() != "777|"+metaTestSecret || r.Query.Get("input_token") != metaTestToken {
			return metaGraphErr(400, 100, 0, "bad debug_token call")
		}
		return metaOK(map[string]any{"data": map[string]any{"app_id": "777", "type": "SYSTEM_USER", "application": "Exorails Social", "expires_at": 0, "is_valid": true, "scopes": []string{"pages_show_list", "pages_read_engagement", "pages_manage_posts", "ads_read"}}})
	})
	f.on("GET", "/me/permissions", func(metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]string{{"permission": "pages_show_list", "status": "granted"}, {"permission": "read_insights", "status": "declined"}}})
	})
	f.on("GET", "/me/accounts", func(r metaSeen) metaReply {
		pages := []map[string]any{
			{"id": "111", "name": "Acme Bakery", "category": "Bakery", "tasks": []string{"MANAGE", "CREATE_CONTENT"}, "followers_count": 1200, "access_token": metaTestPage1, "instagram_business_account": map[string]any{"id": "1784100001", "username": "acme.bakery", "name": "Acme", "followers_count": 900, "media_count": 42}},
			{"id": "222", "name": "Acme Catering", "category": "Caterer", "tasks": []string{"MODERATE"}, "access_token": metaTestPage2, "instagram_business_account": map[string]any{"id": "1784100002", "username": "acme.catering"}},
		}
		if !strings.Contains(r.Query.Get("fields"), "access_token") {
			for _, p := range pages {
				delete(p, "access_token")
			}
		}
		return metaOK(map[string]any{"data": pages})
	})
	f.on("GET", "/me/adaccounts", func(metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]any{
			{"id": "act_1", "name": "Acme EU", "currency": "EUR", "account_status": 1, "timezone_name": "Europe/Paris", "amount_spent": "123456", "spend_cap": "0", "business": map[string]any{"name": "Acme"}},
			{"id": "act_2", "name": "Acme JP", "currency": "JPY", "account_status": 2, "timezone_name": "Asia/Tokyo", "amount_spent": "5000"},
		}})
	})
}

func metaSecretJSON(withAppSecret bool) []byte {
	s := map[string]string{"accessToken": metaTestToken}
	if withAppSecret {
		s["appSecret"] = metaTestSecret
	}
	b, _ := json.Marshal(s)
	return b
}

// callMeta runs a tool and fails the test on a Go error.
func callMeta(t *testing.T, s Session, tool, args string) *Result {
	t.Helper()
	r, err := s.Call(context.Background(), tool, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if r == nil {
		t.Fatalf("%s: nil result", tool)
	}
	return r
}

// noTokens fails when an output carries a token or the app secret.
func noTokens(t *testing.T, where, text string) {
	t.Helper()
	for _, v := range []string{metaTestToken, metaTestPage1, metaTestPage2, metaTestSecret} {
		if strings.Contains(text, v) {
			t.Fatalf("%s leaks a credential: %s", where, text)
		}
	}
}

func TestMetaProof(t *testing.T) {
	// Values from openssl dgst -sha256 -hmac <app secret>.
	if got := metaProof("EAABsbCS1iHgBAexample", metaTestSecret); got != "4811267e2473153e077e1beaee95db59c54a2fbc862ebbf5591bbd4172b312c2" {
		t.Fatalf("proof: %s", got)
	}
	if got := metaProof("PAGE-TOKEN-1", metaTestSecret); got != "d1c1ec7d1ee1802228fc1c61d2df5aa157668f0f910892c108a9109e50a876ad" {
		t.Fatalf("page proof: %s", got)
	}
}

func TestMetaParseSecret(t *testing.T) {
	s := parseMetaSecret([]byte(` {"accessToken":" EAAx ","appSecret":"abc "} `))
	if s.AccessToken != "EAAx" || s.AppSecret != "abc" {
		t.Fatalf("json: %+v", s)
	}
	if s := parseMetaSecret([]byte("EAAbare\n")); s.AccessToken != "EAAbare" || s.AppSecret != "" {
		t.Fatalf("bare: %+v", s)
	}
	g := &netguard.Guard{AllowPrivate: true}
	if _, err := openMetaGraph(g, "https://graph.example", []byte(`{"appSecret":"x"}`)); err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("a missing token must be an authentication error: %v", err)
	}
	if _, err := openMetaGraph(g, "https://graph.example", []byte("EAA token with spaces")); err == nil {
		t.Fatal("a token with spaces must be refused")
	}
}

func TestMetaCleanPath(t *testing.T) {
	ok := map[string]string{
		"/me/accounts":          "/me/accounts",
		"me/accounts":           "/me/accounts",
		"act_123/insights":      "/act_123/insights",
		"/v19.0/111/feed":       "/111/feed",
		"v26.0/111_222/":        "/111_222",
		"/ig_hashtag_search":    "/ig_hashtag_search",
		"/1784100001/media":     "/1784100001/media",
		"/111/conversations/":   "/111/conversations",
		"  /me  ":               "/me",
		"/t_100012345/messages": "/t_100012345/messages",
	}
	for in, want := range ok {
		got, err := metaCleanPath(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "https://graph.facebook.com/v26.0/me", "http://evil.example/me", "//evil.example/me", "/me?fields=id", "/me#x", "/../me", "/me/../../x", "/%2e%2e/me", "/me@evil.example", "graph.facebook.com/me", "/me/\\x", "/", "/v26.0", "/me//accounts"} {
		if got, err := metaCleanPath(bad); err == nil {
			t.Errorf("%q must be refused, got %q", bad, got)
		}
	}
}

func TestMetaSpendGuard(t *testing.T) {
	refused := []map[string]any{
		{"status": "ACTIVE"},
		{"status": "active"},
		{"effective_status": []any{"ACTIVE"}},
		{"configured_status": "ACTIVE"},
		{"status_option": "INHERITED_FROM_SOURCE"},
		{"status_option": "ACTIVE"},
		{"daily_budget": "1000"},
		{"lifetime_budget": 5000},
		{"spend_cap": "100"},
		{"daily_spend_cap": "1"},
		{"lifetime_min_spend_target": "1"},
		{"adset_budgets": []any{map[string]any{"adset_id": "1", "daily_budget": 10}}},
		{"adset_spec": `{"status":"ACTIVE"}`},
		{"nested": map[string]any{"deeper": []any{map[string]any{"status": "ACTIVE"}}}},
		{"campaign_spec": `{"lifetime_budget":100}`},
	}
	for _, p := range refused {
		if err := metaSpendCheck(p); err == nil {
			t.Errorf("%v must be refused", p)
		}
	}
	allowed := []map[string]any{
		{"status": "PAUSED"},
		{"status": "ARCHIVED"},
		{"status_option": "PAUSED"},
		{"name": "Summer", "bid_strategy": "COST_CAP"},
		{"message": "Our budget is tight, status: ACTIVE"},
		{"targeting": `{"geo_locations":{"countries":["FR"]}}`},
	}
	for _, p := range allowed {
		if err := metaSpendCheck(p); err != nil {
			t.Errorf("%v must pass: %v", p, err)
		}
	}
}

func TestMetaErrorMapping(t *testing.T) {
	f, srv := newMetaFake(t, "")
	metaBasics(f)
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()

	// An expired token: the open fails as an authentication failure, which
	// marks the source needs_auth, with the advice and without the token.
	_, err := facebookConnector{base: srv.URL}.Open(ctx, g, Config{}, []byte("EAAEXPIREDTOKEN000000000000000000"))
	if err == nil || !IsKind(err, ErrKindAuth) || !strings.Contains(err.Error(), "authentication failed") || !strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), "Generate a new token") {
		t.Fatalf("expired token: %v", err)
	}
	if strings.Contains(err.Error(), "EAAEXPIREDTOKEN") {
		t.Fatalf("the token is echoed: %v", err)
	}

	gr, err := openMetaGraph(g, srv.URL, []byte(metaTestToken))
	if err != nil {
		t.Fatal(err)
	}
	f.on("GET", "/perm", func(metaSeen) metaReply {
		return metaGraphErr(403, 200, 0, "(#200) Requires pages_manage_posts permission to manage the object")
	})
	f.on("GET", "/perm2", func(metaSeen) metaReply {
		return metaGraphErr(400, 10, 0, "(#10) Application does not have permission for this action")
	})
	f.on("GET", "/slow", func(metaSeen) metaReply {
		rep := metaGraphErr(400, 80001, 0, "There have been too many calls to this Page account. Wait a bit and try again.")
		rep.header = map[string]string{"X-Business-Use-Case-Usage": `{"111":[{"type":"pages","call_count":100,"total_cputime":10,"total_time":20,"estimated_time_to_regain_access":15}]}`, "X-App-Usage": `{"call_count":12,"total_cputime":3,"total_time":4}`}
		return rep
	})
	f.on("GET", "/user17", func(metaSeen) metaReply { return metaGraphErr(400, 17, 0, "User request limit reached") })
	f.on("GET", "/bad", func(metaSeen) metaReply {
		return metaReply{status: 400, body: map[string]any{"error": map[string]any{"message": "Invalid parameter", "code": 100, "error_subcode": 1487930, "error_user_title": "Budget too low", "error_user_msg": "Your budget must be at least 1.00 EUR.", "type": "OAuthException"}}}
	})
	f.on("GET", "/down", func(metaSeen) metaReply {
		return metaGraphErr(500, 2, 0, "An unexpected error has occurred. Please retry your request later.")
	})

	_, err = gr.do(ctx, metaCall{path: "/perm"})
	if !IsKind(err, ErrKindDenied) {
		t.Fatalf("permission: %v", err)
	}
	if r := gr.metaFailure(err, "pages_read_engagement"); !r.IsError || !strings.Contains(r.Text, "permission pages_manage_posts") || !strings.Contains(r.Text, "System users") {
		t.Fatalf("permission named by Meta: %s", r.Text)
	}
	_, err = gr.do(ctx, metaCall{path: "/perm2"})
	if r := gr.metaFailure(err, "read_insights"); !strings.Contains(r.Text, "permission read_insights") {
		t.Fatalf("permission of the tool: %s", r.Text)
	}
	_, err = gr.do(ctx, metaCall{path: "/slow"})
	if !IsRateLimited(err) || RetryAfter(err) != 15*time.Minute || !strings.Contains(err.Error(), "15 minutes") || !strings.Contains(err.Error(), "calls 12%") {
		t.Fatalf("business use case limit: %v (%v)", err, RetryAfter(err))
	}
	_, err = gr.do(ctx, metaCall{path: "/user17"})
	if !IsRateLimited(err) || !strings.Contains(err.Error(), "try again in a few minutes") {
		t.Fatalf("user limit: %v", err)
	}
	_, err = gr.do(ctx, metaCall{path: "/bad"})
	if !IsKind(err, ErrKindInvalid) || !strings.Contains(err.Error(), "Invalid parameter") || !strings.Contains(err.Error(), "Budget too low: Your budget must be at least 1.00 EUR.") {
		t.Fatalf("bad parameter: %v", err)
	}
	_, err = gr.do(ctx, metaCall{path: "/down"})
	if !IsKind(err, ErrKindTransient) {
		t.Fatalf("transient: %v", err)
	}
	_, err = gr.do(ctx, metaCall{path: "/nothing-here"})
	if !IsKind(err, ErrKindNotFound) || !strings.Contains(err.Error(), "assigned the asset") {
		t.Fatalf("missing object: %v", err)
	}
}

func TestMetaAppSecretProof(t *testing.T) {
	// The fake refuses any call whose proof does not match its token: the
	// user token's, a Page token's, and none on the app token.
	f, srv := newMetaFake(t, metaTestSecret)
	metaBasics(f)
	f.on("GET", "/111", func(r metaSeen) metaReply {
		return metaOK(map[string]any{"id": "111", "name": "Acme Bakery", "followers_count": 1200})
	})
	g := &netguard.Guard{AllowPrivate: true}
	s, err := facebookConnector{base: srv.URL}.Open(context.Background(), g, Config{}, metaSecretJSON(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := callMeta(t, s, "get_page", `{"pageId":"111"}`); r.IsError || !strings.Contains(r.Text, "Acme Bakery") {
		t.Fatalf("get_page with a Page token and its proof: %s", r.Text)
	}
	var sawPage, sawApp bool
	for _, r := range f.all() {
		switch {
		case r.token() == metaTestPage1:
			sawPage = r.Query.Get("appsecret_proof") == metaProof(metaTestPage1, metaTestSecret)
		case strings.Contains(r.token(), "|"):
			sawApp = r.Query.Get("appsecret_proof") == ""
		}
	}
	if !sawPage || !sawApp {
		t.Fatalf("proofs: page %v, app token %v", sawPage, sawApp)
	}
	// A wrong app secret is a credential problem, said as such.
	wrong, _ := json.Marshal(map[string]string{"accessToken": metaTestToken, "appSecret": "ffffffffffffffffffffffffffffffff"})
	_, err = facebookConnector{base: srv.URL}.Open(context.Background(), g, Config{}, wrong)
	if !IsKind(err, ErrKindAuth) || !strings.Contains(err.Error(), "App settings → Basic") {
		t.Fatalf("wrong app secret: %v", err)
	}
	// Without the secret, no proof is sent.
	f2, srv2 := newMetaFake(t, "")
	metaBasics(f2)
	s2, err := facebookConnector{base: srv2.URL}.Open(context.Background(), g, Config{}, metaSecretJSON(false))
	if err != nil {
		t.Fatal(err)
	}
	_ = s2.Ping(context.Background())
	for _, r := range f2.all() {
		if r.Query.Get("appsecret_proof") != "" {
			t.Fatalf("a proof without an app secret: %v", r)
		}
	}
	// Without the app secret, the permissions come from /me/permissions.
	if p, _ := s2.Facts()["permissions"].([]string); len(p) != 1 || p[0] != "pages_show_list" {
		t.Fatalf("permissions without the app secret: %v", s2.Facts())
	}
}

func TestMetaRedact(t *testing.T) {
	g := &metaGraph{}
	g.remember(metaTestPage1, "short")
	got := g.redact("token " + metaTestPage1 + " and EAAanotherlongtoken12345678901234 and short")
	if strings.Contains(got, metaTestPage1) || strings.Contains(got, "EAAanother") || !strings.Contains(got, "short") {
		t.Fatalf("redact: %s", got)
	}
	out := g.object([]byte(`{"data":[{"id":"1","access_token":"secret-page-token","name":"x"}],"access_token":"top"}`))
	if strings.Contains(out, "access_token") || strings.Contains(out, "secret-page-token") {
		t.Fatalf("scrub: %s", out)
	}
}

func TestMetaAPIRequestGuards(t *testing.T) {
	f, srv := newMetaFake(t, "")
	metaBasics(f)
	f.on("POST", "/act_1/adsets", func(r metaSeen) metaReply { return metaOK(map[string]string{"id": "AS9"}) })
	f.on("POST", "/act_1/campaigns", func(r metaSeen) metaReply { return metaOK(map[string]string{"id": "C9"}) })
	f.on("POST", "/C1/copies", func(r metaSeen) metaReply { return metaOK(map[string]string{"copied_campaign_id": "C2"}) })
	f.on("GET", "/act_1/campaigns", func(r metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]string{{"id": "C1"}}, "paging": map[string]any{"cursors": map[string]string{"after": "QVFI"}, "next": "https://graph.facebook.com/v26.0/act_1/campaigns?after=QVFI"}})
	})
	f.on("POST", "/111/feed", func(r metaSeen) metaReply { return metaOK(map[string]string{"id": "111_5"}) })
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()
	for _, conn := range []Connector{facebookConnector{base: srv.URL}, instagramConnector{base: srv.URL}, metaAdsConnector{base: srv.URL}} {
		typ := conn.Spec().Type
		s, err := conn.Open(ctx, g, Config{}, metaSecretJSON(false))
		if err != nil {
			t.Fatal(err)
		}
		f.reset()
		for _, args := range []string{
			`{"method":"POST","path":"/C1","body":{"status":"ACTIVE"}}`,
			`{"method":"POST","path":"/AS1","params":{"daily_budget":"5000"}}`,
			`{"method":"POST","path":"/act_1","body":{"spend_cap":"100"}}`,
			`{"method":"POST","path":"/C1/copies","body":{"status_option":"INHERITED_FROM_SOURCE"}}`,
			`{"method":"POST","path":"/act_1/async_batch_requests","body":{"name":"x"}}`,
			`{"method":"GET","path":"/C1","params":{"method":"post","status":"ACTIVE"}}`,
			`{"method":"POST","path":"/me","body":{"batch":"[]"}}`,
			`{"path":"https://graph.facebook.com/v26.0/me"}`,
			`{"path":"//evil.example/me"}`,
			`{"path":"/me","params":{"access_token":"other"}}`,
			`{"method":"PUT","path":"/me"}`,
			`{"method":"GET","path":"/me","body":{"a":1}}`,
		} {
			if r := callMeta(t, s, "api_request", args); !r.IsError {
				t.Fatalf("%s: %s must be refused, got %s", typ, args, r.Text)
			}
		}
		if w := f.writes(); len(w) != 0 {
			t.Fatalf("%s: a refused request reached Meta: %+v", typ, w)
		}
		// Ad objects created through it are paused, whatever the request says.
		if r := callMeta(t, s, "api_request", `{"method":"POST","path":"act_1/adsets","body":{"name":"x","targeting":{"geo_locations":{"countries":["FR"]}}}}`); r.IsError {
			t.Fatalf("%s: %s", typ, r.Text)
		}
		if r := callMeta(t, s, "api_request", `{"method":"POST","path":"/C1/copies","body":{"deep_copy":true}}`); r.IsError {
			t.Fatalf("%s: %s", typ, r.Text)
		}
		w := f.writes()
		if len(w) != 2 || w[0].Form.Get("status") != "PAUSED" || w[0].Form.Get("targeting") != `{"geo_locations":{"countries":["FR"]}}` || w[1].Form.Get("status_option") != "PAUSED" {
			t.Fatalf("%s: paused creation: %+v", typ, w)
		}
		// A filter on delivery status is a read.
		r := callMeta(t, s, "api_request", `{"path":"/act_1/campaigns","params":{"effective_status":["ACTIVE"],"fields":"id,name"}}`)
		if r.IsError || !strings.Contains(r.Text, `"C1"`) || !strings.Contains(r.Text, `after="QVFI"`) {
			t.Fatalf("%s: read: %s", typ, r.Text)
		}
		if q := f.all(); q[len(q)-1].Query.Get("effective_status") != `["ACTIVE"]` {
			t.Fatalf("%s: params as JSON: %v", typ, q[len(q)-1].Query)
		}
		// The Page tokens of /me/accounts never come back.
		r = callMeta(t, s, "api_request", `{"path":"/me/accounts","params":{"fields":"id,name,access_token"}}`)
		if r.IsError || !strings.Contains(r.Text, "Acme Bakery") {
			t.Fatalf("%s: accounts: %s", typ, r.Text)
		}
		noTokens(t, typ+" api_request", r.Text)
		// With pageId, the call carries that Page's token.
		f.reset()
		if r := callMeta(t, s, "api_request", `{"method":"POST","path":"/111/feed","pageId":"111","body":{"message":"hi"}}`); r.IsError {
			t.Fatalf("%s: as the Page: %s", typ, r.Text)
		}
		if w := f.writes(); len(w) != 1 || w[0].token() != metaTestPage1 || w[0].Form.Get("message") != "hi" {
			t.Fatalf("%s: Page token: %+v", typ, w)
		}
	}
}
