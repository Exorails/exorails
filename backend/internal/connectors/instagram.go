package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Instagram professional accounts (business or creator) linked to a
// Facebook Page, through the Instagram API with Facebook Login on the
// Graph API: publishing, comments, mentions, hashtags, insights and direct
// messages, with the customer's own token.

func init() { register(instagramConnector{}) }

type instagramConnector struct {
	// base is the Graph API root: Meta's when empty (tests point it at a
	// fake).
	base string
}

var igPermissions = []string{"instagram_basic", "instagram_content_publish", "instagram_manage_comments", "instagram_manage_insights", "instagram_manage_messages", "pages_show_list", "pages_read_engagement", "business_management"}

var igNeed = map[string]string{
	"list_accounts": "pages_show_list", "get_profile": "instagram_basic", "list_media": "instagram_basic", "get_media": "instagram_basic",
	"media_insights": "instagram_manage_insights", "account_insights": "instagram_manage_insights",
	"list_comments": "instagram_manage_comments", "list_mentions": "instagram_manage_comments", "hashtag_search": "instagram_basic",
	"business_discovery": "instagram_basic", "list_stories": "instagram_basic", "publishing_limit": "instagram_content_publish",
	"list_conversations": "instagram_manage_messages", "get_conversation": "instagram_manage_messages", "send_message": "instagram_manage_messages",
	"publish": "instagram_content_publish", "comment": "instagram_manage_comments", "reply_comment": "instagram_manage_comments",
	"hide_comment": "instagram_manage_comments", "delete_comment": "instagram_manage_comments", "toggle_comments": "instagram_manage_comments",
	"delete_media": "instagram_manage_contents",
}

func (instagramConnector) Spec() Spec {
	return Spec{
		Type: "instagram", Name: "Instagram", SecretKind: "credentials",
		Description: "Publish images, carousels, reels and stories on your Instagram professional accounts, answer and moderate comments, reply to direct messages, read media, mentions, hashtags, insights and other businesses' public profiles. Runs on your own Meta app's system user token.",
		SecretLabel: "System user access token", SecretHint: "EAA… from Business settings > System users, and the app secret if you want calls signed",
		SecretParts: metaSecretParts(),
		Fields: []Field{
			{Key: "instagramAccountIds", Label: "Allowed Instagram accounts", Type: "textarea", Placeholder: "17841400000000000", Hint: "Instagram account ids (17841…), one per line. Empty: every account the token reaches. When set, the tools refuse any other account."},
			{Key: "defaultInstagramAccountId", Label: "Default Instagram account", Type: "text", Placeholder: "17841400000000000", Hint: "The account a tool uses when none is given. Not needed when the token reaches a single account."},
		},
		Docs: "/docs/connectors/meta#instagram",
	}
}

func (instagramConnector) Validate(cfg Config) (Config, error) {
	return metaValidateAssets(cfg, "instagramAccountIds", "defaultInstagramAccountId", "Instagram account", nil)
}

const igAccountParam = `"accountId":{"type":"string","description":"Instagram account id (list_accounts). Optional with a default account, or when the token reaches one."}`

