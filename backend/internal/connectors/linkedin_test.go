package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// liReq is a request the fake LinkedIn saw.
type liReq struct {
	Method, Path, Query string
	Header              http.Header
	Body                string
}

// liFake stands for api.linkedin.com and www.linkedin.com at once: routes
// keyed by "METHOD escaped-path", a bearer check on /rest and /v2, and a
// record of every request.
type liFake struct {
	srv    *httptest.Server
	mu     sync.Mutex
	reqs   []liReq
	routes map[string]http.HandlerFunc
	token  string
}

func newLIFake(t *testing.T) *liFake {
	t.Helper()
	f := &liFake{routes: map[string]http.HandlerFunc{}, token: "tok-good"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, liReq{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Clone(), string(body)})
		h := f.routes[r.Method+" "+r.URL.EscapedPath()]
		tok := f.token
		f.mu.Unlock()
		if (strings.HasPrefix(r.URL.Path, "/rest/") || strings.HasPrefix(r.URL.Path, "/v2/")) && r.Header.Get("Authorization") != "Bearer "+tok {
			liJSON(w, 401, map[string]any{"status": 401, "serviceErrorCode": 65600, "code": "INVALID_ACCESS_TOKEN", "message": "Invalid access token"})
			return
		}
		if h == nil {
			liJSON(w, 404, map[string]any{"status": 404, "message": "Not Found"})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func liJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *liFake) on(key string, h http.HandlerFunc) {
	f.mu.Lock()
	f.routes[key] = h
	f.mu.Unlock()
}

func (f *liFake) reply(key string, status int, v any) {
	f.on(key, func(w http.ResponseWriter, r *http.Request) { liJSON(w, status, v) })
}

// created answers a create with its id in x-restli-id.
func (f *liFake) created(key, id string) {
	f.on(key, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RestLi-Id", id)
		w.WriteHeader(201)
	})
}

// last is the last request whose "METHOD path" starts with prefix.
func (f *liFake) last(t *testing.T, prefix string) liReq {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.reqs) - 1; i >= 0; i-- {
		if strings.HasPrefix(f.reqs[i].Method+" "+f.reqs[i].Path, prefix) {
			return f.reqs[i]
		}
	}
	t.Fatalf("no request %q among %d", prefix, len(f.reqs))
	return liReq{}
}

// first is the first request whose "METHOD path" starts with prefix.
func (f *liFake) first(t *testing.T, prefix string) liReq {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.reqs {
		if strings.HasPrefix(r.Method+" "+r.Path, prefix) {
			return r
		}
	}
	t.Fatalf("no request %q", prefix)
	return liReq{}
}

func (f *liFake) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reqs {
		if strings.HasPrefix(r.Method+" "+r.Path, prefix) {
			n++
		}
	}
	return n
}

// liMember sets up the member, their Pages and introspection.
func (f *liFake) liMember(scopes string) {
	f.reply("GET /v2/userinfo", 200, map[string]any{"sub": "abc", "name": "Ada Lovelace", "email": "ada@example.com"})
	f.reply("GET /rest/organizationAcls", 200, map[string]any{"elements": []map[string]any{
		{"organization": "urn:li:organization:111", "role": "ADMINISTRATOR", "state": "APPROVED", "roleAssignee": "urn:li:person:abc"},
		{"organizationTarget": "urn:li:organization:222", "role": "ANALYST", "state": "APPROVED"},
	}})
	f.reply("GET /rest/organizations/111", 200, map[string]any{"id": 111, "localizedName": "Exorails", "vanityName": "exorails", "localizedWebsite": "https://exorails.net", "industries": []string{"urn:li:industry:4"}, "staffCountRange": "SIZE_2_TO_10", "description": map[string]any{"localized": map[string]any{"en_US": "The MCP gateway."}}})
	f.reply("GET /rest/organizations/222", 403, map[string]any{"status": 403, "message": "Not enough permissions"})
	f.on("POST /oauth/v2/introspectToken", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != "csecret" {
			liJSON(w, 401, map[string]any{"error": "invalid_client", "error_description": "Client authentication failed"})
			return
		}
		liJSON(w, 200, map[string]any{"active": r.Form.Get("token") == "tok-good", "status": "active", "scope": scopes, "expires_at": time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).Unix(), "client_id": "cid"})
	})
}

func liSecretJSON(parts map[string]string) []byte {
	b, _ := json.Marshal(parts)
	return b
}

func openLI(t *testing.T, f *liFake, cfg Config, secret []byte) *liSession {
	t.Helper()
	c := linkedinConnector{api: f.srv.URL, oauth: f.srv.URL}
	v, err := c.Validate(cfg)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	s, err := c.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, v, secret)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s.(*liSession)
}

