package connectors

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fbRoutes are the Page calls of the tests. Each answers only to its
// Page's own token.
func fbRoutes(f *metaFake) {
	asPage := func(page string, h func(metaSeen) metaReply) func(metaSeen) metaReply {
		return func(r metaSeen) metaReply {
			if r.token() != page {
				return metaGraphErr(400, 190, 0, "a Page access token is required for this call")
			}
			return h(r)
		}
	}
	ok := func(v any) func(metaSeen) metaReply { return func(metaSeen) metaReply { return metaOK(v) } }
	p1 := func(h func(metaSeen) metaReply) func(metaSeen) metaReply { return asPage(metaTestPage1, h) }
	f.on("POST", "/111/feed", p1(ok(map[string]string{"id": "111_501"})))
	f.on("POST", "/111/photos", p1(func(r metaSeen) metaReply {
		if r.Form.Get("published") == "false" && r.Form.Get("scheduled_publish_time") == "" {
			u := r.Form.Get("url")
			return metaOK(map[string]string{"id": "ph" + u[len(u)-1:]})
		}
		return metaOK(map[string]string{"id": "ph9", "post_id": "111_502"})
	}))
	f.on("POST", "/111/videos", p1(ok(map[string]string{"id": "vid1"})))
	for _, id := range []string{"/111_501", "/111_502"} {
		f.on("GET", id, p1(func(r metaSeen) metaReply {
			id := strings.TrimPrefix(r.Path, "/")
			return metaOK(map[string]any{"id": id, "permalink_url": "https://www.facebook.com/" + id, "message": "Fresh bread"})
		}))
	}
	f.on("POST", "/111_501", p1(ok(map[string]bool{"success": true})))
	f.on("DELETE", "/111_501", p1(ok(map[string]bool{"success": true})))
	f.on("GET", "/111/posts", p1(ok(map[string]any{"data": []map[string]any{{"id": "111_501", "created_time": "2026-10-01T09:00:00+0000", "message": "Fresh bread", "from": map[string]string{"name": "Acme Bakery", "id": "111"}, "reactions": map[string]any{"summary": map[string]int{"total_count": 12}}, "comments": map[string]any{"summary": map[string]int{"total_count": 3}}, "shares": map[string]int{"count": 2}, "permalink_url": "https://www.facebook.com/111_501", "status_type": "added_photos"}}, "paging": map[string]any{"cursors": map[string]string{"after": "CUR2"}, "next": "https://graph.facebook.com/next"}})))
	f.on("GET", "/111_501/comments", p1(ok(map[string]any{"data": []map[string]any{{"id": "501_9", "created_time": "2026-10-01T10:00:00+0000", "from": map[string]string{"name": "Ada", "id": "77"}, "message": "Yum", "like_count": 1, "comment_count": 0, "is_hidden": false}}, "summary": map[string]any{"total_count": 1, "order": "chronological"}})))
	f.on("POST", "/111_501/comments", p1(ok(map[string]string{"id": "501_10"})))
	f.on("POST", "/501_9/comments", p1(ok(map[string]string{"id": "501_11"})))
	f.on("POST", "/501_9", p1(ok(map[string]bool{"success": true})))
	f.on("DELETE", "/501_9", p1(ok(map[string]bool{"success": true})))
	f.on("POST", "/111_501/likes", p1(ok(map[string]bool{"success": true})))
	f.on("GET", "/111_501/insights", p1(func(metaSeen) metaReply {
		return metaGraphErr(403, 10, 0, "(#10) Application does not have permission for this action")
	}))
	f.on("GET", "/111/insights", p1(ok(map[string]any{"data": []map[string]any{{"name": "page_media_view", "period": "day", "values": []map[string]any{{"value": 340, "end_time": "2026-10-02T07:00:00+0000"}}}}})))
	f.on("GET", "/111/conversations", p1(ok(map[string]any{"data": []map[string]any{{"id": "t_1", "updated_time": "2026-10-02T08:00:00+0000", "snippet": "Are you open on Sunday?", "message_count": 2, "unread_count": 1, "participants": map[string]any{"data": []map[string]string{{"name": "Ada", "id": "psid-77"}, {"name": "Acme Bakery", "id": "111"}}}}}})))
	f.on("GET", "/t_1", p1(ok(map[string]any{"id": "t_1", "messages": map[string]any{"data": []map[string]any{{"id": "m_1", "created_time": "2026-10-02T08:00:00+0000", "from": map[string]string{"name": "Ada", "id": "psid-77"}, "message": "Are you open on Sunday?"}}}})))
	f.on("POST", "/111/messages", p1(ok(map[string]string{"recipient_id": "psid-77", "message_id": "m_2"})))
	f.on("GET", "/111/ratings", p1(ok(map[string]any{"data": []map[string]any{{"created_time": "2026-09-01T00:00:00+0000", "recommendation_type": "positive", "review_text": "Best croissants"}}})))
	f.on("GET", "/111", p1(ok(map[string]any{"id": "111", "name": "Acme Bakery", "about": "Bread since 1990"})))
	f.on("POST", "/111", p1(ok(map[string]bool{"success": true})))
	f.on("GET", "/222", asPage(metaTestPage2, ok(map[string]any{"id": "222", "name": "Acme Catering"})))
}

