package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

var xTestCreds = oauth1Creds{ConsumerKey: "ck-test-key-123", ConsumerSecret: "cs-secret-456789", Token: "1234567890-tokentokentoken", TokenSecret: "ts-secret-abcdef"}

func xTestSecret() []byte {
	b, _ := json.Marshal(map[string]string{"apiKey": xTestCreds.ConsumerKey, "apiSecret": xTestCreds.ConsumerSecret, "accessToken": xTestCreds.Token, "accessTokenSecret": xTestCreds.TokenSecret})
	return b
}

// xFake is an X API (and Ads API) that checks every signature and records
// what it was asked.
type xFake struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []string          // "METHOD /path?query"
	bodies map[string]string // last body per "METHOD /path"
	routes map[string]http.HandlerFunc
	tokens int  // app-only tokens handed out
	quiet  bool // a bad signature is expected: answer 401 without failing
}

func newXFake(t *testing.T) *xFake {
	f := &xFake{t: t, bodies: map[string]string{}, routes: map[string]http.HandlerFunc{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *xFake) handle(route string, h http.HandlerFunc) { f.routes[route] = h }

func (f *xFake) json(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *xFake) serve(w http.ResponseWriter, r *http.Request) {
	route := r.Method + " " + r.URL.Path
	switch {
	case r.URL.Path == "/oauth2/token":
		if u, p, _ := r.BasicAuth(); u != xTestCreds.ConsumerKey || p != xTestCreds.ConsumerSecret {
			f.json(w, 403, map[string]any{"errors": []map[string]any{{"code": 99, "message": "Unable to verify your credentials"}}})
			return
		}
		f.mu.Lock()
		f.tokens++
		f.mu.Unlock()
		f.json(w, 200, map[string]string{"token_type": "bearer", "access_token": "AAAAapp-token"})
		return
	case strings.HasPrefix(r.URL.Path, "/files/"):
		if r.Header.Get("Authorization") != "" {
			f.t.Errorf("credentials sent to the file host")
		}
	case r.Header.Get("Authorization") == "Bearer AAAAapp-token":
	default:
		if err := oauth1Check(r, xTestCreds); err != nil {
			if !f.quiet {
				f.t.Errorf("%s: %v", route, err)
			}
			f.json(w, 401, map[string]any{"title": "Unauthorized", "type": "about:blank", "status": 401, "detail": "Unauthorized"})
			return
		}
	}
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	f.mu.Lock()
	call := route
	if r.URL.RawQuery != "" {
		call += "?" + r.URL.RawQuery
	}
	f.calls = append(f.calls, call)
	f.bodies[route] = string(body)
	h, ok := f.routes[route]
	f.mu.Unlock()
	if !ok {
		f.json(w, 404, map[string]any{"title": "Not Found Error", "detail": "no route " + route, "type": "https://api.x.com/2/problems/resource-not-found"})
		return
	}
	h(w, r)
}

func (f *xFake) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return ""
	}
	return f.calls[len(f.calls)-1]
}

func (f *xFake) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *xFake) body(route string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[route]
}

func xCall(t *testing.T, s Session, tool, args string) *Result {
	t.Helper()
	res, err := s.Call(context.Background(), tool, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res
}

func openX(t *testing.T, f *xFake, cfg Config) *xSession {
	t.Helper()
	c := xConnector{api: f.srv.URL}
	if cfg == nil {
		cfg, _ = c.Validate(Config{})
	}
	sess, err := c.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, cfg, xTestSecret())
	if err != nil {
		t.Fatal(err)
	}
	s := sess.(*xSession)
	s.sleep = func(context.Context, time.Duration) error { return nil }
	return s
}

func xTwoPosts(next string) map[string]any {
	return map[string]any{
		"data": []map[string]any{
			{"id": "11", "text": "first post", "author_id": "12", "created_at": "2026-10-01T12:00:00.000Z", "public_metrics": map[string]any{"like_count": 1500, "retweet_count": 3, "reply_count": 1, "quote_count": 0, "bookmark_count": 2, "impression_count": 12345}},
			{"id": "22", "text": "short", "note_tweet": map[string]any{"text": "the long version of the post"}, "author_id": "13", "referenced_tweets": []map[string]string{{"type": "replied_to", "id": "11"}}},
		},
		"includes": map[string]any{"users": []map[string]any{{"id": "12", "username": "jack", "name": "Jack"}, {"id": "13", "username": "ada", "name": "Ada"}}},
		"meta":     map[string]any{"result_count": 2, "next_token": next},
	}
}