func liCall(t *testing.T, s Session, tool, args string) *Result {
	t.Helper()
	res, err := s.Call(context.Background(), tool, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res
}

func TestLIRestliEncoding(t *testing.T) {
	if got := liEsc("urn:li:organization:123"); got != "urn%3Ali%3Aorganization%3A123" {
		t.Fatalf("esc: %s", got)
	}
	if got := liEsc("urn:li:comment:(urn:li:activity:1,2)"); got != "urn%3Ali%3Acomment%3A%28urn%3Ali%3Aactivity%3A1%2C2%29" {
		t.Fatalf("esc compound: %s", got)
	}
	if got := liURNList([]string{"urn:li:sponsoredAccount:1", "urn:li:sponsoredAccount:2"}); got != "List(urn%3Ali%3AsponsoredAccount%3A1,urn%3Ali%3AsponsoredAccount%3A2)" {
		t.Fatalf("list: %s", got)
	}
	for in, want := range map[string]string{
		"/rest/posts/urn:li:share:1":                                   "/rest/posts/urn%3Ali%3Ashare%3A1",
		"List(urn:li:sponsoredAccount:1,urn:li:sponsoredAccount:2)":    "List(urn%3Ali%3AsponsoredAccount%3A1,urn%3Ali%3AsponsoredAccount%3A2)",
		"(entity:urn:li:comment:(urn:li:activity:1,2))":                "(entity:urn%3Ali%3Acomment%3A%28urn%3Ali%3Aactivity%3A1%2C2%29)",
		"/rest/socialActions/urn:li:ugcPost:9/comments":                "/rest/socialActions/urn%3Ali%3AugcPost%3A9/comments",
		"author=urn%3Ali%3Aorganization%3A5&q=author":                  "author=urn%3Ali%3Aorganization%3A5&q=author",
		"(actor:urn:li:person:aBc-1,entity:urn:li:activity:7)&q=x":     "(actor:urn%3Ali%3Aperson%3AaBc-1,entity:urn%3Ali%3Aactivity%3A7)&q=x",
		"search=(status:(values:List(ACTIVE)))&account=urn:li:x:1#bad": "search=(status:(values:List(ACTIVE)))&account=urn%3Ali%3Ax%3A1#bad",
	} {
		if got := liEncodeURNs(in); got != want {
			t.Errorf("encode %q:\n got %q\nwant %q", in, got, want)
		}
	}
	if got := liQuery("q", "author", "author", liEsc("urn:li:organization:1"), "start", "", "count", "10"); got != "?q=author&author=urn%3Ali%3Aorganization%3A1&count=10" {
		t.Fatalf("query: %s", got)
	}
	day := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	if got := liDate(day); got != "(year:2026,month:3,day:4)" {
		t.Fatalf("date: %s", got)
	}
	tc, err := liTargetingCriteria(json.RawMessage(`{"locations":["urn:li:geo:102221843"],"skills":["urn:li:skill:17"],"exclude":{"titles":["urn:li:title:4"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := liRestli(tc); got != "(exclude:(or:(urn%3Ali%3AadTargetingFacet%3Atitles:List(urn%3Ali%3Atitle%3A4))),include:(and:List((or:(urn%3Ali%3AadTargetingFacet%3Alocations:List(urn%3Ali%3Ageo%3A102221843))),(or:(urn%3Ali%3AadTargetingFacet%3Askills:List(urn%3Ali%3Askill%3A17))))))" {
		t.Fatalf("restli: %s", got)
	}
	if id, ok := liOrgID("https://www.linkedin.com/company/12345/admin/"); !ok || id != "12345" {
		t.Fatalf("org id from link: %s %v", id, ok)
	}
	if u, err := liPostURN("https://www.linkedin.com/feed/update/urn:li:activity:7012345/"); err != nil || u != "urn:li:activity:7012345" {
		t.Fatalf("post from link: %s %v", u, err)
	}
	if _, err := liPostURN("urn:li:organization:1"); err == nil {
		t.Fatal("an organization is not a post")
	}
	if th, id, ok := liCommentKey("urn:li:comment:(urn:li:ugcPost:9,42)"); !ok || th != "urn:li:ugcPost:9" || id != "42" {
		t.Fatalf("comment key: %s %s %v", th, id, ok)
	}
}

func TestLILittleText(t *testing.T) {
	in := "Launch day! @[Exorails](urn:li:organization:111) ships v2 (beta) — #MCP #AI_agents *now* 50% off [promo] {x} a|b <3 ~ \\ email@x.com C#"
	got := liLittle(in)
	want := `Launch day! @[Exorails](urn:li:organization:111) ships v2 \(beta\) — #MCP #AI\_agents \*now\* 50% off \[promo\] \{x\} a\|b \<3 \~ \\ email\@x.com C\#`
	if got != want {
		t.Fatalf("little:\n got %s\nwant %s", got, want)
	}
	if back := liPlain(got); back != in {
		t.Fatalf("plain:\n got %s\nwant %s", back, in)
	}
	if got := liPlain(`Hello {hashtag|\#|MyTag} and \*stars\*`); got != "Hello #MyTag and *stars*" {
		t.Fatalf("template: %s", got)
	}
	if got := liLittle("@[A (B)](urn:li:organization:1)"); got != `@[A \(B\)](urn:li:organization:1)` {
		t.Fatalf("mention name: %s", got)
	}
}

func TestLIParseSecret(t *testing.T) {
	s, err := liParseSecret([]byte(" Bearer abc "))
	if err != nil || s.AccessToken != "abc" {
		t.Fatalf("bare: %+v %v", s, err)
	}
	s, err = liParseSecret(liSecretJSON(map[string]string{"accessToken": "a", "refreshToken": "r", "clientId": "c", "clientSecret": "x"}))
	if err != nil || s.RefreshToken != "r" || s.ClientSecret != "x" {
		t.Fatalf("json: %+v %v", s, err)
	}
	if _, err := liParseSecret(liSecretJSON(map[string]string{"clientId": "c"})); err == nil || !strings.Contains(err.Error(), "token generator") {
		t.Fatalf("missing: %v", err)
	}
	if _, err := liParseSecret([]byte(`{"accessToken":`)); err == nil {
		t.Fatal("broken JSON")
	}
}

func TestLIValidateAndSpec(t *testing.T) {
	c := linkedinConnector{}
	sp := c.Spec()
	if sp.SecretKind != "credentials" || len(sp.SecretParts) != 4 || sp.Docs != "/docs/connectors/linkedin" {
		t.Fatalf("spec: %+v", sp)
	}
	cfg, err := c.Validate(Config{"organizationIds": "urn:li:organization:111\nhttps://www.linkedin.com/company/222/", "defaultAuthor": "111", "apiVersion": "202607"})
	if err != nil || fmt.Sprint(cfg["organizationIds"]) != "[111 222]" || cfg["defaultAuthor"] != "111" || cfg["apiVersion"] != "202607" || cfg["defaultVisibility"] != "PUBLIC" {
		t.Fatalf("validate: %v %v", cfg, err)
	}
	for _, bad := range []Config{{"organizationIds": "exorails"}, {"apiVersion": "2026-09"}, {"organizationIds": "111", "defaultAuthor": "333"}, {"defaultVisibility": "SECRET"}} {
		if _, err := c.Validate(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if _, has := cfg["readOnly"]; has {
		t.Fatal("no read-only option")
	}
	tools := c.Tools(cfg)
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
		var ann map[string]bool
		_ = json.Unmarshal(tl.Annotations, &ann)
		write := strings.HasPrefix(tl.Name, "create_") || strings.HasPrefix(tl.Name, "edit_") || strings.HasPrefix(tl.Name, "delete_") || tl.Name == "comment" || tl.Name == "react" || tl.Name == "unreact" || tl.Name == "set_comments" || tl.Name == "api_request"
		if ann["readOnlyHint"] == write {
			t.Errorf("%s: readOnlyHint %v", tl.Name, ann["readOnlyHint"])
		}
		if strings.HasPrefix(tl.Name, "delete_") && !ann["destructiveHint"] {
			t.Errorf("%s is destructive", tl.Name)
		}
		var schema map[string]any
		if json.Unmarshal(tl.InputSchema, &schema) != nil {
			t.Errorf("%s: schema is not JSON", tl.Name)
		}
	}
	for _, n := range []string{"whoami", "list_pages", "get_page", "list_page_posts", "get_post", "list_comments", "list_reactions", "page_stats", "post_stats", "member_post_stats", "profile_stats", "page_followers_count", "create_post", "edit_post", "delete_post", "comment", "delete_comment", "react", "unreact", "api_request"} {
		if !names[n] {
			t.Errorf("missing tool %s", n)
		}
	}
}

func TestLIOpenFactsAndHeaders(t *testing.T) {
	f := newLIFake(t)
	f.liMember("openid,profile,w_member_social,r_organization_social,w_organization_social,rw_organization_admin")
	s := openLI(t, f, Config{}, liSecretJSON(map[string]string{"accessToken": "tok-good", "clientId": "cid", "clientSecret": "csecret"}))
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	ui := f.last(t, "GET /v2/userinfo")
	if ui.Header.Get("Authorization") != "Bearer tok-good" || ui.Header.Get("LinkedIn-Version") != "" {
		t.Fatalf("userinfo headers: %v", ui.Header)
	}
	acl := f.last(t, "GET /rest/organizationAcls")
	if acl.Header.Get("LinkedIn-Version") != liVersion || acl.Header.Get("X-Restli-Protocol-Version") != "2.0.0" || acl.Query != "q=roleAssignee&state=APPROVED&count=100&start=0" {
		t.Fatalf("acls: %v %s", acl.Header, acl.Query)
	}
	facts := s.Facts()
	b, _ := json.Marshal(facts)
	if facts["account"] != "Ada Lovelace" || facts["member"] != "urn:li:person:abc" || facts["tokenExpiresAt"] != "2026-12-01T10:00:00Z" {
		t.Fatalf("facts: %s", b)
	}
	if !strings.Contains(string(b), `"Exorails (111): ADMINISTRATOR"`) || !strings.Contains(string(b), `"Page (222): ANALYST"`) || !strings.Contains(string(b), `"rw_organization_admin"`) {
		t.Fatalf("facts pages/scopes: %s", b)
	}
	for _, secret := range []string{"tok-good", "csecret"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("facts leak %s: %s", secret, b)
		}
	}
	res := liCall(t, s, "whoami", `{}`)
	if res.IsError || !strings.Contains(res.Text, "Member: Ada Lovelace (urn:li:person:abc)") || !strings.Contains(res.Text, "- Exorails (111): ADMINISTRATOR") || !strings.Contains(res.Text, "Token expires: 2026-12-01") {
		t.Fatalf("whoami:\n%s", res.Text)
	}
	res = liCall(t, s, "list_pages", `{}`)
	if res.IsError || !strings.Contains(res.Text, "| 111 | Exorails | exorails | ADMINISTRATOR |") {
		t.Fatalf("pages:\n%s", res.Text)
	}

	// The API version option goes in the header; a sunset one says what to do.
	f.on("GET /rest/organizations/111", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("LinkedIn-Version") != liVersion {
			liJSON(w, 426, map[string]any{"status": 426, "code": "NONEXISTENT_VERSION", "message": "Requested version 202301 is not active"})
			return
		}
		liJSON(w, 200, map[string]any{"localizedName": "Exorails", "vanityName": "exorails", "description": map[string]any{"localized": map[string]any{"en_US": "The MCP gateway."}}})
	})
	res = liCall(t, s, "get_page", `{"page":"111"}`)
	if res.IsError || !strings.Contains(res.Text, "Page: Exorails (urn:li:organization:111)") || !strings.Contains(res.Text, "The MCP gateway.") {
		t.Fatalf("page:\n%s", res.Text)
	}
	old := openLI(t, f, Config{"apiVersion": "202301"}, []byte("tok-good"))
	res = liCall(t, old, "get_page", `{"page":"111"}`)
	if !res.IsError || !strings.Contains(res.Text, "202301") || !strings.Contains(res.Text, "API version option") {
		t.Fatalf("sunset version: %s", res.Text)
	}
}

func TestLIRefreshOn401(t *testing.T) {
	f := newLIFake(t)
	f.liMember("openid,profile,w_member_social")
	var refreshForm url.Values
	f.on("POST /oauth/v2/accessToken", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		refreshForm = r.Form
		if r.Form.Get("refresh_token") != "rt-1" {
			liJSON(w, 400, map[string]any{"error": "invalid_request", "error_description": "The provided authorization grant or refresh token is invalid, expired or revoked"})
			return
		}
		liJSON(w, 200, map[string]any{"access_token": "tok-good", "expires_in": 5184000, "refresh_token": "rt-2", "refresh_token_expires_in": 31536000})
	})
	s := openLI(t, f, Config{}, liSecretJSON(map[string]string{"accessToken": "tok-old", "refreshToken": "rt-1", "clientId": "cid", "clientSecret": "csecret"}))
	if refreshForm.Get("grant_type") != "refresh_token" || refreshForm.Get("client_id") != "cid" || refreshForm.Get("client_secret") != "csecret" {
		t.Fatalf("refresh form: %v", refreshForm)
	}
	if n := f.count("GET /v2/userinfo"); n != 2 {
		t.Fatalf("userinfo sent %d times, want the refused one and the retry", n)
	}
	if s.memberURN() != "urn:li:person:abc" || s.c.token() != "tok-good" || s.c.sec.RefreshToken != "rt-2" {
		t.Fatalf("after refresh: %s %s", s.memberURN(), s.c.sec.RefreshToken)
	}
	if exp := s.Facts()["refreshTokenExpiresAt"]; exp == nil {
		t.Fatal("refresh token expiry not in the facts")
	}

	// No refresh token: the token's refusal says to generate a new one, and
	// the error carries no credential.
	_, err := linkedinConnector{api: f.srv.URL, oauth: f.srv.URL}.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, Config{}, []byte("tok-old"))
	if !IsKind(err, ErrKindAuth) || !strings.Contains(err.Error(), "token generator") || strings.Contains(err.Error(), "tok-old") {
		t.Fatalf("expired: %v", err)
	}
	// A refused refresh token says so.
	_, err = linkedinConnector{api: f.srv.URL, oauth: f.srv.URL}.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, Config{}, liSecretJSON(map[string]string{"accessToken": "tok-old", "refreshToken": "rt-x", "clientId": "cid", "clientSecret": "csecret"}))
	if !IsKind(err, ErrKindAuth) || !strings.Contains(err.Error(), "refused the refresh token") || strings.Contains(err.Error(), "rt-x") || strings.Contains(err.Error(), "csecret") {
		t.Fatalf("refused refresh: %v", err)
	}
}