func openFacebook(t *testing.T, cfg Config) (*metaFake, Session) {
	t.Helper()
	f, srv := newMetaFake(t, metaTestSecret)
	metaBasics(f)
	fbRoutes(f)
	c, ok := Get("facebook")
	if !ok {
		t.Fatal("facebook is not registered")
	}
	cfg, err := c.Validate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := facebookConnector{base: srv.URL}.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, cfg, metaSecretJSON(true))
	if err != nil {
		t.Fatal(err)
	}
	return f, s
}

func TestFacebookSpec(t *testing.T) {
	c, _ := Get("facebook")
	sp := c.Spec()
	if sp.SecretKind != "credentials" || len(sp.SecretParts) != 2 || sp.SecretParts[0].Key != "accessToken" || sp.SecretParts[1].Key != "appSecret" || sp.Docs != "/docs/connectors/meta#facebook" {
		t.Fatalf("spec: %+v", sp)
	}
	// Every tool, reads and writes, whatever the options; no read-only mode.
	tools := c.Tools(Config{"readOnly": true})
	ann := map[string]string{}
	for _, tl := range tools {
		ann[tl.Name] = string(tl.Annotations)
	}
	for name, want := range map[string]string{
		"list_posts":   `"readOnlyHint":true`,
		"publish_post": `"readOnlyHint":false`,
		"delete_post":  `"destructiveHint":true`,
		"hide_comment": `"destructiveHint":false`,
		"send_message": `"readOnlyHint":false`,
		"api_request":  `"destructiveHint":true`,
	} {
		if !strings.Contains(ann[name], want) {
			t.Errorf("%s: %s, want %s", name, ann[name], want)
		}
	}
	if _, err := c.Validate(Config{"pageIds": "111\n222", "defaultPageId": "333"}); err == nil {
		t.Fatal("a default Page outside the allowed ones must be refused")
	}
	cfg, err := c.Validate(Config{"pageIds": "111, 111\n222", "defaultPageId": "222", "readOnly": false, "facts": "x"})
	if err != nil || len(cfg["pageIds"].([]string)) != 2 || cfg["defaultPageId"] != "222" || cfg["readOnly"] != nil {
		t.Fatalf("validate: %v %v", cfg, err)
	}
}