func TestXSpecAndTools(t *testing.T) {
	c, ok := Get("x")
	if !ok {
		t.Fatal("x is not registered")
	}
	sp := c.Spec()
	if sp.SecretKind != "credentials" || len(sp.SecretParts) != 4 || sp.Docs != "/docs/connectors/x" {
		t.Fatalf("spec: %+v", sp)
	}
	for _, p := range sp.SecretParts {
		if p.Type != "password" || !strings.Contains(p.Hint+sp.SecretHint, "Keys and tokens") {
			t.Fatalf("secret part %s: %+v", p.Key, p)
		}
	}
	cfg, err := c.Validate(Config{"maxResults": 500, "readOnly": true})
	if err != nil || cfg["maxResults"] != 100 || cfg["readOnly"] != nil {
		t.Fatalf("validate: %v %v", cfg, err)
	}
	tools := c.Tools(cfg)
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
		var schema map[string]any
		if err := json.Unmarshal(tl.InputSchema, &schema); err != nil {
			t.Fatalf("%s schema: %v", tl.Name, err)
		}
		var ann map[string]any
		_ = json.Unmarshal(tl.Annotations, &ann)
		switch tl.Name {
		case "search_recent", "whoami", "post_metrics":
			if ann["readOnlyHint"] != true {
				t.Fatalf("%s should be read-only", tl.Name)
			}
		case "delete_post", "block", "delete_list", "api_request":
			if ann["destructiveHint"] != true || ann["readOnlyHint"] != false {
				t.Fatalf("%s should be destructive", tl.Name)
			}
		case "post", "send_dm", "like":
			if ann["readOnlyHint"] != false || ann["destructiveHint"] != false {
				t.Fatalf("%s annotations: %v", tl.Name, ann)
			}
		}
	}
	for _, n := range []string{"whoami", "get_user", "search_recent", "search_all", "get_post", "get_posts", "user_posts", "mentions", "home_timeline", "post_metrics", "liking_users", "reposted_by", "quote_posts", "followers", "following", "bookmarks", "lists", "list_posts", "list_members", "list_dm_events", "get_dm_conversation", "trends", "post", "thread", "delete_post", "like", "unlike", "repost", "unrepost", "bookmark", "remove_bookmark", "follow", "unfollow", "send_dm", "create_list", "add_list_member", "remove_list_member", "hide_reply", "api_request"} {
		if !names[n] {
			t.Errorf("missing tool %s", n)
		}
	}
	// Every tool is listed whatever the options: there is no read-only mode.
	if len(c.Tools(Config{"readOnly": true})) != len(tools) {
		t.Fatal("tools depend on readOnly")
	}
	for _, bad := range []string{``, `{}`, `{"apiKey":"a","apiSecret":"b","accessToken":"c"}`, `not json`} {
		if _, err := c.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, cfg, []byte(bad)); err == nil {
			t.Fatalf("secret %q accepted", bad)
		} else if strings.Contains(err.Error(), "\"a\"") {
			t.Fatalf("error echoes the secret: %v", err)
		}
	}
	if xTokenUser("1234567890-abc") != "1234567890" || xTokenUser("abc-def") != "" || xTokenUser("nodash") != "" {
		t.Fatal("token user")
	}
}

