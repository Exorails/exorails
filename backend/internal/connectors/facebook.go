package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Facebook Pages on the Graph API: posts, comments, Messenger, ratings and
// insights of the Pages the customer's token reaches. Page calls go with
// each Page's own token, fetched by the session and never shown.

func init() { register(facebookConnector{}) }

type facebookConnector struct {
	// base is the Graph API root: Meta's when empty (tests point it at a
	// fake).
	base string
}

// fbPermissions are what the tools use; the probe names the missing ones.
var fbPermissions = []string{"pages_show_list", "pages_read_engagement", "pages_manage_posts", "pages_manage_engagement", "pages_read_user_content", "read_insights", "pages_messaging", "pages_manage_metadata"}

// fbNeed is the permission each tool needs, named when Meta refuses.
var fbNeed = map[string]string{
	"list_pages": "pages_show_list", "get_page": "pages_read_engagement", "list_posts": "pages_read_engagement", "get_post": "pages_read_engagement",
	"list_comments": "pages_read_user_content", "post_insights": "read_insights", "page_insights": "read_insights",
	"list_conversations": "pages_messaging", "get_conversation": "pages_messaging", "send_message": "pages_messaging",
	"list_ratings": "pages_read_user_content",
	"publish_post": "pages_manage_posts", "edit_post": "pages_manage_posts", "delete_post": "pages_manage_posts",
	"comment": "pages_manage_engagement", "reply_comment": "pages_manage_engagement", "hide_comment": "pages_manage_engagement",
	"delete_comment": "pages_manage_engagement", "like": "pages_manage_engagement", "update_page": "pages_manage_metadata",
}

func (facebookConnector) Spec() Spec {
	return Spec{
		Type: "facebook", Name: "Facebook Pages", SecretKind: "credentials",
		Description: "Publish, schedule, edit and delete posts on your Facebook Pages, answer and moderate comments, reply in Messenger, read posts, ratings and insights. Runs on your own Meta app's system user token; the gateway keeps it and fetches the Page tokens itself.",
		SecretLabel: "System user access token", SecretHint: "EAA… from Business settings > System users, and the app secret if you want calls signed",
		SecretParts: metaSecretParts(),
		Fields: []Field{
			{Key: "pageIds", Label: "Allowed Pages", Type: "textarea", Placeholder: "104857600012345", Hint: "Page ids, one per line. Empty: every Page the token reaches. When set, the tools refuse any other Page."},
			{Key: "defaultPageId", Label: "Default Page", Type: "text", Placeholder: "104857600012345", Hint: "The Page a tool uses when none is given. Not needed when the token reaches a single Page."},
		},
		Docs: "/docs/connectors/meta#facebook",
	}
}

