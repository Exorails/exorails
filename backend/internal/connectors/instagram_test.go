package connectors

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

const (
	igOne = "1784100001"
	igTwo = "1784100002"
)

// fastMetaPolling makes Meta's processing waits short for a test.
func fastMetaPolling(t *testing.T, max time.Duration) {
	t.Helper()
	every, wait := metaPollEvery, metaWaitMax
	metaPollEvery, metaWaitMax = time.Millisecond, max
	t.Cleanup(func() { metaPollEvery, metaWaitMax = every, wait })
}

// igRoutes fake the Instagram calls. Containers named "slow…" never
// finish, "bad…" fail; the others finish after one poll.
func igRoutes(f *metaFake) {
	var mu sync.Mutex
	n := 0
	polls := map[string]int{}
	f.on("POST", "/"+igOne+"/media", func(r metaSeen) metaReply {
		mu.Lock()
		defer mu.Unlock()
		n++
		id := fmt.Sprintf("c%d", n)
		switch {
		case r.Form.Get("is_carousel_item") == "true":
			id = fmt.Sprintf("ch%d", n)
		case r.Form.Get("media_type") == "CAROUSEL":
			id = "car" + id
		case strings.Contains(r.Form.Get("image_url"), "slow"):
			id = "slow" + id
		case strings.Contains(r.Form.Get("image_url"), "bad"):
			id = "bad" + id
		}
		return metaOK(map[string]string{"id": id})
	})
	status := func(r metaSeen) metaReply {
		id := strings.TrimPrefix(r.Path, "/")
		mu.Lock()
		polls[id]++
		p := polls[id]
		mu.Unlock()
		switch {
		case strings.HasPrefix(id, "slow"):
			return metaOK(map[string]string{"status_code": "IN_PROGRESS", "id": id})
		case strings.HasPrefix(id, "bad"):
			return metaOK(map[string]string{"status_code": "ERROR", "status": "Error: Media download has failed. The media URI doesn't meet our requirements.", "id": id})
		case p == 1:
			return metaOK(map[string]string{"status_code": "IN_PROGRESS", "id": id})
		}
		return metaOK(map[string]string{"status_code": "FINISHED", "id": id})
	}
	media := func(id, owner string) func(metaSeen) metaReply {
		return func(metaSeen) metaReply {
			return metaOK(map[string]any{"id": id, "owner": map[string]string{"id": owner}, "permalink": "https://www.instagram.com/p/" + id, "media_product_type": "REELS", "caption": "Croissants", "like_count": 40})
		}
	}
	for i := 1; i <= 30; i++ {
		for _, prefix := range []string{"c", "ch", "carc", "slowc", "badc"} {
			id := fmt.Sprintf("%s%d", prefix, i)
			f.on("GET", "/"+id, status)
			f.on("GET", "/m-"+id, media("m-"+id, igOne))
		}
	}
	f.on("POST", "/"+igOne+"/media_publish", func(r metaSeen) metaReply {
		return metaOK(map[string]string{"id": "m-" + r.Form.Get("creation_id")})
	})
	f.on("GET", "/m1", media("m1", igOne))
	f.on("GET", "/m2", media("m2", igTwo))
	f.on("GET", "/m1/insights", func(r metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]any{{"name": "views", "period": "lifetime", "values": []map[string]any{{"value": 1500}}}}})
	})
	f.on("GET", "/m1/comments", func(metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]any{{"id": "cm1", "text": "So good", "username": "ada", "timestamp": "2026-10-02T10:00:00+0000", "like_count": 2, "hidden": false}}})
	})
	f.on("POST", "/m1/comments", func(metaSeen) metaReply { return metaOK(map[string]string{"id": "cm9"}) })
	f.on("GET", "/cm1", func(metaSeen) metaReply {
		return metaOK(map[string]any{"id": "cm1", "media": map[string]string{"id": "m1"}})
	})
	f.on("GET", "/cm2", func(metaSeen) metaReply {
		return metaOK(map[string]any{"id": "cm2", "media": map[string]string{"id": "m2"}})
	})
	f.on("POST", "/cm1/replies", func(metaSeen) metaReply { return metaOK(map[string]string{"id": "cm3"}) })
	f.on("POST", "/cm1", func(metaSeen) metaReply { return metaOK(map[string]bool{"success": true}) })
	f.on("DELETE", "/cm1", func(metaSeen) metaReply { return metaOK(map[string]bool{"success": true}) })
	f.on("POST", "/m1", func(metaSeen) metaReply { return metaOK(map[string]bool{"success": true}) })
	f.on("DELETE", "/m1", func(metaSeen) metaReply { return metaOK(map[string]bool{"success": true}) })
	f.on("GET", "/"+igOne, func(r metaSeen) metaReply {
		if strings.HasPrefix(r.Query.Get("fields"), "business_discovery.username(") {
			return metaOK(map[string]any{"business_discovery": map[string]any{"username": "rival.bakery", "followers_count": 5000}, "id": igOne})
		}
		return metaOK(map[string]any{"id": igOne, "username": "acme.bakery", "followers_count": 900})
	})
	f.on("GET", "/"+igOne+"/insights", func(r metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]any{{"name": "reach", "period": "day", "total_value": map[string]any{"value": 4200}}}})
	})
	f.on("GET", "/"+igOne+"/content_publishing_limit", func(metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]any{{"quota_usage": 3, "config": map[string]int{"quota_total": 50, "quota_duration": 86400}}}})
	})
	f.on("GET", "/ig_hashtag_search", func(r metaSeen) metaReply { return metaOK(map[string]any{"data": []map[string]string{{"id": "h1"}}}) })
	f.on("GET", "/h1/recent_media", func(r metaSeen) metaReply {
		return metaOK(map[string]any{"data": []map[string]any{{"id": "pm1", "caption": "#croissant morning", "permalink": "https://www.instagram.com/p/pm1"}}})
	})
	f.on("GET", "/111/conversations", func(r metaSeen) metaReply {
		if r.token() != metaTestPage1 || r.Query.Get("platform") != "instagram" {
			return metaGraphErr(400, 100, 0, "wrong conversations call")
		}
		return metaOK(map[string]any{"data": []map[string]any{{"id": "aWdf1", "updated_time": "2026-10-02T08:00:00+0000", "participants": map[string]any{"data": []map[string]string{{"username": "ada", "id": "igsid-5"}, {"username": "acme.bakery", "id": igOne}}}}}})
	})
	f.on("POST", "/111/messages", func(r metaSeen) metaReply {
		if r.token() != metaTestPage1 {
			return metaGraphErr(400, 190, 0, "Page token required")
		}
		return metaOK(map[string]string{"recipient_id": "igsid-5", "message_id": "aWdm2"})
	})
}