func TestXReads(t *testing.T) {
	f := newXFake(t)
	f.handle("GET /2/users/me", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "1234567890", "username": "exorails", "name": "Exorails", "description": "Hosted MCP gateway", "public_metrics": map[string]any{"followers_count": 1200, "following_count": 10, "tweet_count": 42}}})
	})
	f.handle("GET /2/users/by/username/jack", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "12", "username": "jack", "name": "Jack", "public_metrics": map[string]any{"followers_count": 6000000}}})
	})
	f.handle("GET /2/tweets/search/recent", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, xTwoPosts("tok2"))
	})
	f.handle("GET /2/users/12/tweets", func(w http.ResponseWriter, r *http.Request) { f.json(w, 200, xTwoPosts("")) })
	f.handle("GET /2/users/1234567890/mentions", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"meta": map[string]any{"result_count": 0}})
	})
	f.handle("GET /2/tweets", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Query().Get("tweet.fields"), "non_public_metrics") {
			f.json(w, 400, map[string]any{"title": "Invalid Request", "detail": "One or more parameters to your request was invalid.", "type": "https://api.x.com/2/problems/invalid-request"})
			return
		}
		f.json(w, 200, xTwoPosts(""))
	})
	f.handle("GET /2/tweets/11/liking_users", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id": "13", "username": "ada", "name": "Ada", "verified": true, "verified_type": "blue", "public_metrics": map[string]any{"followers_count": 10}}}})
	})
	f.handle("GET /2/users/1234567890/owned_lists", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id": "77", "name": "Founders", "member_count": 12, "private": false}}})
	})
	f.handle("GET /2/dm_conversations/with/12/dm_events", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id": "e1", "text": "hello", "event_type": "MessageCreate", "sender_id": "12", "dm_conversation_id": "12-1234567890", "created_at": "2026-10-02T08:00:00.000Z"}}, "includes": map[string]any{"users": []map[string]any{{"id": "12", "username": "jack", "name": "Jack"}}}})
	})
	f.handle("GET /2/trends/by/woeid/1", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{{"trend_name": "#MCP", "tweet_count": 5400}}})
	})
	s := openX(t, f, nil)
	ctx := context.Background()

	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Facts()["account"] != "@exorails" {
		t.Fatalf("facts: %v", s.Facts())
	}
	res := xCall(t, s, "whoami", `{}`)
	if res.IsError || !strings.Contains(res.Text, "@exorails (Exorails), id 1234567890") || !strings.Contains(res.Text, "1,200 followers") || !strings.Contains(res.Text, "Read from X: 1 account") {
		t.Fatalf("whoami:\n%s", res.Text)
	}

	res = xCall(t, s, "search_recent", `{"query":"from:jack \"mcp gateway\"","sort_order":"recency"}`)
	if res.IsError || !strings.Contains(res.Text, "post 11 · @jack (Jack) · 2026-10-01 12:00 UTC") || !strings.Contains(res.Text, "views 12,345 · likes 1,500 · reposts 3") ||
		!strings.Contains(res.Text, "the long version of the post") || !strings.Contains(res.Text, "reply to 11") ||
		!strings.Contains(res.Text, "Read from X: 2 posts and 2 accounts (billed") || !strings.Contains(res.Text, `pagination_token="tok2"`) {
		t.Fatalf("search:\n%s", res.Text)
	}
	// The default comes from the options (10) and the query is passed as is.
	if c := f.last(); !strings.Contains(c, "max_results=10") || !strings.Contains(c, "query=from%3Ajack%20%22mcp%20gateway%22") || !strings.Contains(c, "sort_order=recency") || !strings.Contains(c, "expansions=author_id") {
		t.Fatalf("search request: %s", c)
	}
	// Bounded: search takes 10 to 100, whatever is asked.
	xCall(t, s, "search_recent", `{"query":"x","max_results":5000,"pagination_token":"tok2"}`)
	if c := f.last(); !strings.Contains(c, "max_results=100") || !strings.Contains(c, "next_token=tok2") {
		t.Fatalf("bounded search: %s", c)
	}
	xCall(t, s, "search_recent", `{"query":"x","max_results":1}`)
	if c := f.last(); !strings.Contains(c, "max_results=10&") {
		t.Fatalf("search minimum: %s", c)
	}

	res = xCall(t, s, "user_posts", `{"username":"@jack","max_results":3,"exclude":["replies","retweets"]}`)
	if res.IsError || !strings.Contains(res.Text, "post 22") {
		t.Fatalf("user posts:\n%s", res.Text)
	}
	if c := f.last(); !strings.HasPrefix(c, "GET /2/users/12/tweets?") || !strings.Contains(c, "exclude=replies%2Cretweets") || !strings.Contains(c, "max_results=5") {
		t.Fatalf("user posts request: %s", c)
	}
	// The connected account's id comes from the access token: no lookup.
	before := f.count("GET /2/users/me")
	res = xCall(t, s, "mentions", `{}`)
	if res.IsError || !strings.Contains(res.Text, "No post.") || f.count("GET /2/users/me") != before {
		t.Fatalf("mentions: %s (%d me calls)", res.Text, f.count("GET /2/users/me")-before)
	}

	// Private metrics are only for one's own recent posts: the tool falls
	// back to the public ones and says so.
	res = xCall(t, s, "post_metrics", `{"post_ids":["https://x.com/jack/status/11","22"]}`)
	if res.IsError || !strings.Contains(res.Text, "Public metrics only") || !strings.Contains(res.Text, "post 11") {
		t.Fatalf("metrics:\n%s", res.Text)
	}
	if c := f.last(); !strings.Contains(c, "ids=11%2C22") {
		t.Fatalf("metrics ids: %s", c)
	}

	res = xCall(t, s, "liking_users", `{"post_id":"11"}`)
	if res.IsError || !strings.Contains(res.Text, "| 13 | @ada | Ada | 10 |") || !strings.Contains(res.Text, "blue") {
		t.Fatalf("liking users:\n%s", res.Text)
	}
	res = xCall(t, s, "lists", `{}`)
	if res.IsError || !strings.Contains(res.Text, "| 77 | Founders | 12 |") {
		t.Fatalf("lists:\n%s", res.Text)
	}
	res = xCall(t, s, "get_dm_conversation", `{"username":"jack"}`)
	if res.IsError || !strings.Contains(res.Text, "e1 · 2026-10-02 08:00 UTC · @jack (Jack) · conversation 12-1234567890") || !strings.Contains(res.Text, "hello") {
		t.Fatalf("dm:\n%s", res.Text)
	}
	// Trends by place need the app-only token, fetched with the API key
	// and secret once.
	res = xCall(t, s, "trends", `{"woeid":1}`)
	if res.IsError || !strings.Contains(res.Text, "| #MCP | 5,400 |") {
		t.Fatalf("trends:\n%s", res.Text)
	}
	xCall(t, s, "trends", `{"woeid":1}`)
	if f.tokens != 1 {
		t.Fatalf("app token asked %d times, want once", f.tokens)
	}

	if res := xCall(t, s, "get_post", `{"post_id":"not a post"}`); !res.IsError {
		t.Fatal("bad post id accepted")
	}
	if _, err := s.Call(ctx, "nope", nil); err != ErrUnknownTool {
		t.Fatalf("unknown tool: %v", err)
	}
}