func TestLIErrorMapping(t *testing.T) {
	c, err := newLIClient(&netguard.Guard{AllowPrivate: true}, "http://127.0.0.1:1", "http://127.0.0.1:1", "", liSecret{AccessToken: "secret-token-value"})
	if err != nil {
		t.Fatal(err)
	}
	c.throttle = "LinkedIn's call limit is reached (500 calls a day for the app)"
	c.expiresAt = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	err = c.fail(&liReply{status: 401, data: []byte(`{"status":401,"message":"Invalid access token"}`), header: http.Header{}}, liNeed{})
	if !IsKind(err, ErrKindAuth) || !strings.Contains(err.Error(), "expired on 2026-09-01") {
		t.Fatalf("401: %v", err)
	}
	err = c.fail(&liReply{status: 429, data: []byte(`{"status":429,"message":"Resource level throttle limit for calls to this resource is reached."}`), header: http.Header{}}, liNeed{})
	if !IsKind(err, ErrKindDailyQuota) || !IsRateLimited(err) || !strings.Contains(err.Error(), "500 calls a day") || !strings.Contains(err.Error(), "midnight UTC") {
		t.Fatalf("429: %v", err)
	}
	// 403 with unknown scopes names the scope, the product and the role.
	err = c.fail(&liReply{status: 403, data: []byte(`{"status":403,"serviceErrorCode":100,"message":"Not enough permissions to access: partnerApiPostsExternal.CREATE.20260901"}`), header: http.Header{}}, liNeedOrgPost)
	if !IsKind(err, ErrKindDenied) || !strings.Contains(err.Error(), "w_organization_social") || !strings.Contains(err.Error(), liProductCM) || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("403: %v", err)
	}
	// Known scopes: the missing one is named.
	c.inspected, c.scopes = true, map[string]bool{"w_member_social": true}
	err = c.fail(&liReply{status: 403, data: []byte(`{"status":403,"message":"denied"}`), header: http.Header{}}, liNeedOrgPost)
	if !strings.Contains(err.Error(), "does not have") || !strings.Contains(err.Error(), "Products tab") {
		t.Fatalf("403 known: %v", err)
	}
	// 422 details and no credential in a message.
	err = c.fail(&liReply{status: 422, data: []byte(`{"message":"bad input for secret-token-value","errorDetails":{"inputErrors":[{"code":"FIELD_LENGTH_TOO_LONG","description":"too long","input":{"inputPath":{"fieldPath":"commentary"}}}]}}`), header: http.Header{}}, liNeed{})
	if !IsKind(err, ErrKindInvalid) || !strings.Contains(err.Error(), "commentary: too long") || strings.Contains(err.Error(), "secret-token-value") {
		t.Fatalf("422: %v", err)
	}
}