func (instagramConnector) Tools(cfg Config) []model.ToolSnapshot {
	acct := `{"type":"object","properties":{` + igAccountParam + `}}`
	paging := `"limit":{"type":"integer","description":"1 to 100, default 25"},"after":{"type":"string","description":"cursor from the previous page"}`
	return []model.ToolSnapshot{
		tool("whoami", "Who is the token", "The account behind the token (usually a system user), its app, expiry, granted and missing permissions, and the Instagram accounts it reaches.", `{"type":"object","properties":{}}`, true, false),
		tool("list_accounts", "List Instagram accounts", "The Instagram professional accounts the token reaches (within the allowed ones), with their Facebook Page, followers and media count.", `{"type":"object","properties":{}}`, true, false),
		tool("get_profile", "Get the profile", "An account's profile: username, name, biography, website, followers, follows, media count.", acct, true, false),
		tool("list_media", "List media", "An account's posts and reels, newest first: type, caption, likes, comments, link.", `{"type":"object","properties":{`+igAccountParam+`,`+paging+`}}`, true, false),
		tool("get_media", "Get a media", "One post, reel or story by id: caption, type, media URL, counts, link, carousel children.", `{"type":"object","properties":{"mediaId":{"type":"string"}},"required":["mediaId"]}`, true, false),
		tool("media_insights", "Media insights", "Metrics of one post, reel or story. Default metrics depend on the type (posts: "+strings.Join(igFeedMetrics, ", ")+"; reels add "+strings.Join(igReelExtra, ", ")+"; stories: "+strings.Join(igStoryMetrics, ", ")+"). Pass `metrics` for others.",
			`{"type":"object","properties":{"mediaId":{"type":"string"},"metrics":{"type":"array","items":{"type":"string"}}},"required":["mediaId"]}`, true, false),
		tool("account_insights", "Account insights", "An account's metrics over a period, as totals. Default metrics: "+strings.Join(igAccountMetrics, ", ")+". `since`/`until` (at most 30 days apart; default the last 7 days). `breakdown` splits a metric (media_product_type, follow_type, contact_button_type). Demographics: metrics follower_demographics or engaged_audience_demographics with `timeframe` (this_week, this_month) and `breakdown` (age, city, country, gender).",
			`{"type":"object","properties":{`+igAccountParam+`,"metrics":{"type":"array","items":{"type":"string"}},"since":{"type":"string"},"until":{"type":"string"},"breakdown":{"type":"string"},"timeframe":{"type":"string"},"period":{"type":"string","enum":["day","lifetime"]}}}`, true, false),
		tool("list_comments", "List comments", "The comments of a media (mediaId), or the replies to a comment (commentId), with author, date, likes and whether hidden.",
			`{"type":"object","properties":{"mediaId":{"type":"string"},"commentId":{"type":"string"},`+paging+`}}`, true, false),
		tool("list_mentions", "List mentions", "Media in which the account is tagged, newest first. With `mediaId` (a caption mention) or `commentId` (a comment mention), that one mention instead.",
			`{"type":"object","properties":{`+igAccountParam+`,"mediaId":{"type":"string"},"commentId":{"type":"string"},`+paging+`}}`, true, false),
		tool("hashtag_search", "Search a hashtag", "The top (default) or most recent (last 24 hours) public media for a hashtag. Meta allows 30 different hashtags per account per 7 days, and only to apps granted the Instagram Public Content Access feature.",
			`{"type":"object","properties":{`+igAccountParam+`,"hashtag":{"type":"string","description":"without #"},"edge":{"type":"string","enum":["top","recent"]},"limit":{"type":"integer","description":"1 to 50, default 25"}},"required":["hashtag"]}`, true, false),
		tool("business_discovery", "Look up a business account", "The public profile and recent media of another Instagram business or creator account, by username.",
			`{"type":"object","properties":{`+igAccountParam+`,"username":{"type":"string"},"mediaLimit":{"type":"integer","description":"recent media, 0 to 50, default 12"}},"required":["username"]}`, true, false),
		tool("list_stories", "List stories", "The account's stories live now (the last 24 hours).", acct, true, false),
		tool("publishing_limit", "Publishing limit", "How many posts the account published in the last 24 hours, against Meta's limit (50 per 24 hours).", acct, true, false),
		tool("list_conversations", "List direct messages", "The account's Instagram direct message conversations, most recent first, with the participants (their id is the recipientId for send_message).",
			`{"type":"object","properties":{`+igAccountParam+`,`+paging+`}}`, true, false),
		tool("get_conversation", "Read a conversation", "The latest messages of a direct message conversation, newest first (Meta returns the 20 most recent).",
			`{"type":"object","properties":{`+igAccountParam+`,"conversationId":{"type":"string"},"limit":{"type":"integer","description":"messages, 1 to 20, default 20"}},"required":["conversationId"]}`, true, false),
		tool("publish", "Publish", "Publish on the account: `type` image, carousel (2 to 10 items), reel or story; media by public https URL (Meta fetches it: JPEG images; MP4/MOV videos). Meta processes the media first; the tool waits for it, then publishes. When processing takes longer, it returns a containerId: call publish again with only that containerId to publish it. Each call that is not a containerId resume creates a new post.",
			`{"type":"object","properties":{`+igAccountParam+`,"type":{"type":"string","enum":["image","carousel","reel","story"]},"imageUrl":{"type":"string"},"videoUrl":{"type":"string"},"items":{"type":"array","description":"carousel items","items":{"type":"object","properties":{"imageUrl":{"type":"string"},"videoUrl":{"type":"string"}}}},"caption":{"type":"string"},"altText":{"type":"string","description":"image description for accessibility"},"coverUrl":{"type":"string","description":"reel cover image"},"thumbOffset":{"type":"integer","description":"reel cover frame, in ms"},"shareToFeed":{"type":"boolean","description":"reel also in the feed (default true)"},"locationId":{"type":"string","description":"a Facebook Page id with a location"},"collaborators":{"type":"array","items":{"type":"string"},"description":"usernames invited as collaborators"},"containerId":{"type":"string","description":"resume: publish a container already created"}}}`, false, false),
		tool("comment", "Comment on a media", "Comment on one of the account's media.", `{"type":"object","properties":{"mediaId":{"type":"string"},"message":{"type":"string"}},"required":["mediaId","message"]}`, false, false),
		tool("reply_comment", "Reply to a comment", "Reply to a comment on one of the account's media.", `{"type":"object","properties":{"commentId":{"type":"string"},"message":{"type":"string"}},"required":["commentId","message"]}`, false, false),
		tool("hide_comment", "Hide a comment", "Hide a comment on one of the account's media, or show it again with `hidden: false`.", `{"type":"object","properties":{"commentId":{"type":"string"},"hidden":{"type":"boolean","description":"default true"}},"required":["commentId"]}`, false, false),
		tool("delete_comment", "Delete a comment", "Delete a comment on one of the account's media. This cannot be undone.", `{"type":"object","properties":{"commentId":{"type":"string"}},"required":["commentId"]}`, false, true),
		tool("delete_media", "Delete a media", "Delete one of the account's posts, reels or stories. This cannot be undone. Needs the instagram_manage_contents permission.", `{"type":"object","properties":{"mediaId":{"type":"string"}},"required":["mediaId"]}`, false, true),
		tool("toggle_comments", "Turn comments on or off", "Allow or disable comments on one of the account's media.", `{"type":"object","properties":{"mediaId":{"type":"string"},"enabled":{"type":"boolean"}},"required":["mediaId","enabled"]}`, false, false),
		tool("send_message", "Send a direct message", "Reply to a person in Instagram direct messages, as the account (text up to 1,000 bytes). Meta allows it within 24 hours of the person's last message; `humanAgent: true` (a person typing the answer, up to 7 days, only if the app was granted the Human Agent feature) extends that. Until the app has advanced access to instagram_manage_messages, Meta only delivers to people with a role on the app. Each call sends a message.",
			`{"type":"object","properties":{`+igAccountParam+`,"recipientId":{"type":"string","description":"the person's id in the conversation (list_conversations)"},"text":{"type":"string"},"imageUrl":{"type":"string","description":"public https URL of an image"},"humanAgent":{"type":"boolean"}},"required":["recipientId"]}`, false, false),
		metaRequestTool("e.g. /{ig-user-id}/media, /{ig-media-id}/children, /{ig-user-id}/live_media"),
	}
}