func openInstagram(t *testing.T, cfg Config) (*metaFake, Session) {
	t.Helper()
	f, srv := newMetaFake(t, "")
	metaBasics(f)
	igRoutes(f)
	c, _ := Get("instagram")
	cfg, err := c.Validate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := instagramConnector{base: srv.URL}.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, cfg, metaSecretJSON(false))
	if err != nil {
		t.Fatal(err)
	}
	return f, s
}

func TestInstagramPublish(t *testing.T) {
	fastMetaPolling(t, time.Second)
	f, s := openInstagram(t, Config{"defaultInstagramAccountId": igOne})
	publishes := func() []metaSeen {
		var out []metaSeen
		for _, w := range f.writes() {
			if strings.HasSuffix(w.Path, "/media_publish") {
				out = append(out, w)
			}
		}
		return out
	}

	// An image: container, one poll in progress, finished, published once.
	r := callMeta(t, s, "publish", `{"type":"image","imageUrl":"https://cdn.example/a.jpg","caption":"Morning bake","altText":"Croissants on a tray"}`)
	if r.IsError || !strings.Contains(r.Text, "Published: media m-c1") || !strings.Contains(r.Text, "https://www.instagram.com/p/m-c1") {
		t.Fatalf("image: %s", r.Text)
	}
	w := f.writes()
	if len(w) != 2 || w[0].Form.Get("image_url") != "https://cdn.example/a.jpg" || w[0].Form.Get("caption") != "Morning bake" || w[0].Form.Get("alt_text") != "Croissants on a tray" || w[0].Form.Get("media_type") != "" || w[1].Form.Get("creation_id") != "c1" {
		t.Fatalf("image requests: %+v", w)
	}
	polls := 0
	for _, q := range f.all() {
		if q.Path == "/c1" && q.Query.Get("fields") == "status_code,status" {
			polls++
		}
	}
	if polls != 2 {
		t.Fatalf("the container is polled until finished: %d polls", polls)
	}

	// A carousel: items first, then the carousel container with them.
	f.reset()
	r = callMeta(t, s, "publish", `{"type":"carousel","caption":"Two","items":[{"imageUrl":"https://cdn.example/1.jpg"},{"videoUrl":"https://cdn.example/2.mp4"}]}`)
	if r.IsError || !strings.Contains(r.Text, "Published") {
		t.Fatalf("carousel: %s", r.Text)
	}
	w = f.writes()
	if len(w) != 4 || w[0].Form.Get("is_carousel_item") != "true" || w[0].Form.Get("caption") != "" || w[1].Form.Get("media_type") != "VIDEO" || w[1].Form.Get("video_url") != "https://cdn.example/2.mp4" ||
		w[2].Form.Get("media_type") != "CAROUSEL" || w[2].Form.Get("children") != "ch2,ch3" || w[2].Form.Get("caption") != "Two" || w[3].Form.Get("creation_id") != "carc4" {
		t.Fatalf("carousel requests: %+v", w)
	}

	// A reel and a story.
	f.reset()
	if r = callMeta(t, s, "publish", `{"type":"reel","videoUrl":"https://cdn.example/r.mp4","caption":"Reel","shareToFeed":false,"coverUrl":"https://cdn.example/cover.jpg"}`); r.IsError {
		t.Fatalf("reel: %s", r.Text)
	}
	if w = f.writes(); w[0].Form.Get("media_type") != "REELS" || w[0].Form.Get("video_url") != "https://cdn.example/r.mp4" || w[0].Form.Get("share_to_feed") != "false" || w[0].Form.Get("cover_url") != "https://cdn.example/cover.jpg" {
		t.Fatalf("reel request: %+v", w[0])
	}
	f.reset()
	if r = callMeta(t, s, "publish", `{"type":"story","imageUrl":"https://cdn.example/s.jpg","caption":"ignored"}`); r.IsError {
		t.Fatalf("story: %s", r.Text)
	}
	if w = f.writes(); w[0].Form.Get("media_type") != "STORIES" || w[0].Form.Get("caption") != "" {
		t.Fatalf("story request: %+v", w[0])
	}

	// Processing longer than the wait: nothing published, a container to
	// resume with.
	metaWaitMax = 30 * time.Millisecond
	f.reset()
	r = callMeta(t, s, "publish", `{"type":"image","imageUrl":"https://cdn.example/slow.jpg"}`)
	if r.IsError || !strings.Contains(r.Text, `containerId="slowc`) || !strings.Contains(r.Text, "nothing is published") {
		t.Fatalf("slow: %s", r.Text)
	}
	if len(publishes()) != 0 {
		t.Fatal("a container still processing was published")
	}
	metaWaitMax = time.Second
	f.reset()
	if r = callMeta(t, s, "publish", `{"containerId":"c5"}`); r.IsError || !strings.Contains(r.Text, "Published: media m-c5") {
		t.Fatalf("resume: %s", r.Text)
	}
	if p := publishes(); len(p) != 1 || len(f.writes()) != 1 {
		t.Fatalf("a resume only publishes: %+v", f.writes())
	}

	// A failed container: an error with Meta's reason, nothing published.
	f.reset()
	r = callMeta(t, s, "publish", `{"type":"image","imageUrl":"https://cdn.example/bad.jpg"}`)
	if !r.IsError || !strings.Contains(r.Text, "Media download has failed") || len(publishes()) != 0 {
		t.Fatalf("bad media: %s", r.Text)
	}

	// Refused before any call.
	f.reset()
	for _, args := range []string{
		`{"type":"carousel","items":[{"imageUrl":"https://cdn.example/1.jpg"}]}`,
		`{"type":"carousel","items":[` + strings.Repeat(`{"imageUrl":"https://cdn.example/1.jpg"},`, 10) + `{"imageUrl":"https://cdn.example/1.jpg"}]}`,
		`{"type":"image","imageUrl":"http://cdn.example/a.jpg"}`,
		`{"type":"image","videoUrl":"https://cdn.example/a.mp4"}`,
		`{"type":"reel","imageUrl":"https://cdn.example/a.jpg"}`,
		`{"type":"gif","imageUrl":"https://cdn.example/a.gif"}`,
		`{"type":"image","imageUrl":"https://cdn.example/a.jpg","collaborators":["a","b","c","d"]}`,
	} {
		if r := callMeta(t, s, "publish", args); !r.IsError {
			t.Fatalf("%s must be refused: %s", args, r.Text)
		}
	}
	if len(f.writes()) != 0 {
		t.Fatalf("a refused publication reached Meta: %+v", f.writes())
	}
}