func TestXWrites(t *testing.T) {
	f := newXFake(t)
	next := 1000
	f.handle("POST /2/tweets", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["text"] == "boom" {
			f.json(w, 503, map[string]any{"title": "Service Unavailable"})
			return
		}
		next++
		f.json(w, 201, map[string]any{"data": map[string]any{"id": strconv.Itoa(next), "text": body["text"]}})
	})
	f.handle("DELETE /2/tweets/1001", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"deleted": true}})
	})
	f.handle("POST /2/users/1234567890/likes", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"liked": true}})
	})
	f.handle("DELETE /2/users/1234567890/retweets/11", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"retweeted": false}})
	})
	f.handle("GET /2/users/by/username/jack", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "12", "username": "jack", "name": "Jack"}})
	})
	f.handle("POST /2/users/1234567890/following", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"following": false, "pending_follow": true}})
	})
	f.handle("POST /2/dm_conversations/with/12/messages", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 403, map[string]any{"title": "Forbidden", "type": "https://api.twitter.com/2/problems/oauth1-permissions", "status": 403, "detail": "Your client app is not configured with the appropriate oauth1 app permissions for this endpoint."})
	})
	f.handle("POST /2/dm_conversations/c1/messages", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 201, map[string]any{"data": map[string]any{"dm_conversation_id": "c1", "dm_event_id": "ev9"}})
	})
	f.handle("POST /2/lists", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 201, map[string]any{"data": map[string]any{"id": "88", "name": "Clients"}})
	})
	f.handle("POST /2/lists/88/members", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"is_member": true}})
	})
	f.handle("PUT /2/tweets/11/hidden", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"hidden": true}})
	})
	s := openX(t, f, nil)

	res := xCall(t, s, "post", `{"text":"Hello from Exorails","reply_to":"https://x.com/jack/status/11?s=20","quote":"22","reply_settings":"following"}`)
	if res.IsError || !strings.Contains(res.Text, "Posted 1001: https://x.com/i/status/1001") {
		t.Fatalf("post: %+v", res)
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(f.body("POST /2/tweets")), &body)
	if body["text"] != "Hello from Exorails" || body["quote_tweet_id"] != "22" || body["reply_settings"] != "following" || body["reply"].(map[string]any)["in_reply_to_tweet_id"] != "11" {
		t.Fatalf("post body: %v", body)
	}
	res = xCall(t, s, "post", `{"text":"Pick one","poll":{"options":["A","B","C"],"duration_minutes":60}}`)
	if res.IsError || !strings.Contains(f.body("POST /2/tweets"), `"poll":{"duration_minutes":60,"options":["A","B","C"]}`) {
		t.Fatalf("poll: %+v %s", res, f.body("POST /2/tweets"))
	}
	if res := xCall(t, s, "post", `{"text":"x","poll":{"options":["only one"]}}`); !res.IsError {
		t.Fatal("one-option poll accepted")
	}

	res = xCall(t, s, "thread", `{"texts":["1/3 start","2/3 middle","3/3 end"]}`)
	if res.IsError || !strings.Contains(res.Text, "Posted a thread of 3: 1003, 1004, 1005") {
		t.Fatalf("thread: %+v", res)
	}
	if b := f.body("POST /2/tweets"); !strings.Contains(b, `"in_reply_to_tweet_id":"1004"`) || !strings.Contains(b, "3/3 end") {
		t.Fatalf("thread chaining: %s", b)
	}
	// A failure mid-thread stops it, says what was posted, and is not retried.
	posts := f.count("POST /2/tweets")
	res = xCall(t, s, "thread", `{"texts":["ok first","boom","never"]}`)
	if !res.IsError || !strings.Contains(res.Text, "Posted 1 of 3 (1006), then post 2 failed") || !strings.Contains(res.Text, "reply_to=1006") {
		t.Fatalf("broken thread: %+v", res)
	}
	if n := f.count("POST /2/tweets") - posts; n != 2 {
		t.Fatalf("thread sent %d posts, want 2 (no retry)", n)
	}
	posts = f.count("POST /2/tweets")
	if res := xCall(t, s, "post", `{"text":"boom"}`); !res.IsError || !strings.Contains(res.Text, "not answering properly right now (503)") {
		t.Fatalf("503: %+v", res)
	}
	if n := f.count("POST /2/tweets") - posts; n != 1 {
		t.Fatalf("a failed post was sent %d times", n)
	}

	if res := xCall(t, s, "delete_post", `{"post_id":"1001"}`); res.IsError || res.Text != "Deleted post 1001." {
		t.Fatalf("delete: %+v", res)
	}
	if res := xCall(t, s, "like", `{"post_id":"11"}`); res.IsError || f.body("POST /2/users/1234567890/likes") != `{"tweet_id":"11"}` {
		t.Fatalf("like: %+v %s", res, f.body("POST /2/users/1234567890/likes"))
	}
	if res := xCall(t, s, "unrepost", `{"post_id":"11"}`); res.IsError || !strings.Contains(res.Text, "Undid the repost of post 11") {
		t.Fatalf("unrepost: %+v", res)
	}
	res = xCall(t, s, "follow", `{"username":"@jack"}`)
	if res.IsError || !strings.Contains(res.Text, "@jack is protected: a follow request was sent.") || f.body("POST /2/users/1234567890/following") != `{"target_user_id":"12"}` {
		t.Fatalf("follow: %+v", res)
	}
	// A DM refused for the app's permissions says which permission and
	// what to regenerate.
	res = xCall(t, s, "send_dm", `{"username":"jack","text":"hi"}`)
	if !res.IsError || !strings.Contains(res.Text, `"Read and write and Direct message"`) || !strings.Contains(res.Text, "regenerate the access token") {
		t.Fatalf("dm 403: %+v", res)
	}
	if res := xCall(t, s, "send_dm", `{"conversation_id":"c1","text":"hi"}`); res.IsError || !strings.Contains(res.Text, "message ev9 in conversation c1") {
		t.Fatalf("dm: %+v", res)
	}
	if res := xCall(t, s, "create_list", `{"name":"Clients","private":true}`); res.IsError || !strings.Contains(res.Text, "id 88") || f.body("POST /2/lists") != `{"name":"Clients","private":true}` {
		t.Fatalf("create list: %+v %s", res, f.body("POST /2/lists"))
	}
	if res := xCall(t, s, "add_list_member", `{"list_id":"88","user_id":"12"}`); res.IsError {
		t.Fatalf("add member: %+v", res)
	}
	if res := xCall(t, s, "hide_reply", `{"post_id":"11"}`); res.IsError || f.body("PUT /2/tweets/11/hidden") != `{"hidden":true}` {
		t.Fatalf("hide: %+v", res)
	}
}