// The insights asked by default.
var (
	igFeedMetrics    = []string{"views", "reach", "likes", "comments", "shares", "saved", "total_interactions"}
	igReelExtra      = []string{"ig_reels_avg_watch_time", "ig_reels_video_view_total_time"}
	igStoryMetrics   = []string{"views", "reach", "replies", "shares", "total_interactions", "navigation"}
	igAccountMetrics = []string{"reach", "views", "accounts_engaged", "total_interactions", "likes", "comments", "shares", "saves", "profile_links_taps", "follows_and_unfollows"}
)

// metaPollEvery is how often Meta's processing (a publication, a report
// job) is checked first; the wait doubles up to five times that.
var metaPollEvery = 3 * time.Second

// metaWaitMax bounds how long a tool waits for Meta's processing before
// it hands back an id to call again with.
var metaWaitMax = 100 * time.Second

type igSession struct {
	*metaSession
	allowed map[string]bool
}

func (c instagramConnector) Open(ctx context.Context, d Dialer, cfg Config, secret []byte) (Session, error) {
	ms, err := openMetaSession(ctx, d, c.base, cfg, secret, "instagram", igPermissions)
	if err != nil {
		return nil, err
	}
	return &igSession{metaSession: ms, allowed: metaAllowSet(cfg.list("instagramAccountIds"))}, nil
}

// account decides the Instagram account a call acts on.
func (s *igSession) account(ctx context.Context, a args) (string, error) {
	id := strings.TrimSpace(a.str("accountId"))
	if id != "" {
		var err error
		if id, err = metaID("accountId", id); err != nil {
			return "", err
		}
	}
	if id == "" {
		id = s.cfg.str("defaultInstagramAccountId", "")
	}
	if id == "" {
		pages, err := s.loadPages(ctx, false)
		if err != nil {
			return "", err
		}
		var reach []string
		for _, p := range pages {
			if p.IGID != "" && (s.allowed == nil || s.allowed[p.IGID]) {
				reach = append(reach, p.IGID)
			}
		}
		switch len(reach) {
		case 1:
			id = reach[0]
		case 0:
			return "", errors.New("the token reaches no Instagram account: link the account to a Facebook Page and assign both to the system user")
		default:
			return "", fmt.Errorf("accountId is required: the token reaches %d Instagram accounts (list_accounts)", len(reach))
		}
	}
	if s.allowed != nil && !s.allowed[id] {
		return "", fmt.Errorf("the Instagram account %s is not among this connector's allowed accounts", id)
	}
	return id, nil
}