func TestLIScopesBeforeCalling(t *testing.T) {
	f := newLIFake(t)
	f.liMember("openid,profile,w_member_social")
	s := openLI(t, f, Config{}, liSecretJSON(map[string]string{"accessToken": "tok-good", "clientId": "cid", "clientSecret": "csecret"}))
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.count("GET /rest/organizationAcls") != 0 {
		t.Fatal("the Pages were listed without the scope")
	}
	if w, _ := s.Facts()["warnings"].([]string); len(w) == 0 || !strings.Contains(strings.Join(w, " "), "rw_organization_admin") {
		t.Fatalf("warnings: %v", s.Facts()["warnings"])
	}
	res := liCall(t, s, "list_page_posts", `{"page":"111"}`)
	if !res.IsError || !strings.Contains(res.Text, "r_organization_social") || !strings.Contains(res.Text, liProductCM) {
		t.Fatalf("no CM: %s", res.Text)
	}
	res = liCall(t, s, "member_post_stats", `{}`)
	if !res.IsError || !strings.Contains(res.Text, "r_member_postAnalytics") {
		t.Fatalf("no analytics: %s", res.Text)
	}
	if f.count("GET /rest/posts") != 0 || f.count("GET /rest/memberCreatorPostAnalytics") != 0 {
		t.Fatal("called LinkedIn without the scope")
	}
}