func TestXMediaUpload(t *testing.T) {
	f := newXFake(t)
	// The media host: a 9 MB MP4 with its size announced, and a PNG
	// streamed without one.
	video := append([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), bytes.Repeat([]byte{7}, 9<<20)...)
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 3000)...)
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("credentials sent to the media host")
		}
		switch r.URL.Path {
		case "/clip.mp4":
			w.Header().Set("Content-Length", strconv.Itoa(len(video)))
			_, _ = w.Write(video)
		case "/photo.png":
			w.(http.Flusher).Flush()
			_, _ = w.Write(png)
		case "/page.html":
			_, _ = w.Write([]byte("<html><body>not media</body></html>"))
		}
	}))
	defer media.Close()
	var segments []int
	var appended int
	statusCalls := 0
	f.handle("POST /2/media/upload/initialize", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		id := "501"
		if in["media_type"] == "image/png" {
			id = "502"
		}
		f.json(w, 200, map[string]any{"data": map[string]any{"id": id, "media_key": "7_" + id, "expires_after_secs": 86400}})
	})
	for _, id := range []string{"501", "502"} {
		f.handle("POST /2/media/upload/"+id+"/append", func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Errorf("append: %v", err)
			}
			seg, _ := strconv.Atoi(r.FormValue("segment_index"))
			segments = append(segments, seg)
			file, _, err := r.FormFile("media")
			if err != nil {
				t.Errorf("append media: %v", err)
				return
			}
			n, _ := io.Copy(io.Discard, file)
			appended += int(n)
			w.WriteHeader(204)
		})
	}
	f.handle("POST /2/media/upload/501/finalize", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "501", "processing_info": map[string]any{"state": "pending", "check_after_secs": 1}}})
	})
	f.handle("POST /2/media/upload/502/finalize", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "502"}})
	})
	f.handle("GET /2/media/upload", func(w http.ResponseWriter, r *http.Request) {
		statusCalls++
		state := "in_progress"
		if statusCalls > 1 {
			state = "succeeded"
		}
		f.json(w, 200, map[string]any{"data": map[string]any{"id": r.URL.Query().Get("media_id"), "processing_info": map[string]any{"state": state, "check_after_secs": 2}}})
	})
	f.handle("POST /2/media/metadata", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"associated_metadata": true}})
	})
	f.handle("POST /2/tweets", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 201, map[string]any{"data": map[string]any{"id": "2001"}})
	})
	s := openX(t, f, nil)

	res := xCall(t, s, "post", fmt.Sprintf(`{"text":"Launch video","media_urls":[%q]}`, media.URL+"/clip.mp4"))
	if res.IsError || !strings.Contains(res.Text, "Posted 2001") {
		t.Fatalf("video post: %+v", res)
	}
	if fmt.Sprint(segments) != "[0 1 2]" || appended != len(video) || statusCalls != 2 {
		t.Fatalf("chunks %v, %d bytes of %d, %d status calls", segments, appended, len(video), statusCalls)
	}
	var init map[string]any
	_ = json.Unmarshal([]byte(f.body("POST /2/media/upload/initialize")), &init)
	if init["media_type"] != "video/mp4" || init["media_category"] != "tweet_video" || init["total_bytes"] != float64(len(video)) {
		t.Fatalf("init: %v", init)
	}
	if c := f.calls; !xContains(c, "GET /2/media/upload?command=STATUS&media_id=501") {
		t.Fatalf("status call missing: %v", c)
	}
	if b := f.body("POST /2/tweets"); b != `{"media":{"media_ids":["501"]},"text":"Launch video"}` {
		t.Fatalf("post with media: %s", b)
	}

	segments = nil
	res = xCall(t, s, "send_dm", fmt.Sprintf(`{"conversation_id":"c1","text":"see","media_url":%q}`, media.URL+"/photo.png"))
	_ = res // the DM route is not served: what matters is the upload before it
	_ = json.Unmarshal([]byte(f.body("POST /2/media/upload/initialize")), &init)
	if init["media_type"] != "image/png" || init["media_category"] != "dm_image" || init["total_bytes"] != float64(len(png)) || fmt.Sprint(segments) != "[0]" {
		t.Fatalf("dm image init: %v %v", init, segments)
	}

	posts := f.count("POST /2/tweets")
	res = xCall(t, s, "post", fmt.Sprintf(`{"text":"x","media_urls":[%q]}`, media.URL+"/page.html"))
	if !res.IsError || !strings.Contains(res.Text, "nothing was posted") || !strings.Contains(res.Text, "unsupported media type") || f.count("POST /2/tweets") != posts {
		t.Fatalf("html as media: %+v", res)
	}
	// The media link goes through the dialer: the strict guard refuses a
	// private address.
	s.g = &netguard.Guard{}
	res = xCall(t, s, "post", `{"text":"x","media_urls":["https://127.0.0.1/a.png"]}`)
	if !res.IsError || !strings.Contains(res.Text, "refused") {
		t.Fatalf("private media link: %+v", res)
	}
}