// pageOf is the Facebook Page an Instagram account is linked to: direct
// messages go through it, with its Page token.
func (s *igSession) pageOf(ctx context.Context, igID string) (string, error) {
	pages, err := s.loadPages(ctx, false)
	if err != nil {
		return "", err
	}
	for _, p := range pages {
		if p.IGID == igID {
			return p.ID, nil
		}
	}
	return "", fmt.Errorf("no Page the token reaches is linked to the Instagram account %s: messages go through the linked Page, assign it to the system user", igID)
}

// checkMedia refuses a media of an account outside the allow-list.
func (s *igSession) checkMedia(ctx context.Context, mediaID string) error {
	if s.allowed == nil {
		return nil
	}
	var out struct {
		Owner struct {
			ID string `json:"id"`
		} `json:"owner"`
	}
	if err := s.g.get(ctx, "/"+mediaID, url.Values{"fields": {"owner"}}, &out); err != nil {
		return err
	}
	if !s.allowed[out.Owner.ID] {
		return errors.New("this media is not from one of this connector's allowed Instagram accounts")
	}
	return nil
}

// checkComment refuses a comment on a media outside the allow-list.
func (s *igSession) checkComment(ctx context.Context, commentID string) error {
	if s.allowed == nil {
		return nil
	}
	var out struct {
		Media struct {
			ID string `json:"id"`
		} `json:"media"`
	}
	if err := s.g.get(ctx, "/"+commentID, url.Values{"fields": {"media"}}, &out); err != nil {
		return err
	}
	if out.Media.ID == "" {
		return errors.New("the media of this comment could not be read")
	}
	return s.checkMedia(ctx, out.Media.ID)
}

// allowPath is api_request's allow-list check: an account outside the
// list, or the Page of one, is refused.
func (s *igSession) allowPath(ctx context.Context, path, pageID string) error {
	if s.allowed == nil {
		return nil
	}
	pages, err := s.loadPages(ctx, false)
	if err != nil {
		return err
	}
	first := metaFirstSegment(path)
	for _, p := range pages {
		if p.IGID == "" || s.allowed[p.IGID] {
			continue
		}
		if p.IGID == first || p.ID == first || p.ID == pageID {
			return fmt.Errorf("the Instagram account %s is not among this connector's allowed accounts", p.IGID)
		}
	}
	return nil
}

func (s *igSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	res, err := s.call(ctx, name, a)
	if errors.Is(err, ErrUnknownTool) {
		return nil, err
	}
	if err != nil {
		return s.g.metaFailure(err, igNeed[name]), nil
	}
	return res, nil
}

const igMediaFields = "id,timestamp,media_type,media_product_type,caption,like_count,comments_count,permalink"

// igUsername is an Instagram username (it goes inside a field expansion).
var igUsername = regexp.MustCompile(`^[A-Za-z0-9._]{1,30}$`)