func TestFacebookConnector(t *testing.T) {
	f, s := openFacebook(t, Config{"defaultPageId": "111"})
	ctx := context.Background()
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	facts := s.Facts()
	if facts["account"] != "Exorails Bot" || facts["tokenType"] != "SYSTEM_USER" || facts["tokenExpires"] != "never" || facts["app"] != "Exorails Social" {
		t.Fatalf("facts: %v", facts)
	}
	if missing, _ := facts["missingPermissions"].([]string); !strings.Contains(strings.Join(missing, ","), "pages_messaging") || strings.Contains(strings.Join(missing, ","), "pages_manage_posts") {
		t.Fatalf("missing permissions: %v", facts["missingPermissions"])
	}
	// Facts are stored in the config: JSON, without any token.
	fb, _ := json.Marshal(facts)
	if !strings.Contains(string(fb), `"pages":[{"id":"111","name":"Acme Bakery"},{"id":"222","name":"Acme Catering"}]`) {
		t.Fatalf("pages in the facts: %s", fb)
	}
	noTokens(t, "facts", string(fb))

	var outputs []string
	run := func(tool, args string) *Result {
		t.Helper()
		r := callMeta(t, s, tool, args)
		outputs = append(outputs, r.Text)
		return r
	}

	if r := run("whoami", `{}`); r.IsError || !strings.Contains(r.Text, "Exorails Bot") || !strings.Contains(r.Text, "Acme Catering") {
		t.Fatalf("whoami: %s", r.Text)
	}
	if r := run("list_pages", `{}`); r.IsError || !strings.Contains(r.Text, "Acme Bakery") || !strings.Contains(r.Text, "@acme.bakery") {
		t.Fatalf("list_pages: %s", r.Text)
	}
	// The default Page, with its own token.
	f.reset()
	if r := run("list_posts", `{"limit":5}`); r.IsError || !strings.Contains(r.Text, "Fresh bread") || !strings.Contains(r.Text, "| 12 |") || !strings.Contains(r.Text, `after="CUR2"`) {
		t.Fatalf("list_posts: %s", r.Text)
	}
	for _, req := range f.all() {
		if req.Path == "/111/posts" && (req.token() != metaTestPage1 || req.Query.Get("limit") != "5") {
			t.Fatalf("list_posts request: %+v", req)
		}
	}
	// A post id names its Page: 222's token would be refused for 111_501.
	if r := run("list_comments", `{"objectId":"111_501"}`); r.IsError || !strings.Contains(r.Text, "Yum") || !strings.Contains(r.Text, "total_count") {
		t.Fatalf("list_comments: %s", r.Text)
	}
	if r := run("list_comments", `{"objectId":"111_501","pageId":"222"}`); !r.IsError || !strings.Contains(r.Text, "belongs to the Page 111") {
		t.Fatalf("a post of another Page: %s", r.Text)
	}
	if r := run("page_insights", `{"since":"2026-10-01","until":"2026-10-02"}`); r.IsError || !strings.Contains(r.Text, "page_media_view") || !strings.Contains(r.Text, "340") {
		t.Fatalf("page_insights: %s", r.Text)
	}
	// Meta names no permission: the tool's own is named.
	if r := run("post_insights", `{"postId":"111_501"}`); !r.IsError || !strings.Contains(r.Text, "permission read_insights") {
		t.Fatalf("post_insights refused: %s", r.Text)
	}
	if r := run("list_conversations", `{}`); r.IsError || !strings.Contains(r.Text, "Ada (psid-77)") || strings.Contains(r.Text, "Acme Bakery (111)") {
		t.Fatalf("list_conversations: %s", r.Text)
	}
	if r := run("get_conversation", `{"conversationId":"t_1"}`); r.IsError || !strings.Contains(r.Text, `recipientId="psid-77"`) {
		t.Fatalf("get_conversation: %s", r.Text)
	}
	if r := run("list_ratings", `{}`); r.IsError || !strings.Contains(r.Text, "Best croissants") {
		t.Fatalf("list_ratings: %s", r.Text)
	}

	// Writes, each once, with the Page token.
	f.reset()
	if r := run("publish_post", `{"message":"New sourdough","link":"https://acme.example/bread"}`); r.IsError || !strings.Contains(r.Text, "111_501") || !strings.Contains(r.Text, "https://www.facebook.com/111_501") {
		t.Fatalf("publish text: %s", r.Text)
	}
	w := f.writes()
	if len(w) != 1 || w[0].Path != "/111/feed" || w[0].token() != metaTestPage1 || w[0].Form.Get("message") != "New sourdough" || w[0].Form.Get("link") != "https://acme.example/bread" || w[0].Form.Get("published") != "true" {
		t.Fatalf("publish text request: %+v", w)
	}

	f.reset()
	if r := run("publish_post", `{"message":"Two loaves","photoUrls":["https://cdn.example/a1","https://cdn.example/a2"]}`); r.IsError {
		t.Fatalf("publish photos: %s", r.Text)
	}
	w = f.writes()
	if len(w) != 3 || w[0].Path != "/111/photos" || w[0].Form.Get("published") != "false" || w[1].Form.Get("url") != "https://cdn.example/a2" || w[2].Path != "/111/feed" || w[2].Form.Get("attached_media[0]") != `{"media_fbid":"ph1"}` || w[2].Form.Get("attached_media[1]") != `{"media_fbid":"ph2"}` || w[2].Form.Get("message") != "Two loaves" {
		t.Fatalf("publish photos requests: %+v", w)
	}

	f.reset()
	when := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	if r := run("publish_post", `{"message":"Soon","photoUrls":["https://cdn.example/p"],"scheduledTime":"`+when.Format(time.RFC3339)+`"}`); r.IsError || !strings.Contains(r.Text, "scheduled for") {
		t.Fatalf("publish scheduled photo: %s", r.Text)
	}
	w = f.writes()
	if len(w) != 1 || w[0].Form.Get("caption") != "Soon" || w[0].Form.Get("published") != "false" || w[0].Form.Get("scheduled_publish_time") != strconv.FormatInt(when.Unix(), 10) {
		t.Fatalf("scheduled photo request: %+v", w)
	}
	if r := run("publish_post", `{"message":"Too soon","scheduledTime":"`+time.Now().Add(time.Minute).UTC().Format(time.RFC3339)+`"}`); !r.IsError {
		t.Fatalf("a schedule under 10 minutes must be refused: %s", r.Text)
	}
	if r := run("publish_post", `{"photoUrls":["http://cdn.example/p"]}`); !r.IsError {
		t.Fatalf("http media must be refused: %s", r.Text)
	}

	f.reset()
	if r := run("publish_post", `{"message":"Behind the scenes","videoUrl":"https://cdn.example/v.mp4","title":"Our oven"}`); r.IsError || !strings.Contains(r.Text, "vid1") {
		t.Fatalf("publish video: %s", r.Text)
	}
	if w = f.writes(); len(w) != 1 || w[0].Path != "/111/videos" || w[0].Form.Get("file_url") != "https://cdn.example/v.mp4" || w[0].Form.Get("description") != "Behind the scenes" || w[0].Form.Get("title") != "Our oven" {
		t.Fatalf("video request: %+v", w)
	}

	f.reset()
	for _, c := range []struct{ tool, args, path, method, field, value string }{
		{"edit_post", `{"postId":"111_501","message":"Fixed"}`, "/111_501", "POST", "message", "Fixed"},
		{"delete_post", `{"postId":"111_501"}`, "/111_501", "DELETE", "", ""},
		{"comment", `{"postId":"111_501","message":"Thanks!"}`, "/111_501/comments", "POST", "message", "Thanks!"},
		{"reply_comment", `{"commentId":"501_9","message":"Glad you liked it"}`, "/501_9/comments", "POST", "message", "Glad you liked it"},
		{"hide_comment", `{"commentId":"501_9"}`, "/501_9", "POST", "is_hidden", "true"},
		{"hide_comment", `{"commentId":"501_9","hidden":false}`, "/501_9", "POST", "is_hidden", "false"},
		{"delete_comment", `{"commentId":"501_9"}`, "/501_9", "DELETE", "", ""},
		{"like", `{"objectId":"111_501"}`, "/111_501/likes", "POST", "", ""},
		{"send_message", `{"recipientId":"psid-77","text":"Yes, 8 to 13"}`, "/111/messages", "POST", "messaging_type", "RESPONSE"},
		{"update_page", `{"about":"Bread and pastries","emails":["hello@acme.example"]}`, "/111", "POST", "emails", `["hello@acme.example"]`},
	} {
		f.reset()
		r := run(c.tool, c.args)
		w := f.writes()
		if r.IsError || len(w) != 1 || w[0].Path != c.path || w[0].Method != c.method || w[0].token() != metaTestPage1 || (c.field != "" && w[0].Form.Get(c.field) != c.value) {
			t.Fatalf("%s %s: %s / %+v", c.tool, c.args, r.Text, w)
		}
		if c.tool == "send_message" && (w[0].Form.Get("recipient") != `{"id":"psid-77"}` || w[0].Form.Get("message") != `{"text":"Yes, 8 to 13"}`) {
			t.Fatalf("send_message form: %v", w[0].Form)
		}
	}
	f.reset()
	if r := run("send_message", `{"recipientId":"psid-77","text":"A human here","humanAgent":true}`); r.IsError {
		t.Fatal(r.Text)
	}
	if w := f.writes(); w[0].Form.Get("messaging_type") != "MESSAGE_TAG" || w[0].Form.Get("tag") != "HUMAN_AGENT" {
		t.Fatalf("human agent: %v", w[0].Form)
	}

	// The Page tokens never reach the agent.
	for _, out := range outputs {
		noTokens(t, "facebook output", out)
	}
}