func TestInstagramConnector(t *testing.T) {
	f, s := openInstagram(t, Config{})
	ctx := context.Background()
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if acc, _ := s.Facts()["instagramAccounts"]; !strings.Contains(fmt.Sprint(acc), "@acme.bakery") {
		t.Fatalf("facts: %v", s.Facts())
	}
	var outputs []string
	run := func(tool, args string) *Result {
		t.Helper()
		r := callMeta(t, s, tool, args)
		outputs = append(outputs, r.Text)
		return r
	}
	if r := run("list_accounts", `{}`); r.IsError || !strings.Contains(r.Text, "@acme.bakery") || !strings.Contains(r.Text, "Acme Bakery (111)") {
		t.Fatalf("list_accounts: %s", r.Text)
	}
	// Two accounts and no default: the account must be named.
	if r := run("get_profile", `{}`); !r.IsError || !strings.Contains(r.Text, "accountId is required") {
		t.Fatalf("no account: %s", r.Text)
	}
	if r := run("get_profile", `{"accountId":"`+igOne+`"}`); r.IsError || !strings.Contains(r.Text, "acme.bakery") {
		t.Fatalf("get_profile: %s", r.Text)
	}
	if r := run("media_insights", `{"mediaId":"m1"}`); r.IsError || !strings.Contains(r.Text, "views") {
		t.Fatalf("media_insights: %s", r.Text)
	}
	for _, q := range f.all() {
		if q.Path == "/m1/insights" && q.Query.Get("metric") != "views,reach,likes,comments,shares,saved,total_interactions,ig_reels_avg_watch_time,ig_reels_video_view_total_time" {
			t.Fatalf("reel metrics: %s", q.Query.Get("metric"))
		}
	}
	if r := run("account_insights", `{"accountId":"`+igOne+`"}`); r.IsError || !strings.Contains(r.Text, "4200") {
		t.Fatalf("account_insights: %s", r.Text)
	}
	if r := run("publishing_limit", `{"accountId":"`+igOne+`"}`); r.Text != "3 of 50 posts published in the last 24 hours (47 left)." {
		t.Fatalf("publishing_limit: %s", r.Text)
	}
	if r := run("hashtag_search", `{"accountId":"`+igOne+`","hashtag":"#croissant","edge":"recent"}`); r.IsError || !strings.Contains(r.Text, "#croissant morning") {
		t.Fatalf("hashtag_search: %s", r.Text)
	}
	if r := run("business_discovery", `{"accountId":"`+igOne+`","username":"rival.bakery"}`); r.IsError || !strings.Contains(r.Text, "5000") {
		t.Fatalf("business_discovery: %s", r.Text)
	}
	if r := run("business_discovery", `{"accountId":"`+igOne+`","username":"x){followers_count}"}`); !r.IsError {
		t.Fatalf("a username that escapes the field expansion must be refused: %s", r.Text)
	}
	if r := run("list_comments", `{"mediaId":"m1"}`); r.IsError || !strings.Contains(r.Text, "So good") {
		t.Fatalf("list_comments: %s", r.Text)
	}
	f.reset()
	for _, c := range []struct{ tool, args, method, path, field, value string }{
		{"comment", `{"mediaId":"m1","message":"Thank you"}`, "POST", "/m1/comments", "message", "Thank you"},
		{"reply_comment", `{"commentId":"cm1","message":"Thanks Ada"}`, "POST", "/cm1/replies", "message", "Thanks Ada"},
		{"hide_comment", `{"commentId":"cm1"}`, "POST", "/cm1", "hide", "true"},
		{"delete_comment", `{"commentId":"cm1"}`, "DELETE", "/cm1", "", ""},
		{"toggle_comments", `{"mediaId":"m1","enabled":false}`, "POST", "/m1", "comment_enabled", "false"},
		{"delete_media", `{"mediaId":"m1"}`, "DELETE", "/m1", "", ""},
	} {
		f.reset()
		r := run(c.tool, c.args)
		w := f.writes()
		if r.IsError || len(w) != 1 || w[0].Method != c.method || w[0].Path != c.path || (c.field != "" && w[0].Form.Get(c.field) != c.value) {
			t.Fatalf("%s: %s / %+v", c.tool, r.Text, w)
		}
	}
	// Direct messages go through the linked Page, with its token.
	if r := run("list_conversations", `{"accountId":"`+igOne+`"}`); r.IsError || !strings.Contains(r.Text, "ada (igsid-5)") {
		t.Fatalf("list_conversations: %s", r.Text)
	}
	f.reset()
	if r := run("send_message", `{"accountId":"`+igOne+`","recipientId":"igsid-5","text":"See you tomorrow"}`); r.IsError {
		t.Fatalf("send_message: %s", r.Text)
	}
	if w := f.writes(); len(w) != 1 || w[0].Path != "/111/messages" || w[0].token() != metaTestPage1 || w[0].Form.Get("recipient") != `{"id":"igsid-5"}` {
		t.Fatalf("send_message request: %+v", w)
	}
	if r := run("send_message", `{"accountId":"`+igOne+`","recipientId":"igsid-5","text":"`+strings.Repeat("x", 1001)+`"}`); !r.IsError {
		t.Fatal("a message over 1,000 bytes must be refused")
	}
	for _, out := range outputs {
		noTokens(t, "instagram output", out)
	}
}