func TestXErrors(t *testing.T) {
	f := newXFake(t)
	reset := time.Now().Add(7 * time.Minute).Unix()
	f.handle("GET /2/tweets/search/recent", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("query") {
		case "credits":
			f.json(w, 402, map[string]any{"title": "CreditsDepleted", "detail": "Your enrolled account [123] does not have any credits to fulfill this request.", "type": "https://api.twitter.com/2/problems/credits"})
		case "limit":
			w.Header().Set("x-rate-limit-reset", strconv.FormatInt(reset, 10))
			f.json(w, 429, map[string]any{"title": "Too Many Requests", "detail": "Too Many Requests", "type": "about:blank", "status": 429})
		case "capped":
			f.json(w, 429, map[string]any{"title": "UsageCapExceeded", "detail": "Usage cap exceeded: Monthly product cap", "type": "https://api.twitter.com/2/problems/usage-capped"})
		case "enrolled":
			f.json(w, 403, map[string]any{"title": "Client Forbidden", "detail": "When authenticating requests to the Twitter API v2 endpoints, you must use keys and tokens from a Twitter developer App that is attached to a Project. You can create a project via the developer portal https://developer.x.com/en/portal", "reason": "client-not-enrolled", "type": "https://api.twitter.com/2/problems/client-forbidden", "required_enrollment": "Appropriate Level of API Access"})
		default:
			f.json(w, 400, map[string]any{"errors": []map[string]any{{"parameters": map[string]any{"query": []string{"("}}, "message": "There were errors processing your request: Unbalanced parenthesis (at position 1)"}}, "title": "Invalid Request", "detail": "One or more parameters to your request was invalid.", "type": "https://api.twitter.com/2/problems/invalid-request"})
		}
	})
	f.handle("POST /2/tweets", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 403, map[string]any{"detail": "You are not permitted to perform this action.", "type": "about:blank", "title": "Forbidden", "status": 403})
	})
	s := openX(t, f, nil)
	ctx := context.Background()

	for q, want := range map[string]string{
		"credits":  "no credits left. Buy credits in the X developer console (console.x.com → Billing → Credits)",
		"limit":    "rate limit for this endpoint is used up; it resets at " + time.Unix(reset, 0).UTC().Format("15:04") + " UTC (in 7 minutes)",
		"capped":   "usage cap or its spending limit",
		"enrolled": "not part of the X developer account's access (it needs: Appropriate Level of API Access)",
		"(":        "X rejected the request. X said: One or more parameters to your request was invalid.; There were errors processing your request: Unbalanced parenthesis",
	} {
		res := xCall(t, s, "search_recent", fmt.Sprintf(`{"query":%q}`, q))
		if !res.IsError || !strings.Contains(res.Text, want) {
			t.Errorf("%s:\n%s\nwant %q", q, res.Text, want)
		}
		if strings.Contains(res.Text, "https://developer.x.com") || strings.Contains(res.Text, "ck-test-key") {
			t.Errorf("%s leaks a URL or a key: %s", q, res.Text)
		}
	}
	res := xCall(t, s, "post", `{"text":"hi"}`)
	if !res.IsError || !strings.Contains(res.Text, `If the app's permissions are Read only, that is why`) || !strings.Contains(res.Text, `"Read and write"`) {
		t.Fatalf("write 403: %s", res.Text)
	}

	// Wrong keys: a 401 says to regenerate them, and Ping reports an
	// authentication failure the gateway marks needs_auth.
	bad := xTestCreds
	bad.TokenSecret = "wrong-secret-000"
	b, _ := json.Marshal(map[string]string{"apiKey": bad.ConsumerKey, "apiSecret": bad.ConsumerSecret, "accessToken": bad.Token, "accessTokenSecret": bad.TokenSecret})
	sess, err := xConnector{api: f.srv.URL}.Open(ctx, &netguard.Guard{AllowPrivate: true}, Config{}, b)
	if err != nil {
		t.Fatal(err)
	}
	f.quiet = true // the bad signature is the point here
	err = sess.Ping(ctx)
	if !IsKind(err, ErrKindAuth) || !strings.Contains(err.Error(), "authentication failed (401): X refused the keys") || !strings.Contains(err.Error(), "Keys and tokens") || strings.Contains(err.Error(), "wrong-secret") {
		t.Fatalf("401: %v", err)
	}
	f.quiet = false
	if pe := xFail(429, []byte(`{}`), http.Header{"X-Rate-Limit-Reset": {strconv.FormatInt(time.Now().Add(90*time.Second).Unix(), 10)}}, "", func(s string) string { return s }); !IsRateLimited(pe) || pe.RetryAfter < time.Minute {
		t.Fatalf("429 kind: %+v", pe)
	}
}