func TestLIPostsAndAllowList(t *testing.T) {
	f := newLIFake(t)
	f.liMember("")
	f.created("POST /rest/posts", "urn:li:share:7001")
	s := openLI(t, f, Config{"organizationIds": "111"}, []byte("tok-good"))
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}

	res := liCall(t, s, "create_post", `{"text":"Hello (world) #MCP","visibility":"CONNECTIONS"}`)
	if res.IsError || !strings.Contains(res.Text, "urn:li:share:7001") || !strings.Contains(res.Text, "https://www.linkedin.com/feed/update/urn:li:share:7001/") {
		t.Fatalf("member post: %s", res.Text)
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(f.last(t, "POST /rest/posts").Body), &body)
	if body["author"] != "urn:li:person:abc" || body["commentary"] != `Hello \(world\) #MCP` || body["visibility"] != "CONNECTIONS" || body["lifecycleState"] != "PUBLISHED" {
		t.Fatalf("post body: %v", body)
	}
	if d, _ := body["distribution"].(map[string]any); d["feedDistribution"] != "MAIN_FEED" {
		t.Fatalf("distribution: %v", body["distribution"])
	}

	res = liCall(t, s, "create_post", `{"as":"111","text":"From the Page","poll":{"question":"Which?","options":["A","B"]}}`)
	if res.IsError {
		t.Fatal(res.Text)
	}
	_ = json.Unmarshal([]byte(f.last(t, "POST /rest/posts").Body), &body)
	if body["author"] != "urn:li:organization:111" || !strings.Contains(fmt.Sprint(body["content"]), "duration:THREE_DAYS") {
		t.Fatalf("page poll: %v", body)
	}
	n := f.count("POST /rest/posts")
	res = liCall(t, s, "create_post", `{"as":"222","text":"Not allowed"}`)
	if !res.IsError || !strings.Contains(res.Text, "not among this connector's allowed Pages") || f.count("POST /rest/posts") != n {
		t.Fatalf("allow-list: %s", res.Text)
	}
	res = liCall(t, s, "create_post", `{"text":"two","link":{"url":"https://exorails.net"},"poll":{"question":"q","options":["a","b"]}}`)
	if !res.IsError || !strings.Contains(res.Text, "one kind of content") {
		t.Fatalf("two kinds: %s", res.Text)
	}

	// Reading, editing and deleting check the author against the allowed Pages.
	post := map[string]any{"id": "urn:li:share:7001", "author": "urn:li:organization:111", "commentary": `Big \(news\) {hashtag|\#|MCP}`, "visibility": "PUBLIC", "lifecycleState": "PUBLISHED", "publishedAt": 1760000000000,
		"distribution": map[string]any{"feedDistribution": "MAIN_FEED"}, "content": map[string]any{"article": map[string]any{"source": "https://exorails.net", "title": "Exorails"}}}
	f.reply("GET /rest/posts/urn%3Ali%3Ashare%3A7001", 200, post)
	f.reply("GET /rest/socialMetadata/urn%3Ali%3Ashare%3A7001", 200, map[string]any{"reactionSummaries": map[string]any{"LIKE": map[string]any{"count": 12}, "PRAISE": map[string]any{"count": 3}}, "commentsState": "OPEN", "commentSummary": map[string]any{"count": 4, "topLevelCount": 3}})
	f.reply("GET /rest/posts/urn%3Ali%3Ashare%3A9", 200, map[string]any{"id": "urn:li:share:9", "author": "urn:li:organization:999"})
	res = liCall(t, s, "get_post", `{"post":"https://www.linkedin.com/feed/update/urn:li:share:7001/"}`)
	if res.IsError || !strings.Contains(res.Text, "by Exorails (urn:li:organization:111)") || !strings.Contains(res.Text, "Big (news) #MCP") || !strings.Contains(res.Text, "LIKE 12, PRAISE 3 · comments 4 (3 top-level), open") || !strings.Contains(res.Text, "Link: Exorails — https://exorails.net") {
		t.Fatalf("get_post:\n%s", res.Text)
	}
	if res := liCall(t, s, "get_post", `{"post":"urn:li:share:9"}`); !res.IsError || !strings.Contains(res.Text, "outside this connector's allowed Pages") {
		t.Fatalf("foreign post: %s", res.Text)
	}
	f.on("POST /rest/posts/urn%3Ali%3Ashare%3A7001", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	f.on("DELETE /rest/posts/urn%3Ali%3Ashare%3A7001", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	res = liCall(t, s, "edit_post", `{"post":"urn:li:share:7001","text":"Fixed *typo*"}`)
	edit := f.last(t, "POST /rest/posts/urn%3Ali%3Ashare%3A7001")
	if res.IsError || edit.Header.Get("X-RestLi-Method") != "PARTIAL_UPDATE" || edit.Body != `{"patch":{"$set":{"commentary":"Fixed \\*typo\\*"}}}` {
		t.Fatalf("edit: %s %v %s", res.Text, edit.Header, edit.Body)
	}
	res = liCall(t, s, "delete_post", `{"post":"urn:li:share:7001"}`)
	del := f.last(t, "DELETE /rest/posts/urn%3Ali%3Ashare%3A7001")
	if res.IsError || del.Header.Get("X-RestLi-Method") != "DELETE" {
		t.Fatalf("delete: %s %v", res.Text, del.Header)
	}
	if res := liCall(t, s, "delete_post", `{"post":"urn:li:share:9"}`); !res.IsError || f.count("DELETE /rest/posts/urn%3Ali%3Ashare%3A9") != 0 {
		t.Fatalf("foreign delete: %s", res.Text)
	}

	// The Page's posts.
	f.on("GET /rest/posts", func(w http.ResponseWriter, r *http.Request) {
		liJSON(w, 200, map[string]any{"elements": []any{post}, "paging": map[string]any{"total": 1}})
	})
	res = liCall(t, s, "list_page_posts", `{"count":5}`)
	lp := f.last(t, "GET /rest/posts")
	if res.IsError || lp.Query != "q=author&author=urn%3Ali%3Aorganization%3A111&count=5&start=0&sortBy=LAST_MODIFIED" || lp.Header.Get("X-RestLi-Method") != "FINDER" || !strings.Contains(res.Text, "| urn:li:share:7001 |") {
		t.Fatalf("list posts: %s\n%s", lp.Query, res.Text)
	}
}

func TestLIMediaUploads(t *testing.T) {
	liPollEvery, liMediaWait = time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { liPollEvery, liMediaWait = 2*time.Second, 30*time.Second })
	f := newLIFake(t)
	f.liMember("")
	f.created("POST /rest/posts", "urn:li:share:8001")
	png := bytes.Repeat([]byte{0x89, 'P', 'N', 'G'}, 64)
	f.on("GET /media/cat.png", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the media source got the token")
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	video := bytes.Repeat([]byte("v"), 10)
	f.on("GET /media/clip.mp4", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(video)
	})
	f.on("POST /rest/images", func(w http.ResponseWriter, r *http.Request) {
		liJSON(w, 200, map[string]any{"value": map[string]any{"uploadUrl": f.srv.URL + "/upload/img1", "image": "urn:li:image:C1", "uploadUrlExpiresAt": 1}})
	})
	var uploaded []byte
	f.on("PUT /upload/img1", func(w http.ResponseWriter, r *http.Request) {
		uploaded, _ = io.ReadAll(r.Body)
		w.WriteHeader(201)
	})
	f.reply("GET /rest/images/urn%3Ali%3Aimage%3AC1", 200, map[string]any{"status": "AVAILABLE"})
	s := openLI(t, f, Config{}, []byte("tok-good"))

	res := liCall(t, s, "create_post", `{"as":"111","text":"A cat","images":[{"url":"`+f.srv.URL+`/media/cat.png","altText":"cat"}]}`)
	if res.IsError {
		t.Fatal(res.Text)
	}
	init := f.last(t, "POST /rest/images")
	if init.Query != "action=initializeUpload" || init.Body != `{"initializeUploadRequest":{"owner":"urn:li:organization:111"}}` {
		t.Fatalf("init: %s %s", init.Query, init.Body)
	}
	put := f.last(t, "PUT /upload/img1")
	if put.Header.Get("Authorization") != "Bearer tok-good" || !bytes.Equal(uploaded, png) {
		t.Fatalf("image PUT: %v %d bytes", put.Header, len(uploaded))
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(f.last(t, "POST /rest/posts").Body), &body)
	media := body["content"].(map[string]any)["media"].(map[string]any)
	if media["id"] != "urn:li:image:C1" || media["altText"] != "cat" {
		t.Fatalf("image post: %v", body)
	}

	// A video in two parts: no token on the signed part URLs, ETags in order.
	f.on("POST /rest/videos", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("action") == "finalizeUpload" {
			w.WriteHeader(200)
			return
		}
		liJSON(w, 200, map[string]any{"value": map[string]any{"video": "urn:li:video:V1", "uploadToken": "",
			"uploadInstructions": []map[string]any{{"uploadUrl": f.srv.URL + "/upload/v2", "firstByte": 6, "lastByte": 9}, {"uploadUrl": f.srv.URL + "/upload/v1", "firstByte": 0, "lastByte": 5}}}})
	})
	parts := map[string]string{}
	for _, p := range []string{"v1", "v2"} {
		f.on("PUT /upload/"+p, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			parts[r.URL.Path] = string(b)
			if r.Header.Get("Authorization") != "" {
				t.Error("a video part got the token")
			}
			w.Header().Set("ETag", `"etag-`+strings.TrimPrefix(r.URL.Path, "/upload/")+`"`)
			w.WriteHeader(200)
		})
	}
	status := "PROCESSING"
	f.on("GET /rest/videos/urn%3Ali%3Avideo%3AV1", func(w http.ResponseWriter, r *http.Request) { liJSON(w, 200, map[string]any{"status": status}) })
	res = liCall(t, s, "create_post", `{"text":"A clip","video":{"url":"`+f.srv.URL+`/media/clip.mp4","title":"Clip"}}`)
	init = f.first(t, "POST /rest/videos")
	if !strings.Contains(init.Body, `"fileSizeBytes":10`) || !strings.Contains(init.Body, `"owner":"urn:li:person:abc"`) {
		t.Fatalf("video init: %s", init.Body)
	}
	fin := f.last(t, "POST /rest/videos")
	if fin.Query != "action=finalizeUpload" || !strings.Contains(fin.Body, `"uploadedPartIds":["etag-v1","etag-v2"]`) {
		t.Fatalf("finalize: %s %s", fin.Query, fin.Body)
	}
	if parts["/upload/v1"] != "vvvvvv" || parts["/upload/v2"] != "vvvv" {
		t.Fatalf("parts: %v", parts)
	}
	// Still processing after the wait: nothing posted, the URN to reuse given.
	if !strings.Contains(res.Text, "mediaUrn=urn:li:video:V1") || f.count("POST /rest/posts") != 1 {
		t.Fatalf("processing: %s", res.Text)
	}
	status = "AVAILABLE"
	res = liCall(t, s, "create_post", `{"text":"A clip","mediaUrn":"urn:li:video:V1","mediaTitle":"Clip"}`)
	if res.IsError || f.count("POST /rest/posts") != 2 || !strings.Contains(f.last(t, "POST /rest/posts").Body, `"media":{"id":"urn:li:video:V1","title":"Clip"}`) {
		t.Fatalf("video post: %s", res.Text)
	}

	// An upload address off LinkedIn's hosts never gets the token.
	if _, err := s.c.uploadAllowed("https://evil.example.com/up"); err == nil {
		t.Fatal("foreign upload host accepted")
	}
	if _, err := s.c.uploadAllowed("https://www.linkedin.com/dms-uploads/x"); err != nil {
		t.Fatalf("LinkedIn upload host refused: %v", err)
	}
}