// metaValidateAssets normalizes an allow-list and its default.
func metaValidateAssets(cfg Config, listKey, defKey, what string, norm func(string) string) (Config, error) {
	if norm == nil {
		norm = func(s string) string { return s }
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, id := range cfg.list(listKey) {
		id = norm(id)
		if !metaIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%q is not a %s id", id, what)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	def := cfg.str(defKey, "")
	if def != "" {
		def = norm(def)
		if !metaIDPattern.MatchString(def) {
			return nil, fmt.Errorf("the default %s %q is not an id", what, def)
		}
		if len(ids) > 0 && !seen[def] {
			return nil, fmt.Errorf("the default %s must be one of the allowed ones", what)
		}
	}
	return Config{listKey: ids, defKey: def}, nil
}

func (facebookConnector) Validate(cfg Config) (Config, error) {
	return metaValidateAssets(cfg, "pageIds", "defaultPageId", "Page", nil)
}

const fbPageParam = `"pageId":{"type":"string","description":"Page id (list_pages). Optional with a default Page, or when the token reaches one Page."}`

func (facebookConnector) Tools(cfg Config) []model.ToolSnapshot {
	page := `{"type":"object","properties":{` + fbPageParam + `}}`
	paging := `"limit":{"type":"integer","description":"1 to 100, default 25"},"after":{"type":"string","description":"cursor from the previous page"}`
	return []model.ToolSnapshot{
		tool("whoami", "Who is the token", "The account behind the token (usually a system user), its app, expiry, granted and missing permissions, and the Pages it reaches.", `{"type":"object","properties":{}}`, true, false),
		tool("list_pages", "List Pages", "The Facebook Pages the token reaches (within the allowed ones): id, name, category, the tasks the token may do, followers and the linked Instagram account.", `{"type":"object","properties":{}}`, true, false),
		tool("get_page", "Get a Page", "A Page's details: about, description, category, contact, address, hours, followers, rating.", page, true, false),
		tool("list_posts", "List posts", "A Page's posts, newest first, with reactions, comments and shares counts and the link. `which`: posts (the Page's own, default), feed (with visitors' posts), scheduled, tagged (posts tagging the Page), visitor. `since`/`until` bound the dates.",
			`{"type":"object","properties":{`+fbPageParam+`,"which":{"type":"string","enum":["posts","feed","scheduled","tagged","visitor"]},"since":{"type":"string","description":"RFC 3339 or YYYY-MM-DD"},"until":{"type":"string"},`+paging+`}}`, true, false),
		tool("get_post", "Get a post", "One post by id: text, attachments, counts, link, publication state.", `{"type":"object","properties":{"postId":{"type":"string","description":"post id, like 104857600012345_987654321"},`+fbPageParam+`},"required":["postId"]}`, true, false),
		tool("list_comments", "List comments", "The comments of a post, or the replies to a comment, with author, date, likes, replies and whether hidden. `filter`: toplevel (default) or stream (all, replies included).",
			`{"type":"object","properties":{"objectId":{"type":"string","description":"post id, or comment id for its replies"},`+fbPageParam+`,"filter":{"type":"string","enum":["toplevel","stream"]},"order":{"type":"string","enum":["chronological","reverse_chronological"]},`+paging+`},"required":["objectId"]}`, true, false),
		tool("post_insights", "Post insights", "Metrics of one post (lifetime). Default metrics: "+strings.Join(fbPostMetrics, ", ")+". Pass `metrics` for others.",
			`{"type":"object","properties":{"postId":{"type":"string"},`+fbPageParam+`,"metrics":{"type":"array","items":{"type":"string"}}},"required":["postId"]}`, true, false),
		tool("page_insights", "Page insights", "A Page's metrics over a period. Default metrics: "+strings.Join(fbPageMetrics, ", ")+". `period`: day (default), week, days_28. Dates with `since`/`until` (at most 90 days apart) or `datePreset` (today, yesterday, last_7d, last_14d, last_28d, last_30d, last_90d, this_month, last_month).",
			`{"type":"object","properties":{`+fbPageParam+`,"metrics":{"type":"array","items":{"type":"string"}},"period":{"type":"string","enum":["day","week","days_28","lifetime","total_over_range"]},"since":{"type":"string"},"until":{"type":"string"},"datePreset":{"type":"string"}}}`, true, false),
		tool("list_conversations", "List Messenger conversations", "The Page's Messenger conversations, most recent first, with the participants (their id is the recipientId for send_message), the last message and unread counts.",
			`{"type":"object","properties":{`+fbPageParam+`,`+paging+`}}`, true, false),
		tool("get_conversation", "Read a conversation", "The latest messages of a Messenger conversation, newest first (Meta returns the 20 most recent).",
			`{"type":"object","properties":{"conversationId":{"type":"string","description":"t_… from list_conversations"},`+fbPageParam+`,"limit":{"type":"integer","description":"messages, 1 to 20, default 20"}},"required":["conversationId"]}`, true, false),
		tool("list_ratings", "List reviews", "The Page's reviews and recommendations: date, recommends or not, rating, text.", `{"type":"object","properties":{`+fbPageParam+`,`+paging+`}}`, true, false),
		tool("publish_post", "Publish a post", "Publish on a Page, as the Page: text, a link, one or several photos (public https URLs, up to 10), or a video (a public https URL). `scheduledTime` schedules it (10 minutes to 30 days ahead); `published: false` creates it unpublished (not shown on the Page). Each call creates a new post: do not call it again to retry without checking list_posts first.",
			`{"type":"object","properties":{`+fbPageParam+`,"message":{"type":"string"},"link":{"type":"string","description":"a URL to share"},"photoUrls":{"type":"array","items":{"type":"string"},"description":"public https URLs of images"},"videoUrl":{"type":"string","description":"public https URL of a video file"},"title":{"type":"string","description":"video title"},"scheduledTime":{"type":"string","description":"RFC 3339, like 2026-11-02T09:00:00+01:00"},"published":{"type":"boolean","description":"default true"}}}`, false, false),
		tool("edit_post", "Edit a post", "Change the text of one of the Page's posts; `publishNow: true` publishes a scheduled or unpublished post now.",
			`{"type":"object","properties":{"postId":{"type":"string"},`+fbPageParam+`,"message":{"type":"string"},"publishNow":{"type":"boolean"}},"required":["postId"]}`, false, true),
		tool("delete_post", "Delete a post", "Delete one of the Page's posts. This cannot be undone.", `{"type":"object","properties":{"postId":{"type":"string"},`+fbPageParam+`},"required":["postId"]}`, false, true),
		tool("comment", "Comment on a post", "Comment on a post as the Page, with an optional image (public https URL).",
			`{"type":"object","properties":{"postId":{"type":"string"},`+fbPageParam+`,"message":{"type":"string"},"attachmentUrl":{"type":"string"}},"required":["postId","message"]}`, false, false),
		tool("reply_comment", "Reply to a comment", "Reply to a comment as the Page.",
			`{"type":"object","properties":{"commentId":{"type":"string"},`+fbPageParam+`,"message":{"type":"string"},"attachmentUrl":{"type":"string"}},"required":["commentId","message"]}`, false, false),
		tool("hide_comment", "Hide a comment", "Hide a comment on the Page's content (its author and their friends still see it), or show it again with `hidden: false`.",
			`{"type":"object","properties":{"commentId":{"type":"string"},`+fbPageParam+`,"hidden":{"type":"boolean","description":"default true"}},"required":["commentId"]}`, false, false),
		tool("delete_comment", "Delete a comment", "Delete a comment on the Page's content. This cannot be undone.", `{"type":"object","properties":{"commentId":{"type":"string"},`+fbPageParam+`},"required":["commentId"]}`, false, true),
		tool("like", "Like", "Like a post or a comment as the Page, or remove the like with `unlike: true`.",
			`{"type":"object","properties":{"objectId":{"type":"string","description":"post or comment id"},`+fbPageParam+`,"unlike":{"type":"boolean"}},"required":["objectId"]}`, false, false),
		tool("send_message", "Send a Messenger message", "Reply to a person in Messenger as the Page. Meta allows it within 24 hours of the person's last message; `humanAgent: true` (a person typing the answer, up to 7 days, only if the app was granted the Human Agent feature) extends that. Until the app has advanced access to pages_messaging, Meta only delivers to people with a role on the app. Each call sends a message.",
			`{"type":"object","properties":{`+fbPageParam+`,"recipientId":{"type":"string","description":"the person's id in the conversation (list_conversations)"},"text":{"type":"string"},"imageUrl":{"type":"string","description":"public https URL of an image to send"},"humanAgent":{"type":"boolean"}},"required":["recipientId"]}`, false, false),
		tool("update_page", "Update a Page", "Change a Page's details: about, description, phone, website, emails, opening hours. Only the fields given change.",
			`{"type":"object","properties":{`+fbPageParam+`,"about":{"type":"string"},"description":{"type":"string"},"phone":{"type":"string"},"website":{"type":"string"},"emails":{"type":"array","items":{"type":"string"}},"hours":{"type":"object","description":"like {\"mon_1_open\":\"09:00\",\"mon_1_close\":\"18:00\"}"}}}`, false, true),
		metaRequestTool("e.g. /{page-id}/feed, /{post-id}/reactions, /me/accounts"),
	}
}

// fbPostMetrics and fbPageMetrics are the insights asked by default. Meta
// replaced the impressions metrics with media views in 2025 and removed
// the *_unique impressions with v26.
var (
	fbPostMetrics = []string{"post_media_view", "post_total_media_view_unique", "post_clicks", "post_reactions_by_type_total"}
	fbPageMetrics = []string{"page_media_view", "page_total_media_view_unique", "page_post_engagements", "page_follows", "page_daily_follows_unique", "page_views_total"}
)

type fbSession struct {
	*metaSession
	allowed map[string]bool
}

func (c facebookConnector) Open(ctx context.Context, d Dialer, cfg Config, secret []byte) (Session, error) {
	ms, err := openMetaSession(ctx, d, c.base, cfg, secret, "facebook", fbPermissions)
	if err != nil {
		return nil, err
	}
	return &fbSession{metaSession: ms, allowed: metaAllowSet(cfg.list("pageIds"))}, nil
}

// page decides the Page a call acts on: the one given, the Page an object
// id starts with (a post id is page_post), the default, or the only one.
func (s *fbSession) page(ctx context.Context, a args, objectID string) (string, error) {
	given := strings.TrimSpace(a.str("pageId"))
	if given != "" {
		var err error
		if given, err = metaID("pageId", given); err != nil {
			return "", err
		}
	}
	pages, err := s.loadPages(ctx, false)
	if err != nil {
		return "", err
	}
	known := map[string]bool{}
	for _, p := range pages {
		known[p.ID] = true
	}
	if prefix, _, ok := strings.Cut(objectID, "_"); ok && known[prefix] {
		if given != "" && given != prefix {
			return "", fmt.Errorf("%s belongs to the Page %s, not %s", objectID, prefix, given)
		}
		given = prefix
	}
	if given == "" {
		given = s.cfg.str("defaultPageId", "")
	}
	if given == "" {
		var reach []string
		for _, p := range pages {
			if s.allowed == nil || s.allowed[p.ID] {
				reach = append(reach, p.ID)
			}
		}
		switch len(reach) {
		case 1:
			given = reach[0]
		case 0:
			return "", errors.New("the token reaches no Page: assign the Page to the system user (Business settings > System users > Assign assets)")
		default:
			return "", fmt.Errorf("pageId is required: the token reaches %d Pages (list_pages)", len(reach))
		}
	}
	if s.allowed != nil && !s.allowed[given] {
		return "", fmt.Errorf("the Page %s is not among this connector's allowed Pages", given)
	}
	return given, nil
}

// allowPath is api_request's allow-list check: the Page given, and the
// Page a path starts at when the token knows it.
func (s *fbSession) allowPath(ctx context.Context, path, pageID string) error {
	if s.allowed == nil {
		return nil
	}
	if pageID != "" && !s.allowed[pageID] {
		return fmt.Errorf("the Page %s is not among this connector's allowed Pages", pageID)
	}
	pages, err := s.loadPages(ctx, false)
	if err != nil {
		return err
	}
	first := metaFirstSegment(path)
	prefix, _, _ := strings.Cut(first, "_")
	for _, p := range pages {
		if (p.ID == first || p.ID == prefix) && !s.allowed[p.ID] {
			return fmt.Errorf("the Page %s is not among this connector's allowed Pages", p.ID)
		}
	}
	return nil
}

func (s *fbSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	res, err := s.call(ctx, name, a)
	if errors.Is(err, ErrUnknownTool) {
		return nil, err
	}
	if err != nil {
		return s.g.metaFailure(err, fbNeed[name]), nil
	}
	return res, nil
}

// fbPostFields are the fields of a post in a listing.
const fbPostFields = "id,created_time,from{id,name},message,story,permalink_url,status_type,full_picture,is_published,scheduled_publish_time,shares,reactions.limit(0).summary(true),comments.limit(0).summary(true)"

func (s *fbSession) call(ctx context.Context, name string, a args) (*Result, error) {
	switch name {
	case "whoami":
		return s.whoami(ctx)
	case "list_pages":
		var out struct {
			Data []struct {
				ID        string   `json:"id"`
				Name      string   `json:"name"`
				Category  string   `json:"category"`
				Tasks     []string `json:"tasks"`
				Followers int      `json:"followers_count"`
				IG        *struct {
					ID       string `json:"id"`
					Username string `json:"username"`
				} `json:"instagram_business_account"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/me/accounts", url.Values{"fields": {"id,name,category,tasks,followers_count,instagram_business_account{id,username}"}, "limit": {"100"}}, &out); err != nil {
			return nil, err
		}
		rows := [][]any{}
		for _, p := range out.Data {
			if s.allowed != nil && !s.allowed[p.ID] {
				continue
			}
			ig := ""
			if p.IG != nil {
				ig = "@" + p.IG.Username + " (" + p.IG.ID + ")"
			}
			rows = append(rows, []any{p.ID, p.Name, p.Category, strings.Join(p.Tasks, ", "), p.Followers, ig})
		}
		if len(rows) == 0 {
			return &Result{Text: "The token reaches no Page (within the allowed ones). Assign the Pages to the system user in Business settings > System users > Assign assets."}, nil
		}
		return &Result{Text: table([]string{"id", "name", "category", "tasks", "followers", "instagram"}, rows, false)}, nil
	case "get_page":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + pid, query: url.Values{"fields": {"id,name,username,link,category,category_list{name},about,description,website,phone,emails,single_line_address,location,hours,followers_count,fan_count,rating_count,overall_star_rating,verification_status,is_published,instagram_business_account{id,username}"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(data)}, nil
	case "list_posts":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		edge := map[string]string{"": "posts", "posts": "posts", "feed": "feed", "scheduled": "scheduled_posts", "tagged": "tagged", "visitor": "visitor_posts"}[strings.TrimSpace(a.str("which"))]
		if edge == "" {
			return errResult("which must be posts, feed, scheduled, tagged or visitor"), nil
		}
		q := metaPaging(url.Values{"fields": {fbPostFields}}, a, 25)
		for _, k := range []string{"since", "until"} {
			if v := strings.TrimSpace(a.str(k)); v != "" {
				t, err := metaUnix(v)
				if err != nil {
					return errResult("%s: %v", k, err), nil
				}
				q.Set(k, strconv.FormatInt(t, 10))
			}
		}
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + pid + "/" + edge, query: q})
		if err != nil {
			return nil, err
		}
		cols := metaCols("id", "date=created_time", "from=from.name", "message", "reactions=reactions.summary.total_count", "comments=comments.summary.total_count", "shares=shares.count", "type=status_type", "link=permalink_url")
		if edge == "scheduled_posts" {
			cols = metaCols("id", "scheduled=scheduled_publish_time", "message", "link=permalink_url")
		}
		return &Result{Text: s.g.table(data, cols, "No post.")}, nil
	case "get_post":
		id, err := metaID("postId", a.str("postId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + id, query: url.Values{"fields": {"id,created_time,updated_time,from{id,name},message,story,permalink_url,status_type,full_picture,is_published,is_hidden,scheduled_publish_time,shares,attachments{media_type,type,url,title,description,media,subattachments},reactions.limit(0).summary(true),comments.limit(0).summary(true)"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(data)}, nil
	case "list_comments":
		id, err := metaID("objectId", a.str("objectId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		q := metaPaging(url.Values{"fields": {"id,created_time,from{id,name},message,like_count,comment_count,is_hidden,parent{id},attachment{type,url}"}, "summary": {"true"}}, a, 25)
		if f := a.str("filter"); f == "stream" || f == "toplevel" {
			q.Set("filter", f)
		}
		if o := a.str("order"); o == "chronological" || o == "reverse_chronological" {
			q.Set("order", o)
		}
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + id + "/comments", query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "date=created_time", "from=from.name", "from_id=from.id", "message", "likes=like_count", "replies=comment_count", "hidden=is_hidden", "parent=parent.id", "attachment=attachment.url"), "No comment.")}, nil
	case "post_insights":
		id, err := metaID("postId", a.str("postId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		metrics := a.strings("metrics")
		if len(metrics) == 0 {
			metrics = fbPostMetrics
		}
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + id + "/insights", query: url.Values{"metric": {strings.Join(metrics, ",")}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaInsights(s.g, data)}, nil
	case "page_insights":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		metrics := a.strings("metrics")
		if len(metrics) == 0 {
			metrics = fbPageMetrics
		}
		q := url.Values{"metric": {strings.Join(metrics, ",")}, "period": {"day"}}
		if p := strings.TrimSpace(a.str("period")); p != "" {
			q.Set("period", p)
		}
		if p := strings.TrimSpace(a.str("datePreset")); p != "" {
			q.Set("date_preset", p)
		}
		for _, k := range []string{"since", "until"} {
			if v := strings.TrimSpace(a.str(k)); v != "" {
				t, err := metaUnix(v)
				if err != nil {
					return errResult("%s: %v", k, err), nil
				}
				q.Set(k, strconv.FormatInt(t, 10))
			}
		}
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + pid + "/insights", query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaInsights(s.g, data)}, nil
	case "list_conversations":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		q := metaPaging(url.Values{"platform": {"messenger"}, "fields": {"id,updated_time,snippet,message_count,unread_count,participants"}}, a, 25)
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + pid + "/conversations", query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaConversations(s.g, data, pid)}, nil
	case "get_conversation":
		id, err := metaID("conversationId", a.str("conversationId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		n := strconv.Itoa(a.integer("limit", 20, 1, 20))
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + id, query: url.Values{"fields": {"id,participants,messages.limit(" + n + "){id,created_time,from,to,message,attachments{mime_type,name,image_data{url},file_url},sticker}"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaMessages(s.g, data, pid)}, nil
	case "list_ratings":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		q := metaPaging(url.Values{"fields": {"created_time,recommendation_type,rating,review_text"}}, a, 25)
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + pid + "/ratings", query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("date=created_time", "recommendation=recommendation_type", "rating", "review=review_text"), "No review.")}, nil
	case "publish_post":
		return s.publish(ctx, a)
	case "edit_post":
		id, err := metaID("postId", a.str("postId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		form := url.Values{}
		if _, ok := a["message"]; ok {
			form.Set("message", a.str("message"))
		}
		if a.boolean("publishNow") {
			form.Set("is_published", "true")
		}
		if len(form) == 0 {
			return errResult("give the new message, or publishNow: true"), nil
		}
		if _, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + id, form: form}); err != nil {
			return nil, err
		}
		return &Result{Text: "Post " + id + " updated."}, nil
	case "delete_post":
		id, err := metaID("postId", a.str("postId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, err := s.asPage(ctx, pid, metaCall{method: http.MethodDelete, path: "/" + id}); err != nil {
			return nil, err
		}
		return &Result{Text: "Post " + id + " deleted."}, nil
	case "comment", "reply_comment":
		key := "postId"
		if name == "reply_comment" {
			key = "commentId"
		}
		id, err := metaID(key, a.str(key))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		form := url.Values{}
		if m := strings.TrimSpace(a.str("message")); m != "" {
			form.Set("message", a.str("message"))
		}
		if u := strings.TrimSpace(a.str("attachmentUrl")); u != "" {
			if !strings.HasPrefix(u, "https://") {
				return errResult("attachmentUrl must be a public https URL"), nil
			}
			form.Set("attachment_url", u)
		}
		if len(form) == 0 {
			return errResult("message is required"), nil
		}
		data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + id + "/comments", form: form})
		if err != nil {
			return nil, err
		}
		return &Result{Text: "Comment posted as the Page: " + metaCreated(data) + "."}, nil
	case "hide_comment":
		id, err := metaID("commentId", a.str("commentId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		hidden := true
		if _, ok := a["hidden"]; ok {
			hidden = a.boolean("hidden")
		}
		if _, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"is_hidden": {strconv.FormatBool(hidden)}}}); err != nil {
			return nil, err
		}
		if hidden {
			return &Result{Text: "Comment " + id + " hidden."}, nil
		}
		return &Result{Text: "Comment " + id + " shown again."}, nil
	case "delete_comment":
		id, err := metaID("commentId", a.str("commentId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, err := s.asPage(ctx, pid, metaCall{method: http.MethodDelete, path: "/" + id}); err != nil {
			return nil, err
		}
		return &Result{Text: "Comment " + id + " deleted."}, nil
	case "like":
		id, err := metaID("objectId", a.str("objectId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.page(ctx, a, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		method, done := http.MethodPost, "Liked "
		if a.boolean("unlike") {
			method, done = http.MethodDelete, "Like removed from "
		}
		if _, err := s.asPage(ctx, pid, metaCall{method: method, path: "/" + id + "/likes"}); err != nil {
			return nil, err
		}
		return &Result{Text: done + id + " as the Page."}, nil
	case "send_message":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		form, err := metaMessageForm(a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid + "/messages", form: form})
		if err != nil {
			return nil, err
		}
		var out struct {
			MessageID string `json:"message_id"`
		}
		_ = json.Unmarshal(data, &out)
		return &Result{Text: "Message sent to " + a.str("recipientId") + " (message " + out.MessageID + ")."}, nil
	case "update_page":
		pid, err := s.page(ctx, a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		form := url.Values{}
		for _, k := range []string{"about", "description", "phone", "website"} {
			if _, ok := a[k]; ok {
				form.Set(k, a.str(k))
			}
		}
		if emails := a.strings("emails"); len(emails) > 0 {
			form.Set("emails", metaJSON(emails))
		}
		hours, err := metaObj(a, "hours")
		if err != nil {
			return errResult("%v", err), nil
		}
		if hours != nil {
			form.Set("hours", metaJSON(hours))
		}
		if len(form) == 0 {
			return errResult("give at least one of about, description, phone, website, emails, hours"), nil
		}
		if _, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid, form: form}); err != nil {
			return nil, err
		}
		changed := make([]string, 0, len(form))
		for k := range form {
			changed = append(changed, k)
		}
		sort.Strings(changed)
		return &Result{Text: "Page " + pid + " updated: " + strings.Join(changed, ", ") + "."}, nil
	case "api_request":
		return s.apiRequest(ctx, a, s.allowPath)
	}
	return nil, ErrUnknownTool
}

// fbScheduleWindow is how far ahead Meta schedules a Page post.
const (
	fbScheduleMin = 10 * time.Minute
	fbScheduleMax = 30 * 24 * time.Hour
)

// publish creates a post: a video, one photo, several photos (uploaded
// unpublished, then attached to one feed post), or text and a link.
func (s *fbSession) publish(ctx context.Context, a args) (*Result, error) {
	pid, err := s.page(ctx, a, "")
	if err != nil {
		return errResult("%v", err), nil
	}
	message := a.str("message")
	link := strings.TrimSpace(a.str("link"))
	video := strings.TrimSpace(a.str("videoUrl"))
	var photos []string
	for _, p := range a.strings("photoUrls") {
		if p = strings.TrimSpace(p); p != "" {
			photos = append(photos, p)
		}
	}
	for _, u := range append([]string{video}, photos...) {
		if u != "" && !strings.HasPrefix(u, "https://") {
			return errResult("media must be public https URLs: Meta fetches them itself"), nil
		}
	}
	switch {
	case strings.TrimSpace(message) == "" && link == "" && video == "" && len(photos) == 0:
		return errResult("give a message, a link, photos or a video"), nil
	case video != "" && (len(photos) > 0 || link != ""):
		return errResult("a video post takes no photos or link"), nil
	case len(photos) > 0 && link != "":
		return errResult("a photo post takes no link: put the link in the message"), nil
	case len(photos) > 10:
		return errResult("at most 10 photos per post"), nil
	}
	published := true
	if _, ok := a["published"]; ok {
		published = a.boolean("published")
	}
	var scheduled int64
	if v := strings.TrimSpace(a.str("scheduledTime")); v != "" {
		if scheduled, err = metaUnix(v); err != nil {
			return errResult("scheduledTime: %v", err), nil
		}
		ahead := time.Until(time.Unix(scheduled, 0))
		if ahead < fbScheduleMin || ahead > fbScheduleMax {
			return errResult("scheduledTime must be between 10 minutes and 30 days from now"), nil
		}
		published = false
	}
	state := func(f url.Values) url.Values {
		f.Set("published", strconv.FormatBool(published))
		if scheduled > 0 {
			f.Set("scheduled_publish_time", strconv.FormatInt(scheduled, 10))
		}
		return f
	}
	var id string
	switch {
	case video != "":
		f := state(url.Values{"file_url": {video}})
		if message != "" {
			f.Set("description", message)
		}
		if t := strings.TrimSpace(a.str("title")); t != "" {
			f.Set("title", t)
		}
		data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid + "/videos", form: f})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.posted("Video "+metaCreated(data)+" sent to the Page", scheduled, published) + " Meta processes the video before it appears."}, nil
	case len(photos) == 1:
		f := state(url.Values{"url": {photos[0]}})
		if message != "" {
			// A photo's text is its caption (message is deprecated there).
			f.Set("caption", message)
		}
		data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid + "/photos", form: f})
		if err != nil {
			return nil, err
		}
		var out struct {
			ID     string `json:"id"`
			PostID string `json:"post_id"`
		}
		_ = json.Unmarshal(data, &out)
		id = out.PostID
		if id == "" {
			return &Result{Text: s.posted("Photo "+out.ID+" added to the Page", scheduled, published)}, nil
		}
	case len(photos) > 1:
		f := state(url.Values{})
		if message != "" {
			f.Set("message", message)
		}
		if scheduled > 0 {
			f.Set("unpublished_content_type", "SCHEDULED")
		}
		for i, p := range photos {
			pf := url.Values{"url": {p}, "published": {"false"}}
			if !published {
				// Unpublished photos of a scheduled or unpublished post must
				// be temporary, or Meta refuses to attach them.
				pf.Set("temporary", "true")
			}
			data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid + "/photos", form: pf})
			if err != nil {
				return nil, fmt.Errorf("photo %d of %d: %w", i+1, len(photos), err)
			}
			f.Set(fmt.Sprintf("attached_media[%d]", i), metaJSON(map[string]string{"media_fbid": metaCreated(data)}))
		}
		data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid + "/feed", form: f})
		if err != nil {
			return nil, err
		}
		id = metaCreated(data)
	default:
		f := state(url.Values{})
		if message != "" {
			f.Set("message", message)
		}
		if link != "" {
			f.Set("link", link)
		}
		data, err := s.asPage(ctx, pid, metaCall{method: http.MethodPost, path: "/" + pid + "/feed", form: f})
		if err != nil {
			return nil, err
		}
		id = metaCreated(data)
	}
	text := s.posted("Post "+id+" created", scheduled, published)
	var link2 struct {
		Permalink string `json:"permalink_url"`
	}
	if data, err := s.asPage(ctx, pid, metaCall{path: "/" + id, query: url.Values{"fields": {"permalink_url"}}}); err == nil && json.Unmarshal(data, &link2) == nil && link2.Permalink != "" {
		text += " " + link2.Permalink
	}
	return &Result{Text: text}, nil
}

// posted says what became of a new post.
func (s *fbSession) posted(what string, scheduled int64, published bool) string {
	switch {
	case scheduled > 0:
		return what + ", scheduled for " + time.Unix(scheduled, 0).UTC().Format("2006-01-02 15:04 UTC") + "."
	case !published:
		return what + ", unpublished (not shown on the Page)."
	}
	return what + " and published."
}

// metaCreated is the id of what a POST created.
func metaCreated(data []byte) string {
	var out struct {
		ID     string `json:"id"`
		PostID string `json:"post_id"`
	}
	_ = json.Unmarshal(data, &out)
	if out.ID == "" {
		return out.PostID
	}
	return out.ID
}

// metaMessageForm builds a Send API message: a reply within the standard
// window, or a human agent's (MESSAGE_TAG HUMAN_AGENT).
func metaMessageForm(a args) (url.Values, error) {
	to, err := metaID("recipientId", a.str("recipientId"))
	if err != nil {
		return nil, err
	}
	text := a.str("text")
	img := strings.TrimSpace(a.str("imageUrl"))
	var msg map[string]any
	switch {
	case img != "":
		if !strings.HasPrefix(img, "https://") {
			return nil, errors.New("imageUrl must be a public https URL")
		}
		if strings.TrimSpace(text) != "" {
			return nil, errors.New("send the text and the image as two messages")
		}
		msg = map[string]any{"attachment": map[string]any{"type": "image", "payload": map[string]any{"url": img, "is_reusable": false}}}
	case strings.TrimSpace(text) != "":
		msg = map[string]any{"text": text}
	default:
		return nil, errors.New("text or imageUrl is required")
	}
	form := url.Values{"recipient": {metaJSON(map[string]string{"id": to})}, "message": {metaJSON(msg)}, "messaging_type": {"RESPONSE"}}
	if a.boolean("humanAgent") {
		form.Set("messaging_type", "MESSAGE_TAG")
		form.Set("tag", "HUMAN_AGENT")
	}
	return form, nil
}

// metaInsights renders an insights answer: one row per metric and value.
func metaInsights(g *metaGraph, data []byte) string {
	var out struct {
		Data []struct {
			Name   string `json:"name"`
			Period string `json:"period"`
			Title  string `json:"title"`
			Values []struct {
				Value   any    `json:"value"`
				EndTime string `json:"end_time"`
			} `json:"values"`
			TotalValue *struct {
				Value     any `json:"value"`
				Breakdown any `json:"breakdowns"`
			} `json:"total_value"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &out) != nil {
		return g.object(data)
	}
	rows := [][]any{}
	for _, m := range out.Data {
		if m.TotalValue != nil {
			v := m.TotalValue.Value
			if m.TotalValue.Breakdown != nil {
				b, _ := json.Marshal(m.TotalValue.Breakdown)
				v = fmt.Sprint(v) + " " + string(b)
			}
			rows = append(rows, []any{m.Name, m.Period, "total", v})
		}
		for _, v := range m.Values {
			rows = append(rows, []any{m.Name, m.Period, v.EndTime, v.Value})
		}
	}
	if len(rows) == 0 {
		return "No data for these metrics."
	}
	return table([]string{"metric", "period", "end", "value"}, rows, false)
}

// metaConversations renders a conversations listing with its people.
func metaConversations(g *metaGraph, data []byte, self string) string {
	var out struct {
		Data []struct {
			ID           string `json:"id"`
			Updated      string `json:"updated_time"`
			Snippet      string `json:"snippet"`
			Count        int    `json:"message_count"`
			Unread       int    `json:"unread_count"`
			Participants struct {
				Data []struct {
					ID       string `json:"id"`
					Name     string `json:"name"`
					Username string `json:"username"`
				} `json:"data"`
			} `json:"participants"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &out) != nil {
		return g.object(data)
	}
	if len(out.Data) == 0 {
		return "No conversation."
	}
	rows := make([][]any, 0, len(out.Data))
	for _, c := range out.Data {
		var who []string
		for _, p := range c.Participants.Data {
			if p.ID == self {
				continue
			}
			n := p.Name
			if n == "" {
				n = p.Username
			}
			who = append(who, n+" ("+p.ID+")")
		}
		rows = append(rows, []any{c.ID, c.Updated, strings.Join(who, ", "), g.redact(c.Snippet), c.Count, c.Unread})
	}
	var l metaListing
	_ = json.Unmarshal(data, &l)
	return clipOutput(table([]string{"id", "updated", "with", "last message", "messages", "unread"}, rows, false) + metaMore(l.Paging))
}

// metaMessages renders a conversation's messages.
func metaMessages(g *metaGraph, data []byte, self string) string {
	var out struct {
		ID       string `json:"id"`
		Messages struct {
			Data []struct {
				ID      string `json:"id"`
				Created string `json:"created_time"`
				From    struct {
					ID       string `json:"id"`
					Name     string `json:"name"`
					Username string `json:"username"`
				} `json:"from"`
				Message     string `json:"message"`
				Sticker     string `json:"sticker"`
				Attachments struct {
					Data []struct {
						Name    string `json:"name"`
						Mime    string `json:"mime_type"`
						FileURL string `json:"file_url"`
						Image   struct {
							URL string `json:"url"`
						} `json:"image_data"`
					} `json:"data"`
				} `json:"attachments"`
			} `json:"data"`
		} `json:"messages"`
	}
	if json.Unmarshal(data, &out) != nil {
		return g.object(data)
	}
	rows := [][]any{}
	reply := ""
	for _, m := range out.Messages.Data {
		from := m.From.Name
		if from == "" {
			from = m.From.Username
		}
		var att []string
		for _, f := range m.Attachments.Data {
			u := f.FileURL
			if u == "" {
				u = f.Image.URL
			}
			att = append(att, strings.TrimSpace(f.Name+" "+f.Mime+" "+u))
		}
		if m.Sticker != "" {
			att = append(att, "sticker")
		}
		if reply == "" && m.From.ID != "" && m.From.ID != self {
			reply = m.From.ID
		}
		rows = append(rows, []any{m.Created, from + " (" + m.From.ID + ")", g.redact(m.Message), strings.Join(att, "; ")})
	}
	if len(rows) == 0 {
		return "No message in this conversation."
	}
	text := table([]string{"date", "from", "message", "attachments"}, rows, false)
	if reply != "" {
		text += "\nTo answer, call send_message with recipientId=" + strconv.Quote(reply) + "."
	}
	return clipOutput(text)
}