func TestXAPIRequest(t *testing.T) {
	f := newXFake(t)
	f.handle("GET /2/spaces/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-rate-limit-remaining", "299")
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id": "1sp", "state": "live"}}})
	})
	f.handle("POST /2/tweets", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 201, map[string]any{"data": map[string]any{"id": "3001"}})
	})
	f.handle("GET /2/tweets/counts/recent", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer AAAAapp-token" {
			t.Errorf("counts without the app token")
		}
		f.json(w, 200, map[string]any{"data": []map[string]any{}, "meta": map[string]any{"total_tweet_count": 0}})
	})
	s := openX(t, f, nil)

	res := xCall(t, s, "api_request", `{"method":"GET","path":"/2/spaces/search","query":{"query":"ai agents","state":"live","space.fields":["title","host_ids"]}}`)
	if res.IsError || !strings.Contains(res.Text, "HTTP 200 · rate limit remaining 299") || !strings.Contains(res.Text, `"1sp"`) {
		t.Fatalf("get: %+v", res)
	}
	if c := f.last(); !strings.Contains(c, "query=ai%20agents") || !strings.Contains(c, "space.fields=title%2Chost_ids") {
		t.Fatalf("query: %s", c)
	}
	res = xCall(t, s, "api_request", `{"method":"POST","path":"/2/tweets","body":{"text":"raw","made_with_ai":true}}`)
	if res.IsError || f.body("POST /2/tweets") != `{"made_with_ai":true,"text":"raw"}` {
		t.Fatalf("post: %+v %s", res, f.body("POST /2/tweets"))
	}
	if res := xCall(t, s, "api_request", `{"method":"GET","path":"/2/tweets/counts/recent","query":{"query":"mcp"},"auth":"app"}`); res.IsError {
		t.Fatalf("app auth: %+v", res)
	}
	calls := len(f.calls)
	for _, bad := range []string{
		`{"method":"GET","path":"https://evil.example/2/users/me"}`,
		`{"method":"GET","path":"//evil.example/2/users/me"}`,
		`{"method":"GET","path":"/2/../oauth2/token"}`,
		`{"method":"GET","path":"/2/users/me?x=1"}`,
		`{"method":"GET","path":"/oauth2/token"}`,
		`{"method":"PATCH","path":"/2/users/me"}`,
		`{"method":"GET","path":"/2/users/me","body":{"a":1}}`,
	} {
		if res := xCall(t, s, "api_request", bad); !res.IsError {
			t.Errorf("accepted: %s", bad)
		}
	}
	if len(f.calls) != calls {
		t.Fatalf("a refused request went out: %v", f.calls[calls:])
	}
}