func TestLICommentsReactionsStats(t *testing.T) {
	f := newLIFake(t)
	f.liMember("")
	s := openLI(t, f, Config{"defaultAuthor": "111"}, []byte("tok-good"))
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	comment := "urn:li:comment:(urn:li:activity:5,42)"
	encComment := "urn%3Ali%3Acomment%3A%28urn%3Ali%3Aactivity%3A5%2C42%29"

	f.on("POST /rest/socialActions/"+encComment+"/comments", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RestLi-Id", "43")
		liJSON(w, 201, map[string]any{"commentUrn": "urn:li:comment:(urn:li:activity:5,43)", "id": "43"})
	})
	res := liCall(t, s, "comment", `{"text":"Thanks!","replyTo":"`+comment+`"}`)
	c := f.last(t, "POST /rest/socialActions/")
	if res.IsError || !strings.Contains(res.Text, "Replied as Exorails") || !strings.Contains(res.Text, "urn:li:comment:(urn:li:activity:5,43)") ||
		c.Body != `{"actor":"urn:li:organization:111","message":{"text":"Thanks!"},"object":"urn:li:activity:5","parentComment":"urn:li:comment:(urn:li:activity:5,42)"}` {
		t.Fatalf("reply: %s\n%s", res.Text, c.Body)
	}
	f.on("DELETE /rest/socialActions/urn%3Ali%3Aactivity%3A5/comments/42", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	res = liCall(t, s, "delete_comment", `{"comment":"`+comment+`"}`)
	if res.IsError || f.last(t, "DELETE /rest/socialActions/").Query != "actor=urn%3Ali%3Aorganization%3A111" {
		t.Fatalf("delete comment: %s", res.Text)
	}
	f.on("POST /rest/socialActions/urn%3Ali%3Aactivity%3A5/comments/42", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	res = liCall(t, s, "edit_comment", `{"comment":"`+comment+`","text":"Edited","as":"member"}`)
	ec := f.last(t, "POST /rest/socialActions/urn%3Ali%3Aactivity%3A5/comments/42")
	if res.IsError || ec.Header.Get("X-RestLi-Method") != "PARTIAL_UPDATE" || ec.Query != "actor=urn%3Ali%3Aperson%3Aabc" || ec.Body != `{"patch":{"message":{"$set":{"text":"Edited"}}}}` {
		t.Fatalf("edit comment: %s %s %s", res.Text, ec.Query, ec.Body)
	}

	f.reply("POST /rest/reactions", 201, map[string]any{"id": "urn:li:reaction:(urn:li:organization:111,urn:li:share:1)"})
	res = liCall(t, s, "react", `{"target":"urn:li:share:1","type":"praise"}`)
	rr := f.last(t, "POST /rest/reactions")
	if res.IsError || rr.Query != "actor=urn%3Ali%3Aorganization%3A111" || rr.Body != `{"reactionType":"PRAISE","root":"urn:li:share:1"}` {
		t.Fatalf("react: %s %s %s", res.Text, rr.Query, rr.Body)
	}
	unreact := "/rest/reactions/(actor:urn%3Ali%3Aorganization%3A111,entity:urn%3Ali%3Ashare%3A1)"
	f.on("DELETE "+unreact, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	if res := liCall(t, s, "unreact", `{"target":"urn:li:share:1"}`); res.IsError {
		t.Fatalf("unreact: %s", res.Text)
	}
	f.reply("GET /rest/reactions/(entity:urn%3Ali%3Ashare%3A1)", 200, map[string]any{"elements": []map[string]any{{"actor": "urn:li:person:zzz", "reactionType": "LIKE", "created": map[string]any{"time": 1760000000000}}}, "paging": map[string]any{"total": 1}})
	res = liCall(t, s, "list_reactions", `{"target":"urn:li:share:1"}`)
	if res.IsError || !strings.Contains(res.Text, "| urn:li:person:zzz | LIKE |") || f.last(t, "GET /rest/reactions/").Query != "q=entity&sort=(value:REVERSE_CHRONOLOGICAL)&start=0&count=10" {
		t.Fatalf("reactions: %s", res.Text)
	}
	res = liCall(t, s, "list_comments", `{"post":"urn:li:share:1"}`)
	if res.IsError || res.Text != "No comments." {
		t.Fatalf("no comments: %s", res.Text)
	}

	// Page analytics.
	f.reply("GET /rest/organizationalEntityFollowerStatistics", 200, map[string]any{"elements": []map[string]any{{
		"followerCountsBySeniority": []map[string]any{{"seniority": "urn:li:seniority:3", "followerCounts": map[string]any{"organicFollowerCount": 40, "paidFollowerCount": 2}}, {"seniority": "urn:li:seniority:5", "followerCounts": map[string]any{"organicFollowerCount": 70, "paidFollowerCount": 0}}},
	}}})
	f.reply("GET /rest/networkSizes/urn%3Ali%3Aorganization%3A111", 200, map[string]any{"firstDegreeSize": 1234})
	f.reply("GET /v2/seniorities", 200, map[string]any{"elements": []map[string]any{{"$URN": "urn:li:seniority:5", "name": map[string]any{"localized": map[string]any{"en_US": "Manager"}}}}})
	res = liCall(t, s, "page_stats", `{"report":"followers"}`)
	if res.IsError || !strings.Contains(res.Text, "Followers: 1,234") || !strings.Contains(res.Text, "By seniority: Manager 70 · urn:li:seniority:3 42") {
		t.Fatalf("followers:\n%s", res.Text)
	}
	if q := f.last(t, "GET /rest/networkSizes/").Query; q != "edgeType=COMPANY_FOLLOWED_BY_MEMBER" {
		t.Fatalf("network size: %s", q)
	}
	f.reply("GET /rest/organizationalEntityShareStatistics", 200, map[string]any{"elements": []map[string]any{{"timeRange": map[string]any{"start": 1759276800000, "end": 1759363200000}, "totalShareStatistics": map[string]any{"impressionCount": 500, "clickCount": 20, "likeCount": 7, "engagement": 0.054}}}})
	res = liCall(t, s, "page_stats", `{"report":"posts","from":"2025-10-01","to":"2025-10-01"}`)
	q := f.last(t, "GET /rest/organizationalEntityShareStatistics").Query
	if res.IsError || q != "q=organizationalEntity&organizationalEntity=urn%3Ali%3Aorganization%3A111&timeIntervals=(timeRange:(start:1759276800000,end:1759363200000),timeGranularityType:DAY)" || !strings.Contains(res.Text, "| 2025-10-01 | 500 | 0 | 20 | 7 | 0 | 0 | 5.40% |") {
		t.Fatalf("share stats: %s\n%s", q, res.Text)
	}
	res = liCall(t, s, "post_stats", `{"posts":["urn:li:share:1","urn:li:ugcPost:2"]}`)
	q = f.last(t, "GET /rest/organizationalEntityShareStatistics").Query
	if res.IsError || !strings.HasSuffix(q, "&shares=List(urn%3Ali%3Ashare%3A1)&ugcPosts=List(urn%3Ali%3AugcPost%3A2)") {
		t.Fatalf("post stats: %s", q)
	}
	f.on("GET /rest/memberCreatorPostAnalytics", func(w http.ResponseWriter, r *http.Request) {
		liJSON(w, 200, map[string]any{"elements": []map[string]any{{"count": 321, "metricType": "IMPRESSION"}}})
	})
	res = liCall(t, s, "member_post_stats", `{"post":"urn:li:ugcPost:2","metrics":["IMPRESSION"],"from":"2026-05-04","to":"2026-05-05"}`)
	q = f.last(t, "GET /rest/memberCreatorPostAnalytics").Query
	if res.IsError || q != "q=entity&entity=(ugc:urn%3Ali%3AugcPost%3A2)&queryType=IMPRESSION&aggregation=TOTAL&dateRange=(start:(year:2026,month:5,day:4),end:(year:2026,month:5,day:6))" || !strings.Contains(res.Text, "| IMPRESSION | total | 321 |") {
		t.Fatalf("member stats: %s\n%s", q, res.Text)
	}
}

func TestLIAPIRequest(t *testing.T) {
	f := newLIFake(t)
	f.liMember("")
	f.reply("GET /rest/organizationalEntityFollowerStatistics", 200, map[string]any{"elements": []any{}})
	f.on("POST /rest/posts/urn%3Ali%3Ashare%3A1", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	s := openLI(t, f, Config{"organizationIds": "111"}, []byte("tok-good"))
	for _, bad := range []string{`{"path":"https://evil.example.com/rest/posts"}`, `{"path":"//evil.example.com/x"}`, `{"path":"/rest/../oauth/v2/accessToken"}`, `{"path":"/rest/posts","method":"PUT"}`, `{"path":"/rest/posts","method":"GET","body":{"a":1}}`} {
		if res := liCall(t, s, "api_request", bad); !res.IsError {
			t.Errorf("accepted %s", bad)
		}
	}
	res := liCall(t, s, "api_request", `{"path":"/rest/organizationalEntityFollowerStatistics","query":{"q":"organizationalEntity","organizationalEntity":"urn:li:organization:111"}}`)
	r := f.last(t, "GET /rest/organizationalEntityFollowerStatistics")
	if res.IsError || r.Query != "organizationalEntity=urn%3Ali%3Aorganization%3A111&q=organizationalEntity" || r.Header.Get("LinkedIn-Version") != liVersion || !strings.HasPrefix(res.Text, "200") {
		t.Fatalf("api_request: %s %s", res.Text, r.Query)
	}
	if res := liCall(t, s, "api_request", `{"path":"organizationalEntityFollowerStatistics?q=organizationalEntity&organizationalEntity=urn%3Ali%3Aorganization%3A999"}`); !res.IsError || !strings.Contains(res.Text, "999") {
		t.Fatalf("allow-list: %s", res.Text)
	}
	res = liCall(t, s, "api_request", `{"method":"POST","path":"/rest/posts/urn:li:share:1","body":{"patch":{"$set":{"commentary":"x"}}}}`)
	if r := f.last(t, "POST /rest/posts/"); res.IsError || r.Header.Get("X-RestLi-Method") != "PARTIAL_UPDATE" {
		t.Fatalf("patch: %s %v", res.Text, r.Header)
	}
}