func (s *igSession) call(ctx context.Context, name string, a args) (*Result, error) {
	switch name {
	case "whoami":
		return s.whoami(ctx)
	case "list_accounts":
		var out struct {
			Data []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				IG   *struct {
					ID        string `json:"id"`
					Username  string `json:"username"`
					Name      string `json:"name"`
					Followers int    `json:"followers_count"`
					Media     int    `json:"media_count"`
				} `json:"instagram_business_account"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/me/accounts", url.Values{"fields": {"id,name,instagram_business_account{id,username,name,followers_count,media_count}"}, "limit": {"100"}}, &out); err != nil {
			return nil, err
		}
		rows := [][]any{}
		for _, p := range out.Data {
			if p.IG == nil || (s.allowed != nil && !s.allowed[p.IG.ID]) {
				continue
			}
			rows = append(rows, []any{p.IG.ID, "@" + p.IG.Username, p.IG.Name, p.IG.Followers, p.IG.Media, p.Name + " (" + p.ID + ")"})
		}
		if len(rows) == 0 {
			return &Result{Text: "The token reaches no Instagram professional account (within the allowed ones). Link the account to a Facebook Page, and assign the Page and the account to the system user."}, nil
		}
		return &Result{Text: table([]string{"id", "username", "name", "followers", "media", "page"}, rows, false)}, nil
	case "get_profile":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id, query: url.Values{"fields": {"id,username,name,biography,website,followers_count,follows_count,media_count,profile_picture_url"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(data)}, nil
	case "list_media":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id + "/media", query: metaPaging(url.Values{"fields": {igMediaFields}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "date=timestamp", "type=media_product_type", "media=media_type", "caption", "likes=like_count", "comments=comments_count", "link=permalink"), "No media.")}, nil
	case "get_media":
		id, err := metaID("mediaId", a.str("mediaId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if err := s.checkMedia(ctx, id); err != nil {
			return nil, err
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id, query: url.Values{"fields": {"id,timestamp,username,media_type,media_product_type,caption,media_url,thumbnail_url,permalink,shortcode,like_count,comments_count,is_comment_enabled,children{id,media_type,media_url}"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(data)}, nil
	case "media_insights":
		id, err := metaID("mediaId", a.str("mediaId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if err := s.checkMedia(ctx, id); err != nil {
			return nil, err
		}
		metrics := a.strings("metrics")
		if len(metrics) == 0 {
			var m struct {
				Product string `json:"media_product_type"`
			}
			if err := s.g.get(ctx, "/"+id, url.Values{"fields": {"media_product_type"}}, &m); err != nil {
				return nil, err
			}
			switch m.Product {
			case "STORY":
				metrics = igStoryMetrics
			case "REELS":
				metrics = append(append([]string{}, igFeedMetrics...), igReelExtra...)
			default:
				metrics = igFeedMetrics
			}
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id + "/insights", query: url.Values{"metric": {strings.Join(metrics, ",")}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaInsights(s.g, data)}, nil
	case "account_insights":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		metrics := a.strings("metrics")
		if len(metrics) == 0 {
			metrics = igAccountMetrics
		}
		q := url.Values{"metric": {strings.Join(metrics, ",")}, "period": {"day"}, "metric_type": {"total_value"}}
		if p := a.str("period"); p == "lifetime" {
			q.Set("period", p)
		}
		for _, k := range []string{"breakdown", "timeframe"} {
			if v := strings.TrimSpace(a.str(k)); v != "" {
				q.Set(k, v)
			}
		}
		if q.Get("timeframe") == "" {
			until := time.Now().UTC()
			since := until.Add(-7 * 24 * time.Hour)
			if v := strings.TrimSpace(a.str("since")); v != "" {
				t, err := metaUnix(v)
				if err != nil {
					return errResult("since: %v", err), nil
				}
				since = time.Unix(t, 0)
			}
			if v := strings.TrimSpace(a.str("until")); v != "" {
				t, err := metaUnix(v)
				if err != nil {
					return errResult("until: %v", err), nil
				}
				until = time.Unix(t, 0)
			}
			q.Set("since", strconv.FormatInt(since.Unix(), 10))
			q.Set("until", strconv.FormatInt(until.Unix(), 10))
		} else {
			q.Set("period", "lifetime")
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id + "/insights", query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaInsights(s.g, data)}, nil
	case "list_comments":
		var path string
		if c := strings.TrimSpace(a.str("commentId")); c != "" {
			id, err := metaID("commentId", c)
			if err != nil {
				return errResult("%v", err), nil
			}
			if err := s.checkComment(ctx, id); err != nil {
				return nil, err
			}
			path = "/" + id + "/replies"
		} else {
			id, err := metaID("mediaId", a.str("mediaId"))
			if err != nil {
				return errResult("mediaId or commentId is required"), nil
			}
			if err := s.checkMedia(ctx, id); err != nil {
				return nil, err
			}
			path = "/" + id + "/comments"
		}
		data, err := s.g.do(ctx, metaCall{path: path, query: metaPaging(url.Values{"fields": {"id,timestamp,username,from{id,username},text,like_count,hidden,parent_id,replies{id}"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "date=timestamp", "user=username", "user_id=from.id", "text", "likes=like_count", "hidden", "parent=parent_id"), "No comment.")}, nil
	case "list_mentions":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		if m := strings.TrimSpace(a.str("mediaId")); m != "" {
			mid, err := metaID("mediaId", m)
			if err != nil {
				return errResult("%v", err), nil
			}
			data, err := s.g.do(ctx, metaCall{path: "/" + id, query: url.Values{"fields": {"mentioned_media.media_id(" + mid + "){id,caption,media_type,media_url,permalink,timestamp,username,like_count,comments_count}"}}})
			if err != nil {
				return nil, err
			}
			return &Result{Text: s.g.object(data)}, nil
		}
		if c := strings.TrimSpace(a.str("commentId")); c != "" {
			cid, err := metaID("commentId", c)
			if err != nil {
				return errResult("%v", err), nil
			}
			data, err := s.g.do(ctx, metaCall{path: "/" + id, query: url.Values{"fields": {"mentioned_comment.comment_id(" + cid + "){id,text,timestamp,username,like_count,media{id,permalink}}"}}})
			if err != nil {
				return nil, err
			}
			return &Result{Text: s.g.object(data)}, nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id + "/tags", query: metaPaging(url.Values{"fields": {"id,timestamp,username,media_type,caption,like_count,comments_count,permalink"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "date=timestamp", "by=username", "media=media_type", "caption", "likes=like_count", "comments=comments_count", "link=permalink"), "No media tags the account.")}, nil
	case "hashtag_search":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		tag := strings.TrimPrefix(strings.TrimSpace(a.str("hashtag")), "#")
		if tag == "" || strings.ContainsAny(tag, " \t\n#") {
			return errResult("hashtag must be one word, without #"), nil
		}
		var found struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/ig_hashtag_search", url.Values{"user_id": {id}, "q": {tag}}, &found); err != nil {
			return nil, err
		}
		if len(found.Data) == 0 {
			return &Result{Text: "No hashtag #" + tag + "."}, nil
		}
		edge := "top_media"
		if a.str("edge") == "recent" {
			edge = "recent_media"
		}
		q := url.Values{"user_id": {id}, "fields": {"id,timestamp,media_type,caption,like_count,comments_count,permalink"}, "limit": {strconv.Itoa(a.integer("limit", 25, 1, 50))}}
		data, err := s.g.do(ctx, metaCall{path: "/" + found.Data[0].ID + "/" + edge, query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: "#" + tag + " (hashtag " + found.Data[0].ID + ")\n\n" + s.g.table(data, metaCols("id", "date=timestamp", "media=media_type", "caption", "likes=like_count", "comments=comments_count", "link=permalink"), "No media.")}, nil
	case "business_discovery":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		user := strings.TrimPrefix(strings.TrimSpace(a.str("username")), "@")
		if !igUsername.MatchString(user) {
			return errResult("username must be an Instagram username (letters, digits, dots and underscores)"), nil
		}
		n := a.integer("mediaLimit", 12, 0, 50)
		fields := "id,username,name,biography,website,followers_count,follows_count,media_count,profile_picture_url"
		if n > 0 {
			fields += ",media.limit(" + strconv.Itoa(n) + "){id,timestamp,media_type,media_product_type,caption,like_count,comments_count,permalink}"
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id, query: url.Values{"fields": {"business_discovery.username(" + user + "){" + fields + "}"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(data)}, nil
	case "list_stories":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id + "/stories", query: url.Values{"fields": {"id,timestamp,media_type,media_url,permalink"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "date=timestamp", "media=media_type", "url=media_url", "link=permalink"), "No story live now.")}, nil
	case "publishing_limit":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		var out struct {
			Data []struct {
				Usage  int `json:"quota_usage"`
				Config struct {
					Total    int `json:"quota_total"`
					Duration int `json:"quota_duration"`
				} `json:"config"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/"+id+"/content_publishing_limit", url.Values{"fields": {"quota_usage,config"}}, &out); err != nil {
			return nil, err
		}
		if len(out.Data) == 0 {
			return &Result{Text: "Meta gave no publishing limit for this account."}, nil
		}
		d := out.Data[0]
		hours := d.Config.Duration / 3600
		if hours == 0 {
			hours = 24
		}
		return &Result{Text: fmt.Sprintf("%d of %d posts published in the last %d hours (%d left).", d.Usage, d.Config.Total, hours, max(d.Config.Total-d.Usage, 0))}, nil
	case "list_conversations":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.pageOf(ctx, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		q := metaPaging(url.Values{"platform": {"instagram"}, "fields": {"id,updated_time,message_count,unread_count,participants"}}, a, 25)
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + pid + "/conversations", query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaConversations(s.g, data, id)}, nil
	case "get_conversation":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		cid, err := metaID("conversationId", a.str("conversationId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.pageOf(ctx, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		n := strconv.Itoa(a.integer("limit", 20, 1, 20))
		data, err := s.asPage(ctx, pid, metaCall{path: "/" + cid, query: url.Values{"fields": {"id,participants,messages.limit(" + n + "){id,created_time,from,to,message,attachments{mime_type,name,image_data{url},file_url}}"}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: metaMessages(s.g, data, id)}, nil
	case "send_message":
		id, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		pid, err := s.pageOf(ctx, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		if len(a.str("text")) > 1000 {
			return errResult("an Instagram message holds at most 1,000 bytes: split it"), nil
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
	case "publish":
		return s.publish(ctx, a)
	case "comment":
		id, err := metaID("mediaId", a.str("mediaId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		msg := a.str("message")
		if strings.TrimSpace(msg) == "" {
			return errResult("message is required"), nil
		}
		if err := s.checkMedia(ctx, id); err != nil {
			return nil, err
		}
		data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id + "/comments", form: url.Values{"message": {msg}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: "Comment posted: " + metaCreated(data) + "."}, nil
	case "reply_comment":
		id, err := metaID("commentId", a.str("commentId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		msg := a.str("message")
		if strings.TrimSpace(msg) == "" {
			return errResult("message is required"), nil
		}
		if err := s.checkComment(ctx, id); err != nil {
			return nil, err
		}
		data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id + "/replies", form: url.Values{"message": {msg}}})
		if err != nil {
			return nil, err
		}
		return &Result{Text: "Reply posted: " + metaCreated(data) + "."}, nil
	case "hide_comment":
		id, err := metaID("commentId", a.str("commentId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if err := s.checkComment(ctx, id); err != nil {
			return nil, err
		}
		hidden := true
		if _, ok := a["hidden"]; ok {
			hidden = a.boolean("hidden")
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"hide": {strconv.FormatBool(hidden)}}}); err != nil {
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
		if err := s.checkComment(ctx, id); err != nil {
			return nil, err
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodDelete, path: "/" + id}); err != nil {
			return nil, err
		}
		return &Result{Text: "Comment " + id + " deleted."}, nil
	case "delete_media":
		id, err := metaID("mediaId", a.str("mediaId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if err := s.checkMedia(ctx, id); err != nil {
			return nil, err
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodDelete, path: "/" + id}); err != nil {
			return nil, err
		}
		return &Result{Text: "Media " + id + " deleted."}, nil
	case "toggle_comments":
		id, err := metaID("mediaId", a.str("mediaId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, ok := a["enabled"]; !ok {
			return errResult("enabled is required"), nil
		}
		if err := s.checkMedia(ctx, id); err != nil {
			return nil, err
		}
		on := a.boolean("enabled")
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"comment_enabled": {strconv.FormatBool(on)}}}); err != nil {
			return nil, err
		}
		if on {
			return &Result{Text: "Comments are on for " + id + "."}, nil
		}
		return &Result{Text: "Comments are off for " + id + "."}, nil
	case "api_request":
		return s.apiRequest(ctx, a, s.allowPath)
	}
	return nil, ErrUnknownTool
}

// igMedia is one image or video given by URL.
type igMedia struct {
	ImageURL string `json:"imageUrl"`
	VideoURL string `json:"videoUrl"`
}

func (m igMedia) check() error {
	switch {
	case (m.ImageURL == "") == (m.VideoURL == ""):
		return errors.New("each media needs an imageUrl or a videoUrl")
	case !strings.HasPrefix(m.ImageURL+m.VideoURL, "https://"):
		return errors.New("media must be public https URLs: Meta fetches them itself")
	}
	return nil
}

// publish creates the containers, waits for Meta to process them, then
// publishes. media_publish is called once: a failure there is reported
// with the container id, never retried.
func (s *igSession) publish(ctx context.Context, a args) (*Result, error) {
	id, err := s.account(ctx, a)
	if err != nil {
		return errResult("%v", err), nil
	}
	deadline := time.Now().Add(metaWaitMax)
	if d, ok := ctx.Deadline(); ok && d.Add(-10*time.Second).Before(deadline) {
		deadline = d.Add(-10 * time.Second)
	}
	if c := strings.TrimSpace(a.str("containerId")); c != "" {
		cid, err := metaID("containerId", c)
		if err != nil {
			return errResult("%v", err), nil
		}
		return s.finish(ctx, id, cid, deadline)
	}
	typ := strings.TrimSpace(a.str("type"))
	common := url.Values{}
	if c := a.str("caption"); c != "" && typ != "story" {
		common.Set("caption", c)
	}
	if l := strings.TrimSpace(a.str("locationId")); l != "" && typ != "story" {
		lid, err := metaID("locationId", l)
		if err != nil {
			return errResult("%v", err), nil
		}
		common.Set("location_id", lid)
	}
	if cs := a.strings("collaborators"); len(cs) > 0 && typ != "story" {
		if len(cs) > 3 {
			return errResult("at most 3 collaborators"), nil
		}
		common.Set("collaborators", metaJSON(cs))
	}
	one := igMedia{ImageURL: strings.TrimSpace(a.str("imageUrl")), VideoURL: strings.TrimSpace(a.str("videoUrl"))}
	form := common
	switch typ {
	case "image":
		if one.ImageURL == "" || one.VideoURL != "" {
			return errResult("an image post takes imageUrl (a JPEG at a public https URL)"), nil
		}
		if err := one.check(); err != nil {
			return errResult("%v", err), nil
		}
		form.Set("image_url", one.ImageURL)
		if alt := strings.TrimSpace(a.str("altText")); alt != "" {
			form.Set("alt_text", alt)
		}
	case "reel":
		if one.VideoURL == "" || one.ImageURL != "" {
			return errResult("a reel takes videoUrl (an MP4 or MOV at a public https URL)"), nil
		}
		if err := one.check(); err != nil {
			return errResult("%v", err), nil
		}
		form.Set("media_type", "REELS")
		form.Set("video_url", one.VideoURL)
		if c := strings.TrimSpace(a.str("coverUrl")); c != "" {
			if !strings.HasPrefix(c, "https://") {
				return errResult("coverUrl must be a public https URL"), nil
			}
			form.Set("cover_url", c)
		}
		if _, ok := a["thumbOffset"]; ok {
			form.Set("thumb_offset", strconv.Itoa(a.integer("thumbOffset", 0, 0, 1<<30)))
		}
		if _, ok := a["shareToFeed"]; ok {
			form.Set("share_to_feed", strconv.FormatBool(a.boolean("shareToFeed")))
		}
	case "story":
		if err := one.check(); err != nil {
			return errResult("a story takes imageUrl or videoUrl: %v", err), nil
		}
		form.Set("media_type", "STORIES")
		if one.ImageURL != "" {
			form.Set("image_url", one.ImageURL)
		} else {
			form.Set("video_url", one.VideoURL)
		}
	case "carousel":
		var items []igMedia
		if raw, ok := a["items"]; ok {
			if err := json.Unmarshal(raw, &items); err != nil {
				return errResult("items must be a list of {imageUrl} or {videoUrl}"), nil
			}
		}
		if len(items) < 2 || len(items) > 10 {
			return errResult("a carousel takes 2 to 10 items"), nil
		}
		for i, it := range items {
			it.ImageURL, it.VideoURL = strings.TrimSpace(it.ImageURL), strings.TrimSpace(it.VideoURL)
			if err := it.check(); err != nil {
				return errResult("item %d: %v", i+1, err), nil
			}
			items[i] = it
		}
		var children []string
		for i, it := range items {
			f := url.Values{"is_carousel_item": {"true"}}
			if it.ImageURL != "" {
				f.Set("image_url", it.ImageURL)
			} else {
				f.Set("media_type", "VIDEO")
				f.Set("video_url", it.VideoURL)
			}
			data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id + "/media", form: f})
			if err != nil {
				return nil, fmt.Errorf("carousel item %d of %d: %w", i+1, len(items), err)
			}
			children = append(children, metaCreated(data))
		}
		for _, c := range children {
			st, err := s.waitContainer(ctx, c, deadline)
			if err != nil {
				return nil, err
			}
			if st != "FINISHED" {
				return &Result{Text: "Meta is still processing the carousel items (" + strings.Join(children, ", ") + "); nothing is published. Try publish again in a minute with the same items: the processed ones are not reused, so prefer waiting a little longer."}, nil
			}
		}
		form.Set("media_type", "CAROUSEL")
		form.Set("children", strings.Join(children, ","))
	default:
		return errResult("type must be image, carousel, reel or story"), nil
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id + "/media", form: form})
	if err != nil {
		return nil, err
	}
	return s.finish(ctx, id, metaCreated(data), deadline)
}

// finish waits for a container and publishes it.
func (s *igSession) finish(ctx context.Context, igID, container string, deadline time.Time) (*Result, error) {
	st, err := s.waitContainer(ctx, container, deadline)
	if err != nil {
		return nil, err
	}
	switch st {
	case "PUBLISHED":
		return &Result{Text: "Container " + container + " is already published."}, nil
	case "FINISHED":
	default:
		return &Result{Text: "Meta is still processing the media (container " + container + "); nothing is published yet. Call publish again with containerId=" + strconv.Quote(container) + " in a minute to publish it."}, nil
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + igID + "/media_publish", form: url.Values{"creation_id": {container}}})
	if err != nil {
		return nil, fmt.Errorf("publishing container %s (check list_media before trying again: it may have been published): %w", container, err)
	}
	media := metaCreated(data)
	text := "Published: media " + media + "."
	var out struct {
		Permalink string `json:"permalink"`
	}
	if err := s.g.get(ctx, "/"+media, url.Values{"fields": {"permalink"}}, &out); err == nil && out.Permalink != "" {
		text += " " + out.Permalink
	}
	return &Result{Text: text}, nil
}

// waitContainer polls a container until Meta has processed it or the
// deadline comes, less and less often (Meta counts every poll against the
// account's limit); it returns the last status code.
func (s *igSession) waitContainer(ctx context.Context, id string, deadline time.Time) (string, error) {
	wait := metaPollEvery
	for {
		var out struct {
			Code   string `json:"status_code"`
			Status string `json:"status"`
		}
		if err := s.g.get(ctx, "/"+id, url.Values{"fields": {"status_code,status"}}, &out); err != nil {
			return "", err
		}
		switch out.Code {
		case "FINISHED", "PUBLISHED":
			return out.Code, nil
		case "ERROR", "EXPIRED":
			why := strings.TrimSpace(out.Status)
			if why == "" {
				why = "no reason given"
			}
			return "", fmt.Errorf("Meta could not process the media of container %s (%s): %s. Check the URL serves the file publicly and its format (JPEG images; MP4 or MOV videos)", id, out.Code, s.g.redact(why))
		}
		if time.Now().Add(wait).After(deadline) {
			return out.Code, nil
		}
		select {
		case <-ctx.Done():
			return out.Code, nil
		case <-time.After(wait):
		}
		wait = min(wait*2, 5*metaPollEvery)
	}
}