func TestFacebookPageChoiceAndAllowList(t *testing.T) {
	// Two Pages and no default: the Page must be named.
	f, s := openFacebook(t, Config{})
	if r := callMeta(t, s, "get_page", `{}`); !r.IsError || !strings.Contains(r.Text, "pageId is required") {
		t.Fatalf("no Page: %s", r.Text)
	}
	if r := callMeta(t, s, "get_page", `{"pageId":"222"}`); r.IsError || !strings.Contains(r.Text, "Acme Catering") {
		t.Fatalf("Page 222 with its token: %s", r.Text)
	}

	// Allowed: 111 only. 222 is refused before any call to Meta.
	f, s = openFacebook(t, Config{"pageIds": []any{"111"}})
	if r := callMeta(t, s, "get_page", `{}`); r.IsError || !strings.Contains(r.Text, "Acme Bakery") {
		t.Fatalf("the only allowed Page: %s", r.Text)
	}
	f.reset()
	for _, c := range []struct{ tool, args string }{
		{"get_page", `{"pageId":"222"}`},
		{"publish_post", `{"pageId":"222","message":"x"}`},
		{"list_comments", `{"objectId":"222_1"}`},
		{"api_request", `{"path":"/222/feed"}`},
		{"api_request", `{"method":"POST","path":"/222_5/comments","body":{"message":"x"}}`},
		{"api_request", `{"path":"/me","pageId":"222"}`},
	} {
		if r := callMeta(t, s, c.tool, c.args); !r.IsError || !strings.Contains(r.Text, "not among") {
			t.Fatalf("%s %s must be refused: %s", c.tool, c.args, r.Text)
		}
	}
	for _, req := range f.all() {
		if strings.HasPrefix(req.Path, "/222") || req.token() == metaTestPage2 {
			t.Fatalf("a refused Page reached Meta: %+v", req)
		}
	}
	if r := callMeta(t, s, "list_pages", `{}`); strings.Contains(r.Text, "Acme Catering") {
		t.Fatalf("list_pages shows a Page outside the list: %s", r.Text)
	}
}