func TestInstagramAllowList(t *testing.T) {
	f, s := openInstagram(t, Config{"instagramAccountIds": igOne})
	// The only allowed account is the default.
	if r := callMeta(t, s, "get_profile", `{}`); r.IsError || !strings.Contains(r.Text, "acme.bakery") {
		t.Fatalf("the only allowed account: %s", r.Text)
	}
	f.reset()
	for _, c := range []struct{ tool, args string }{
		{"get_profile", `{"accountId":"` + igTwo + `"}`},
		{"get_media", `{"mediaId":"m2"}`},
		{"reply_comment", `{"commentId":"cm2","message":"x"}`},
		{"delete_comment", `{"commentId":"cm2"}`},
		{"api_request", `{"path":"/` + igTwo + `/media"}`},
		{"api_request", `{"method":"POST","path":"/222/messages","body":{"message":"x"}}`},
	} {
		if r := callMeta(t, s, c.tool, c.args); !r.IsError {
			t.Fatalf("%s %s must be refused: %s", c.tool, c.args, r.Text)
		}
	}
	if len(f.writes()) != 0 {
		t.Fatalf("a refused account was written to: %+v", f.writes())
	}
	if r := callMeta(t, s, "list_accounts", `{}`); strings.Contains(r.Text, "acme.catering") {
		t.Fatalf("list_accounts shows an account outside the list: %s", r.Text)
	}
	if r := callMeta(t, s, "get_media", `{"mediaId":"m1"}`); r.IsError {
		t.Fatalf("an allowed account's media: %s", r.Text)
	}
}
