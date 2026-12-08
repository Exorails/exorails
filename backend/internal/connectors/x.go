package connectors

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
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

// X (formerly Twitter): the X API v2 on the customer's own developer app.
// The four OAuth 1.0a values of the app's "Keys and tokens" page sign every
// request (oauth1.go); the account is the one that generated the access
// token. There is no read-only mode: every tool is listed, annotated so a
// client can confirm the ones that act. Every call is billed to the
// customer's developer account (pay-per-use), so reads are bounded and say
// how much they read, and a write is never retried.

func init() { register(xConnector{}) }

// xAPIBase is where the X API v2 answers.
const xAPIBase = "https://api.x.com"

type xConnector struct {
	// api is the API's address: X's when empty (tests point it at a fake).
	api string
}

func (c xConnector) base() string {
	if c.api != "" {
		return c.api
	}
	return xAPIBase
}

// xKeysPage is where the four values are, for the hints and the errors.
const xKeysPage = "X developer console (console.x.com) → Apps → your app → Keys and tokens"

func xSecretParts(ads bool) []Field {
	token := "Under Access token and secret, Generate (or Regenerate) after setting the app's permissions to \"Read and write and Direct message\": a token keeps the permissions it was made with. It starts with your account's numeric id."
	if ads {
		token = "Of an X account with access to the ad account (ads.x.com → Edit access to account), generated after the app was approved for the Ads API: a token made before the approval does not reach it."
	}
	return []Field{
		{Key: "apiKey", Label: "API key", Type: "password", Hint: "Also called consumer key. " + xKeysPage + " → API key and secret."},
		{Key: "apiSecret", Label: "API key secret", Type: "password", Hint: "Shown once with the API key; regenerate the pair there if it is lost."},
		{Key: "accessToken", Label: "Access token", Type: "password", Hint: token},
		{Key: "accessTokenSecret", Label: "Access token secret", Type: "password", Hint: "Shown once with the access token."},
	}
}

func (xConnector) Spec() Spec {
	return Spec{
		Type: "x", Name: "X", SecretKind: "credentials",
		Description: "Search, read and publish on X with your own developer app: posts, threads with images and video, replies, likes, reposts, follows, lists, bookmarks, direct messages and post metrics. Every call is billed to your X developer account.",
		SecretLabel: "X API keys", SecretHint: "API key, API key secret, access token and access token secret (" + xKeysPage + ")",
		SecretParts: xSecretParts(false),
		Fields: []Field{
			{Key: "maxResults", Label: "Results per read", Type: "number", Default: 10, Hint: "1 to 100. Each post or account read is billed to your X developer account; a call can ask for up to 100."},
		},
		Docs: "/docs/connectors/x",
	}
}

func (xConnector) Validate(cfg Config) (Config, error) {
	return Config{"maxResults": cfg.integer("maxResults", 10, 1, 100)}, nil
}

// Schema fragments shared by the tools.
const (
	xMaxProp    = `"max_results":{"type":"integer","description":"how many to read, up to 100 (default from the options); each one read is billed"}`
	xPageProp   = `"pagination_token":{"type":"string","description":"next page: the token the previous call gave"}`
	xWhoProps   = `"username":{"type":"string","description":"@handle; default: the connected account"},"user_id":{"type":"string","description":"numeric id, instead of username"}`
	xRangeProps = `"start_time":{"type":"string","description":"RFC 3339, e.g. 2026-10-01T00:00:00Z"},"end_time":{"type":"string","description":"RFC 3339"}`
	xPostIDProp = `"post_id":{"type":"string","description":"post id or its x.com link"}`
	xUserProps  = `"username":{"type":"string","description":"@handle"},"user_id":{"type":"string","description":"numeric id, instead of username"}`
)

func (xConnector) Tools(cfg Config) []model.ToolSnapshot {
	obj := func(props string, required ...string) string {
		s := `{"type":"object","properties":{` + props + `}`
		if len(required) > 0 {
			s += `,"required":["` + strings.Join(required, `","`) + `"]`
		}
		return s + "}"
	}
	search := obj(`"query":{"type":"string","description":"X search syntax: words, \"exact phrase\", from:user, to:user, @mention, #tag, lang:fr, is:reply, -is:retweet, has:media, has:links, url:example.com, OR, -exclude"},`+xMaxProp+`,"sort_order":{"type":"string","enum":["recency","relevancy"]},`+xRangeProps+`,"since_id":{"type":"string"},"until_id":{"type":"string"},`+xPageProp, "query")
	postIDs := obj(`"post_ids":{"type":"array","items":{"type":"string"},"description":"up to 100 post ids or links"}`, "post_ids")
	onePost := obj(xPostIDProp, "post_id")
	whoPage := obj(xWhoProps + "," + xMaxProp + "," + xPageProp)
	onUser := obj(xUserProps)
	media := `"media_urls":{"type":"array","items":{"type":"string"},"description":"public https links to up to 4 images, or 1 GIF or video (mp4, mov); fetched by Exorails and uploaded to X"},"alt_texts":{"type":"array","items":{"type":"string"},"description":"alt text per image, in the same order"}`
	return []model.ToolSnapshot{
		tool("whoami", "Connected account", "The X account these keys act as: id, @username, name, bio, counts of followers, following and posts.", obj(""), true, false),
		tool("get_user", "Look up accounts", "Profiles by @username or numeric id (several comma-separated, up to 100): bio, location, counts, verification, creation date.", obj(`"username":{"type":"string","description":"one or several @handles, comma-separated"},"user_id":{"type":"string","description":"one or several ids, comma-separated"}`), true, false),
		tool("search_users", "Search accounts", "Find accounts by name, handle or keywords.", obj(`"query":{"type":"string"},`+xMaxProp+`,`+xPageProp, "query"), true, false),
		tool("search_recent", "Search recent posts", "Search the posts of the last 7 days with X's query syntax. Returns each post with author, date, text and public metrics, and how many posts were read (billed per post).", search, true, false),
		tool("search_all", "Search all posts", "Search the full archive since 2006 with X's query syntax (needs full-archive access on the developer account). Same results as search_recent; billed per post.", search, true, false),
		tool("count_posts", "Count posts", "How many posts match a query, per day, hour or minute: the last 7 days, or the full archive with all=true. Billed per request, not per post.", obj(`"query":{"type":"string"},"granularity":{"type":"string","enum":["day","hour","minute"]},"all":{"type":"boolean","description":"full archive instead of the last 7 days"},`+xRangeProps, "query"), true, false),
		tool("get_post", "Read a post", "One post with its author, full text (long posts included), metrics, media, poll and the post it replies to or quotes.", onePost, true, false),
		tool("get_posts", "Read posts", "Several posts by id (up to 100), with author, text and public metrics.", postIDs, true, false),
		tool("user_posts", "Posts of an account", "An account's latest posts, newest first (default: the connected account).", obj(xWhoProps+`,`+xMaxProp+`,"exclude":{"type":"array","items":{"type":"string","enum":["replies","retweets"]}},`+xRangeProps+`,"since_id":{"type":"string"},`+xPageProp), true, false),
		tool("mentions", "Mentions", "Posts mentioning an account, newest first (default: the connected account).", obj(xWhoProps+`,`+xMaxProp+`,`+xRangeProps+`,"since_id":{"type":"string"},`+xPageProp), true, false),
		tool("home_timeline", "Home timeline", "The connected account's home timeline: posts from the accounts it follows and its own, newest first.", obj(xMaxProp+`,"exclude":{"type":"array","items":{"type":"string","enum":["replies","retweets"]}},`+xRangeProps+`,`+xPageProp), true, false),
		tool("liked_posts", "Liked posts", "Posts an account liked (default: the connected account).", whoPage, true, false),
		tool("post_metrics", "Post metrics", "Metrics of posts by id (up to 100): public ones for any post; for the connected account's own posts of the last 30 days also impressions, link and profile clicks and organic metrics.", postIDs, true, false),
		tool("post_analytics", "Post analytics", "Analytics of the connected account's own posts over a period (default: the last 7 days), in total or per hour, day or week: impressions, engagements, likes, reposts, replies, quotes, bookmarks, link and profile clicks, media views, follows.", obj(`"post_ids":{"type":"array","items":{"type":"string"},"description":"up to 100 of your post ids or links"},`+xRangeProps+`,"granularity":{"type":"string","enum":["total","hourly","daily","weekly"]}`, "post_ids"), true, false),
		tool("liking_users", "Who liked a post", "Accounts that liked a post.", obj(xPostIDProp+`,`+xMaxProp+`,`+xPageProp, "post_id"), true, false),
		tool("reposted_by", "Who reposted a post", "Accounts that reposted a post.", obj(xPostIDProp+`,`+xMaxProp+`,`+xPageProp, "post_id"), true, false),
		tool("quote_posts", "Quotes of a post", "Posts quoting a post.", obj(xPostIDProp+`,`+xMaxProp+`,`+xPageProp, "post_id"), true, false),
		tool("reposts_of_me", "Reposts of my posts", "Posts of the connected account that others reposted, most recent first.", obj(xMaxProp+`,`+xPageProp), true, false),
		tool("followers", "Followers", "Accounts following an account (default: the connected account).", whoPage, true, false),
		tool("following", "Following", "Accounts an account follows (default: the connected account).", whoPage, true, false),
		tool("bookmarks", "Bookmarks", "The connected account's bookmarked posts.", obj(xMaxProp+`,`+xPageProp), true, false),
		tool("lists", "Lists", "Lists of an account (default: the connected account): the ones it owns (default), follows, belongs to, or has pinned (your own only).", obj(xWhoProps+`,"kind":{"type":"string","enum":["owned","followed","memberships","pinned"]},`+xMaxProp+`,`+xPageProp), true, false),
		tool("list_posts", "Posts of a list", "The latest posts of a list's members.", obj(`"list_id":{"type":"string"},`+xMaxProp+`,`+xPageProp, "list_id"), true, false),
		tool("list_members", "Members of a list", "The accounts in a list.", obj(`"list_id":{"type":"string"},`+xMaxProp+`,`+xPageProp, "list_id"), true, false),
		tool("muted_users", "Muted accounts", "Accounts the connected account mutes.", obj(xMaxProp+`,`+xPageProp), true, false),
		tool("blocked_users", "Blocked accounts", "Accounts the connected account blocks.", obj(xMaxProp+`,`+xPageProp), true, false),
		tool("list_dm_events", "Direct messages", "The connected account's recent direct messages across conversations, newest first (needs the app's Direct message permission).", obj(xMaxProp+`,"event_types":{"type":"array","items":{"type":"string","enum":["MessageCreate","ParticipantsJoin","ParticipantsLeave"]}},`+xPageProp), true, false),
		tool("get_dm_conversation", "A conversation", "The messages of one conversation: with an account (username or user_id) or by conversation_id.", obj(xUserProps+`,"conversation_id":{"type":"string"},`+xMaxProp+`,`+xPageProp), true, false),
		tool("trends", "Trends", "Trending topics: for a place by its WOEID (1 = worldwide, 23424977 = United States, 23424819 = France, 615702 = Paris), or, without one, those personalized for the connected account.", obj(`"woeid":{"type":"integer"},"max_trends":{"type":"integer","description":"1 to 50"}`), true, false),
		tool("usage", "API credits", "The X developer account's credit balance (what the calls are billed against).", obj(""), true, false),

		tool("post", "Publish a post", "Publish a post as the connected account: text, a reply, a quote, a poll, or images, a GIF or a video taken from public links. Billed per post to your X developer account (more with a link). Never retried: a failure is reported, not repeated.", obj(`"text":{"type":"string"},"reply_to":{"type":"string","description":"post id or link to reply to"},"quote":{"type":"string","description":"post id or link to quote"},"poll":{"type":"object","properties":{"options":{"type":"array","items":{"type":"string"},"description":"2 to 4 choices, 25 characters each"},"duration_minutes":{"type":"integer","description":"5 to 10080"}}},`+media+`,"reply_settings":{"type":"string","enum":["following","mentionedUsers","subscribers","verified"],"description":"who may reply; default everyone"}`, "text"), false, false),
		tool("thread", "Publish a thread", "Publish a thread: each text a post replying to the previous one. Media go on the first post. Stops at the first failure and says what was published.", obj(`"texts":{"type":"array","items":{"type":"string"},"description":"2 to 25 posts, in order"},"reply_to":{"type":"string","description":"post id or link the thread answers"},`+media, "texts"), false, false),
		tool("delete_post", "Delete a post", "Delete one of the connected account's posts. Cannot be undone.", onePost, false, true),
		tool("like", "Like", "Like a post.", onePost, false, false),
		tool("unlike", "Unlike", "Remove a like.", onePost, false, false),
		tool("repost", "Repost", "Repost a post.", onePost, false, false),
		tool("unrepost", "Undo a repost", "Undo a repost.", onePost, false, false),
		tool("bookmark", "Bookmark", "Bookmark a post (X may require OAuth 2.0 for bookmarks and refuse it with these keys).", onePost, false, false),
		tool("remove_bookmark", "Remove a bookmark", "Remove a bookmark (X may require OAuth 2.0 for bookmarks).", onePost, false, false),
		tool("follow", "Follow", "Follow an account (a protected account gets a follow request).", onUser, false, false),
		tool("unfollow", "Unfollow", "Stop following an account.", onUser, false, false),
		tool("mute", "Mute", "Mute an account.", onUser, false, false),
		tool("unmute", "Unmute", "Unmute an account.", onUser, false, false),
		tool("block", "Block", "Block an account: it can no longer follow or reach the connected account, and existing follows between them are removed.", onUser, false, true),
		tool("unblock", "Unblock", "Unblock an account.", onUser, false, false),
		tool("send_dm", "Send a direct message", "Send a direct message to an account (username or user_id) or into a conversation (conversation_id), with an optional image, GIF or video from a public link. Needs the app's Direct message permission; the recipient must accept messages from the connected account.", obj(xUserProps+`,"conversation_id":{"type":"string"},"text":{"type":"string"},"media_url":{"type":"string","description":"public https link to one image, GIF or video"}`, "text"), false, false),
		tool("create_list", "Create a list", "Create a list owned by the connected account.", obj(`"name":{"type":"string","description":"1 to 25 characters"},"description":{"type":"string"},"private":{"type":"boolean"}`, "name"), false, false),
		tool("update_list", "Update a list", "Rename a list, change its description or make it private or public.", obj(`"list_id":{"type":"string"},"name":{"type":"string"},"description":{"type":"string"},"private":{"type":"boolean"}`, "list_id"), false, false),
		tool("delete_list", "Delete a list", "Delete a list owned by the connected account. Cannot be undone.", obj(`"list_id":{"type":"string"}`, "list_id"), false, true),
		tool("add_list_member", "Add to a list", "Add an account to a list owned by the connected account.", obj(`"list_id":{"type":"string"},`+xUserProps, "list_id"), false, false),
		tool("remove_list_member", "Remove from a list", "Remove an account from a list owned by the connected account.", obj(`"list_id":{"type":"string"},`+xUserProps, "list_id"), false, false),
		tool("hide_reply", "Hide a reply", "Hide (or, with hidden=false, unhide) a reply to one of the connected account's posts.", obj(xPostIDProp+`,"hidden":{"type":"boolean","description":"default true"}`, "post_id"), false, false),
		tool("api_request", "Call the X API", "Any X API endpoint the other tools do not cover, signed with these keys: method, a path on https://api.x.com (e.g. /2/spaces/search; never a full URL), query parameters and a JSON body. auth=app uses the app-only token for endpoints that require it. See docs.x.com for the endpoints. Billed like any call; writes are never retried.", obj(`"method":{"type":"string","enum":["GET","POST","PUT","DELETE"]},"path":{"type":"string","description":"starts with /2/ or /1.1/"},"query":{"type":"object","description":"query parameters; arrays are sent comma-separated"},"body":{"description":"JSON body"},"form":{"type":"object","description":"form body (x-www-form-urlencoded), for the few endpoints that take one"},"auth":{"type":"string","enum":["user","app"],"description":"default user"}`, "method", "path"), false, true),
	}
}

// ---- credential ----

// xParseSecret reads the four values (a JSON object from the setup form).
func xParseSecret(secret []byte) (oauth1Creds, error) {
	var s struct {
		APIKey            string `json:"apiKey"`
		APISecret         string `json:"apiSecret"`
		AccessToken       string `json:"accessToken"`
		AccessTokenSecret string `json:"accessTokenSecret"`
	}
	raw := bytes.TrimSpace(secret)
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &s) != nil {
		return oauth1Creds{}, errors.New("the credential must hold the four values of the app's Keys and tokens page: API key, API key secret, access token and access token secret")
	}
	c := oauth1Creds{ConsumerKey: strings.TrimSpace(s.APIKey), ConsumerSecret: strings.TrimSpace(s.APISecret), Token: strings.TrimSpace(s.AccessToken), TokenSecret: strings.TrimSpace(s.AccessTokenSecret)}
	var missing []string
	for _, f := range []struct{ v, name string }{{c.ConsumerKey, "API key"}, {c.ConsumerSecret, "API key secret"}, {c.Token, "access token"}, {c.TokenSecret, "access token secret"}} {
		if f.v == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return oauth1Creds{}, fmt.Errorf("missing: %s (%s)", strings.Join(missing, ", "), xKeysPage)
	}
	return c, nil
}

// xTokenUser is the account id an OAuth 1.0a access token starts with
// ("<user id>-<random>"), so the tools know who they act as without a
// billed lookup. "" when the token does not look like one.
func xTokenUser(token string) string {
	id, _, ok := strings.Cut(token, "-")
	if !ok || !xDigits(id) {
		return ""
	}
	return id
}

var xDigitsRe = regexp.MustCompile(`^[0-9]{1,19}$`)

func xDigits(s string) bool { return xDigitsRe.MatchString(s) }

// ---- session ----

type xSession struct {
	c     *oauth1Client
	cfg   Config
	media *http.Client // fetches media links through the dialer, without credentials
	g     Dialer
	sleep func(ctx context.Context, d time.Duration) error

	mu      sync.Mutex
	uid     string // the connected account's id
	account string // its @username, once read
}

func (c xConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	creds, err := xParseSecret(secret)
	if err != nil {
		return nil, err
	}
	cl, err := newOAuth1Client(g, c.base(), creds, 60*time.Second)
	if err != nil {
		return nil, err
	}
	return &xSession{c: cl, cfg: cfg, g: g, media: guardedClient(g, 10*time.Minute), sleep: xSleep, uid: xTokenUser(creds.Token)}, nil
}

// xSleep waits d, or less if the context ends first.
func xSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Ping reads the connected account (one billed user read), which proves
// the four values and names the account on the tool card.
func (s *xSession) Ping(ctx context.Context) error {
	_, err := s.whoami(ctx)
	return err
}

func (s *xSession) Facts() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.account == "" {
		return nil
	}
	return map[string]any{"account": "@" + s.account}
}

func (s *xSession) Close() error {
	s.c.http.CloseIdleConnections()
	s.media.CloseIdleConnections()
	return nil
}

// call sends one request; a refusal comes back as a *ProviderError saying
// what to do. need is what the call asks of the app ("write", "dm" or ""):
// it picks the advice for a 403.
func (s *xSession) call(ctx context.Context, r oauth1Request, need string, out any) error {
	res, err := s.c.do(ctx, r)
	if err != nil {
		return err
	}
	if res.Status >= 300 {
		return xFail(res.Status, res.Body, res.Header, need, s.c.scrub)
	}
	if out == nil || len(bytes.TrimSpace(res.Body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(res.Body, out); err != nil {
		if res.Truncated {
			return &ProviderError{Status: res.Status, Kind: ErrKindTooLarge, Msg: "the answer was too large; ask for fewer results"}
		}
		return &ProviderError{Status: res.Status, Kind: ErrKindTransient, Msg: "the answer was not JSON"}
	}
	return nil
}

func (s *xSession) get(ctx context.Context, path string, q url.Values, out any) error {
	return s.call(ctx, oauth1Request{Method: http.MethodGet, Path: path, Query: q}, "", out)
}

// xToolErr is how a failed call reaches the agent: as the tool's error
// text, except a context that ended, which the gateway reports itself.
func xToolErr(err error) (*Result, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	return errResult("%v", err), nil
}

func (s *xSession) whoami(ctx context.Context) (*xUser, error) {
	var out struct {
		Data xUser `json:"data"`
	}
	if err := s.get(ctx, "/2/users/me", url.Values{"user.fields": {xUserFields}}, &out); err != nil {
		return nil, err
	}
	if out.Data.ID == "" {
		return nil, &ProviderError{Kind: ErrKindTransient, Msg: "X did not say which account these keys act as"}
	}
	s.mu.Lock()
	s.uid, s.account = out.Data.ID, out.Data.Username
	s.mu.Unlock()
	return &out.Data, nil
}

// me is the connected account's id: from the access token, else read.
func (s *xSession) me(ctx context.Context) (string, error) {
	s.mu.Lock()
	id := s.uid
	s.mu.Unlock()
	if id != "" {
		return id, nil
	}
	u, err := s.whoami(ctx)
	if err != nil {
		return "", err
	}
	return u.ID, nil
}

var xHandleRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,50}$`)

// xHandle reads a username given as "name", "@name" or an x.com profile link.
func xHandle(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://", "www.", "x.com/", "twitter.com/", "mobile.twitter.com/"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimPrefix(s, "@")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return s
}

var xStatusRe = regexp.MustCompile(`/status(?:es)?/([0-9]{1,19})`)

// xPostID reads a post id given as is or as its x.com link.
func xPostID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if m := xStatusRe.FindStringSubmatch(s); m != nil {
		return m[1], nil
	}
	if xDigits(s) {
		return s, nil
	}
	if s == "" {
		return "", errors.New("a post id is required")
	}
	return "", fmt.Errorf("%q is not a post id or a post link", s)
}

func xPostIDs(list []string) ([]string, error) {
	var out []string
	for _, v := range list {
		for _, p := range strings.Split(v, ",") {
			if strings.TrimSpace(p) == "" {
				continue
			}
			id, err := xPostID(p)
			if err != nil {
				return nil, err
			}
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("post_ids is required")
	}
	if len(out) > 100 {
		return nil, errors.New("at most 100 posts per call")
	}
	return out, nil
}

// lookup turns a username into an id (one billed user read).
func (s *xSession) lookup(ctx context.Context, username string) (*xUser, error) {
	h := xHandle(username)
	if !xHandleRe.MatchString(h) {
		return nil, fmt.Errorf("%q is not an X username", username)
	}
	var out struct {
		Data   xUser         `json:"data"`
		Errors []xPartialErr `json:"errors"`
	}
	if err := s.get(ctx, "/2/users/by/username/"+url.PathEscape(h), url.Values{"user.fields": {xUserFields}}, &out); err != nil {
		return nil, err
	}
	if out.Data.ID == "" {
		return nil, &ProviderError{Status: 404, Kind: ErrKindNotFound, Msg: "no X account named @" + h}
	}
	return &out.Data, nil
}

// subject is the account a tool is about: user_id, else username, else the
// connected account.
func (s *xSession) subject(ctx context.Context, a args, self bool) (string, error) {
	if id := strings.TrimSpace(a.str("user_id")); id != "" {
		if !xDigits(id) {
			return "", errors.New("user_id must be a numeric X account id (or give username)")
		}
		return id, nil
	}
	if u := strings.TrimSpace(a.str("username")); u != "" {
		usr, err := s.lookup(ctx, u)
		if err != nil {
			return "", err
		}
		return usr.ID, nil
	}
	if !self {
		return "", errors.New("username or user_id is required")
	}
	return s.me(ctx)
}

// ---- answers ----

const (
	xTweetFields  = "created_at,public_metrics,author_id,conversation_id,in_reply_to_user_id,referenced_tweets,attachments,lang,note_tweet"
	xAuthorFields = "name,username,verified"
	xUserFields   = "created_at,description,location,public_metrics,verified,verified_type,protected,url"
	xListFields   = "description,member_count,follower_count,private,owner_id,created_at"
)

type xRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type xPost struct {
	ID               string         `json:"id"`
	Text             string         `json:"text"`
	AuthorID         string         `json:"author_id"`
	CreatedAt        string         `json:"created_at"`
	ConversationID   string         `json:"conversation_id"`
	Lang             string         `json:"lang"`
	ReferencedTweets []xRef         `json:"referenced_tweets"`
	PublicMetrics    map[string]any `json:"public_metrics"`
	NonPublicMetrics map[string]any `json:"non_public_metrics"`
	OrganicMetrics   map[string]any `json:"organic_metrics"`
	NoteTweet        *struct {
		Text string `json:"text"`
	} `json:"note_tweet"`
	Attachments *struct {
		MediaKeys []string `json:"media_keys"`
		PollIDs   []string `json:"poll_ids"`
	} `json:"attachments"`
}

func (p xPost) text() string {
	if p.NoteTweet != nil && p.NoteTweet.Text != "" {
		return p.NoteTweet.Text
	}
	return p.Text
}

type xUser struct {
	ID            string         `json:"id"`
	Username      string         `json:"username"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Location      string         `json:"location"`
	URL           string         `json:"url"`
	CreatedAt     string         `json:"created_at"`
	Protected     bool           `json:"protected"`
	Verified      bool           `json:"verified"`
	VerifiedType  string         `json:"verified_type"`
	PublicMetrics map[string]any `json:"public_metrics"`
}

// xPartialErr is a partial error in a 200 answer (a post that is gone).
type xPartialErr struct {
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	ResourceID string `json:"resource_id"`
	Message    string `json:"message"`
}

type xPage struct {
	Data     json.RawMessage `json:"data"`
	Includes struct {
		Users  []xUser          `json:"users"`
		Tweets []xPost          `json:"tweets"`
		Media  []map[string]any `json:"media"`
		Polls  []map[string]any `json:"polls"`
	} `json:"includes"`
	Meta struct {
		ResultCount int    `json:"result_count"`
		NextToken   string `json:"next_token"`
	} `json:"meta"`
	Errors []xPartialErr `json:"errors"`
}

// list decodes data as a list, or as one object.
func xList[T any](raw json.RawMessage) []T {
	var many []T
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	var one T
	if len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, &one) == nil {
		return []T{one}
	}
	return nil
}

// xNum writes a JSON number: an integer with thousands separators.
func xNum(v any) string {
	switch n := v.(type) {
	case float64:
		if n == float64(int64(n)) {
			return thousands(int(n))
		}
		return strconv.FormatFloat(n, 'f', -1, 64)
	case json.Number:
		return n.String()
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

var xMetricNames = map[string]string{"like_count": "likes", "retweet_count": "reposts", "reply_count": "replies", "quote_count": "quotes", "bookmark_count": "bookmarks", "impression_count": "views"}

var xMetricOrder = []string{"impression_count", "like_count", "retweet_count", "reply_count", "quote_count", "bookmark_count"}

// xMetrics writes a metrics object: the usual ones first, the rest sorted.
func xMetrics(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var parts []string
	add := func(k string) {
		v, ok := m[k]
		if !ok || seen[k] {
			return
		}
		seen[k] = true
		name, ok := xMetricNames[k]
		if !ok {
			name = strings.ReplaceAll(strings.TrimSuffix(k, "_count"), "_", " ")
		}
		parts = append(parts, name+" "+xNum(v))
	}
	for _, k := range xMetricOrder {
		add(k)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		add(k)
	}
	return strings.Join(parts, " · ")
}

func xWhen(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format("2006-01-02 15:04 UTC")
	}
	return s
}

func xIndent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n  ")
}

func (pg *xPage) usersByID() map[string]xUser {
	m := make(map[string]xUser, len(pg.Includes.Users))
	for _, u := range pg.Includes.Users {
		m[u.ID] = u
	}
	return m
}

func xWho(id string, users map[string]xUser) string {
	if u, ok := users[id]; ok && u.Username != "" {
		if u.Name != "" && u.Name != u.Username {
			return "@" + u.Username + " (" + u.Name + ")"
		}
		return "@" + u.Username
	}
	if id != "" {
		return "user " + id
	}
	return ""
}

// xRenderPost writes one post: a header line, its text, its metrics.
func xRenderPost(b *strings.Builder, p xPost, users map[string]xUser, refs map[string]xPost, media map[string]map[string]any, polls map[string]map[string]any) {
	head := []string{"post " + p.ID}
	if w := xWho(p.AuthorID, users); w != "" {
		head = append(head, w)
	}
	if p.CreatedAt != "" {
		head = append(head, xWhen(p.CreatedAt))
	}
	for _, r := range p.ReferencedTweets {
		switch r.Type {
		case "replied_to":
			head = append(head, "reply to "+r.ID)
		case "quoted":
			head = append(head, "quotes "+r.ID)
		case "retweeted":
			head = append(head, "repost of "+r.ID)
		}
	}
	b.WriteString(strings.Join(head, " · ") + "\n")
	b.WriteString(xIndent(p.text()) + "\n")
	if m := xMetrics(p.PublicMetrics); m != "" {
		b.WriteString("  " + m + "\n")
	}
	if m := xMetrics(p.NonPublicMetrics); m != "" {
		b.WriteString("  private: " + m + "\n")
	}
	if m := xMetrics(p.OrganicMetrics); m != "" {
		b.WriteString("  organic: " + m + "\n")
	}
	if p.Attachments != nil {
		for _, k := range p.Attachments.MediaKeys {
			if m, ok := media[k]; ok {
				desc := fmt.Sprint(m["type"])
				for _, f := range []string{"url", "preview_image_url", "alt_text"} {
					if v, _ := m[f].(string); v != "" {
						desc += " " + f + "=" + strconv.Quote(v)
					}
				}
				if v, ok := m["duration_ms"]; ok {
					desc += " duration_ms=" + xNum(v)
				}
				b.WriteString("  media: " + desc + "\n")
			} else {
				b.WriteString("  media: " + k + "\n")
			}
		}
		for _, id := range p.Attachments.PollIDs {
			if pl, ok := polls[id]; ok {
				var opts []string
				if list, ok := pl["options"].([]any); ok {
					for _, o := range list {
						if om, ok := o.(map[string]any); ok {
							opts = append(opts, fmt.Sprintf("%v %s", om["label"], xNum(om["votes"])))
						}
					}
				}
				b.WriteString(fmt.Sprintf("  poll (%v): %s\n", pl["voting_status"], strings.Join(opts, " · ")))
			}
		}
	}
	for _, r := range p.ReferencedTweets {
		if q, ok := refs[r.ID]; ok {
			b.WriteString(fmt.Sprintf("  ↳ %s %s: %s\n", strings.ReplaceAll(r.Type, "_", " "), xWho(q.AuthorID, users), cutBytes(strings.ReplaceAll(q.text(), "\n", " "), 280)))
		}
	}
}

// xReadNote says what a call read, since X bills each read.
func xReadNote(posts, users int) string {
	var parts []string
	if posts > 0 {
		parts = append(parts, plural(posts, "post", "posts"))
	}
	if users > 0 {
		parts = append(parts, plural(users, "account", "accounts"))
	}
	if len(parts) == 0 {
		return "\nRead from X: nothing."
	}
	return "\nRead from X: " + strings.Join(parts, " and ") + " (billed to your X developer account)."
}

func xMore(token string) string {
	if token == "" {
		return ""
	}
	return "\nMore: call again with pagination_token=" + strconv.Quote(token) + "."
}

func xPartial(errs []xPartialErr) string {
	var out []string
	for _, e := range errs {
		msg := e.Detail
		if msg == "" {
			msg = e.Message
		}
		if msg == "" {
			msg = e.Title
		}
		if msg != "" {
			out = append(out, msg)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "\nNot returned: " + strings.Join(out, "; ")
}

func (s *xSession) renderPosts(pg *xPage, empty string) string {
	posts := xList[xPost](pg.Data)
	if len(posts) == 0 {
		return empty + xPartial(pg.Errors) + xReadNote(0, len(pg.Includes.Users))
	}
	users := pg.usersByID()
	refs := map[string]xPost{}
	for _, p := range pg.Includes.Tweets {
		refs[p.ID] = p
	}
	media := map[string]map[string]any{}
	for _, m := range pg.Includes.Media {
		if k, _ := m["media_key"].(string); k != "" {
			media[k] = m
		}
	}
	polls := map[string]map[string]any{}
	for _, p := range pg.Includes.Polls {
		if k, _ := p["id"].(string); k != "" {
			polls[k] = p
		}
	}
	var b strings.Builder
	for i, p := range posts {
		if i > 0 {
			b.WriteByte('\n')
		}
		xRenderPost(&b, p, users, refs, media, polls)
	}
	b.WriteString(xPartial(pg.Errors))
	b.WriteString(xReadNote(len(posts)+len(pg.Includes.Tweets), len(pg.Includes.Users)))
	b.WriteString(xMore(pg.Meta.NextToken))
	return clipOutput(b.String())
}

func (s *xSession) renderUsers(pg *xPage, empty string) string {
	users := xList[xUser](pg.Data)
	if len(users) == 0 {
		return empty + xPartial(pg.Errors) + xReadNote(0, 0)
	}
	rows := make([][]any, 0, len(users))
	for _, u := range users {
		verified := ""
		if u.Verified {
			verified = "yes"
			if u.VerifiedType != "" && u.VerifiedType != "none" {
				verified = u.VerifiedType
			}
		}
		if u.Protected {
			verified = strings.TrimPrefix(verified+", protected", ", ")
		}
		pm := u.PublicMetrics
		rows = append(rows, []any{u.ID, "@" + u.Username, u.Name, xNum(pm["followers_count"]), xNum(pm["following_count"]), xNum(pm["tweet_count"]), verified, u.Location, strings.ReplaceAll(u.Description, "\n", " ")})
	}
	out := table([]string{"id", "username", "name", "followers", "following", "posts", "verified", "location", "bio"}, rows, false)
	return clipOutput(out + xPartial(pg.Errors) + xReadNote(len(pg.Includes.Tweets), len(users)) + xMore(pg.Meta.NextToken))
}

// xMapTable writes generic objects (lists, trends, DM events) as a table.
func xMapTable(items []map[string]any, cols []string) string {
	rows := make([][]any, 0, len(items))
	for _, it := range items {
		r := make([]any, len(cols))
		for i, c := range cols {
			switch v := it[c].(type) {
			case nil:
				r[i] = ""
			case float64:
				r[i] = xNum(v)
			case string:
				r[i] = v
			default:
				j, _ := json.Marshal(v)
				r[i] = string(j)
			}
		}
		rows = append(rows, r)
	}
	return table(cols, rows, false)
}

// ---- tools ----

// readMax is the number of results a read asks for: the call's, else the
// options', within what the endpoint accepts.
func (s *xSession) readMax(a args, lo int) string {
	n := a.integer("max_results", s.cfg.integer("maxResults", 10, 1, 100), 1, 100)
	if n < lo {
		n = lo
	}
	return strconv.Itoa(n)
}

// xPostsQuery is the query of a post listing.
func xPostsQuery(q url.Values) url.Values {
	q.Set("tweet.fields", xTweetFields)
	q.Set("expansions", "author_id")
	q.Set("user.fields", xAuthorFields)
	return q
}

func xCopy(a args, q url.Values, keys ...string) {
	for _, k := range keys {
		if v := strings.TrimSpace(a.str(k)); v != "" {
			q.Set(k, v)
		}
	}
}

func (s *xSession) listPosts(ctx context.Context, path string, q url.Values, empty string) (*Result, error) {
	var pg xPage
	if err := s.get(ctx, path, xPostsQuery(q), &pg); err != nil {
		return xToolErr(err)
	}
	return &Result{Text: s.renderPosts(&pg, empty)}, nil
}

func (s *xSession) listUsers(ctx context.Context, path string, q url.Values, empty string) (*Result, error) {
	q.Set("user.fields", xUserFields)
	var pg xPage
	if err := s.get(ctx, path, q, &pg); err != nil {
		return xToolErr(err)
	}
	return &Result{Text: s.renderUsers(&pg, empty)}, nil
}

func (s *xSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch name {
	case "whoami":
		u, err := s.whoami(ctx)
		if err != nil {
			return xToolErr(err)
		}
		return &Result{Text: clipOutput(xProfile(u) + xReadNote(0, 1))}, nil

	case "get_user":
		names, ids := xSplit(a.str("username")), xSplit(a.str("user_id"))
		var path string
		q := url.Values{"user.fields": {xUserFields}}
		switch {
		case len(ids) == 1 && len(names) == 0:
			if !xDigits(ids[0]) {
				return errResult("user_id must be numeric"), nil
			}
			path = "/2/users/" + ids[0]
		case len(ids) > 0:
			for _, id := range ids {
				if !xDigits(id) {
					return errResult("user_id must be numeric ids"), nil
				}
			}
			path = "/2/users"
			q.Set("ids", strings.Join(ids, ","))
		case len(names) == 1:
			h := xHandle(names[0])
			if !xHandleRe.MatchString(h) {
				return errResult("%q is not an X username", names[0]), nil
			}
			path = "/2/users/by/username/" + url.PathEscape(h)
		case len(names) > 1:
			hs := make([]string, len(names))
			for i, n := range names {
				hs[i] = xHandle(n)
			}
			path = "/2/users/by"
			q.Set("usernames", strings.Join(hs, ","))
		default:
			return errResult("username or user_id is required"), nil
		}
		if len(names) > 100 || len(ids) > 100 {
			return errResult("at most 100 accounts per call"), nil
		}
		var pg xPage
		if err := s.get(ctx, path, q, &pg); err != nil {
			return xToolErr(err)
		}
		users := xList[xUser](pg.Data)
		if len(users) == 1 {
			return &Result{Text: clipOutput(xProfile(&users[0]) + xPartial(pg.Errors) + xReadNote(0, 1))}, nil
		}
		return &Result{Text: s.renderUsers(&pg, "No such account.")}, nil

	case "search_users":
		query := strings.TrimSpace(a.str("query"))
		if query == "" {
			return errResult("query is required"), nil
		}
		q := url.Values{"query": {query}, "max_results": {s.readMax(a, 1)}}
		if t := a.str("pagination_token"); t != "" {
			q.Set("next_token", t)
		}
		return s.listUsers(ctx, "/2/users/search", q, "No account matches "+query+".")

	case "search_recent", "search_all":
		query := strings.TrimSpace(a.str("query"))
		if query == "" {
			return errResult("query is required"), nil
		}
		q := url.Values{"query": {query}, "max_results": {s.readMax(a, 10)}}
		xCopy(a, q, "sort_order", "start_time", "end_time", "since_id", "until_id")
		if t := a.str("pagination_token"); t != "" {
			q.Set("next_token", t)
		}
		path := "/2/tweets/search/recent"
		if name == "search_all" {
			path = "/2/tweets/search/all"
		}
		return s.listPosts(ctx, path, q, "No post matches "+query+".")

	case "count_posts":
		query := strings.TrimSpace(a.str("query"))
		if query == "" {
			return errResult("query is required"), nil
		}
		q := url.Values{"query": {query}, "granularity": {"day"}}
		xCopy(a, q, "granularity", "start_time", "end_time")
		path := "/2/tweets/counts/recent"
		if a.boolean("all") {
			path = "/2/tweets/counts/all"
		}
		var out struct {
			Data []struct {
				Start string `json:"start"`
				End   string `json:"end"`
				Count int    `json:"tweet_count"`
			} `json:"data"`
			Meta struct {
				Total int `json:"total_tweet_count"`
			} `json:"meta"`
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodGet, Path: path, Query: q, App: true}, "", &out); err != nil {
			return xToolErr(err)
		}
		rows := make([][]any, 0, len(out.Data))
		for _, d := range out.Data {
			rows = append(rows, []any{xWhen(d.Start), d.Count})
		}
		return &Result{Text: clipOutput(fmt.Sprintf("%s posts match %s.\n\n", thousands(out.Meta.Total), query) + table([]string{"from", "posts"}, rows, false))}, nil

	case "get_post":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		q := url.Values{
			"tweet.fields": {xTweetFields},
			"expansions":   {"author_id,referenced_tweets.id,referenced_tweets.id.author_id,attachments.media_keys,attachments.poll_ids"},
			"user.fields":  {xAuthorFields},
			"media.fields": {"type,url,preview_image_url,alt_text,duration_ms"},
			"poll.fields":  {"options,voting_status,end_datetime"},
		}
		var pg xPage
		if err := s.get(ctx, "/2/tweets/"+id, q, &pg); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: s.renderPosts(&pg, "Post "+id+" was not returned.")}, nil

	case "get_posts":
		ids, err := xPostIDs(a.strings("post_ids"))
		if err != nil {
			return errResult("%v", err), nil
		}
		return s.listPosts(ctx, "/2/tweets", url.Values{"ids": {strings.Join(ids, ",")}}, "None of these posts was returned.")

	case "user_posts", "mentions", "liked_posts":
		id, err := s.subject(ctx, a, true)
		if err != nil {
			return xToolErr(err)
		}
		lo, path := 5, "/2/users/"+id+"/tweets"
		switch name {
		case "mentions":
			path = "/2/users/" + id + "/mentions"
		case "liked_posts":
			path = "/2/users/" + id + "/liked_tweets"
		}
		q := url.Values{"max_results": {s.readMax(a, lo)}}
		xCopy(a, q, "pagination_token")
		if name != "liked_posts" {
			xCopy(a, q, "start_time", "end_time", "since_id")
		}
		if ex := a.strings("exclude"); len(ex) > 0 && name == "user_posts" {
			q.Set("exclude", strings.Join(ex, ","))
		}
		return s.listPosts(ctx, path, q, "No post.")

	case "home_timeline":
		id, err := s.me(ctx)
		if err != nil {
			return xToolErr(err)
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token", "start_time", "end_time")
		if ex := a.strings("exclude"); len(ex) > 0 {
			q.Set("exclude", strings.Join(ex, ","))
		}
		return s.listPosts(ctx, "/2/users/"+id+"/timelines/reverse_chronological", q, "The home timeline is empty.")

	case "post_metrics":
		ids, err := xPostIDs(a.strings("post_ids"))
		if err != nil {
			return errResult("%v", err), nil
		}
		q := url.Values{"ids": {strings.Join(ids, ",")}, "tweet.fields": {"created_at,author_id,public_metrics,non_public_metrics,organic_metrics"}, "expansions": {"author_id"}, "user.fields": {xAuthorFields}}
		var pg xPage
		note := ""
		if err := s.get(ctx, "/2/tweets", q, &pg); err != nil {
			var pe *ProviderError
			if !errors.As(err, &pe) || pe.Status < 400 || pe.Status >= 500 || pe.Status == 401 || pe.Status == 402 || pe.Status == 429 {
				return xToolErr(err)
			}
			// Private metrics exist only for the account's own posts of the
			// last 30 days: the public ones are still worth having.
			q.Set("tweet.fields", "created_at,author_id,public_metrics")
			pg = xPage{}
			if err := s.get(ctx, "/2/tweets", q, &pg); err != nil {
				return xToolErr(err)
			}
			note = "Public metrics only: private and organic metrics exist only for the connected account's own posts of the last 30 days.\n\n"
		}
		return &Result{Text: note + s.renderPosts(&pg, "None of these posts was returned.")}, nil

	case "post_analytics":
		ids, err := xPostIDs(a.strings("post_ids"))
		if err != nil {
			return errResult("%v", err), nil
		}
		end := time.Now().UTC().Truncate(time.Hour)
		start := end.Add(-7 * 24 * time.Hour)
		q := url.Values{"ids": {strings.Join(ids, ",")}, "start_time": {start.Format(time.RFC3339)}, "end_time": {end.Format(time.RFC3339)}, "granularity": {"total"},
			"analytics.fields": {"impressions,engagements,likes,retweets,replies,quote_tweets,bookmarks,url_clicks,user_profile_clicks,detail_expands,media_views,follows,shares"}}
		xCopy(a, q, "start_time", "end_time", "granularity")
		res, err := s.c.do(ctx, oauth1Request{Method: http.MethodGet, Path: "/2/tweets/analytics", Query: q})
		if err != nil {
			return xToolErr(err)
		}
		if res.Status >= 300 {
			return xToolErr(xFail(res.Status, res.Body, res.Header, "", s.c.scrub))
		}
		return &Result{Text: pretty(res.Body)}, nil

	case "liking_users", "reposted_by":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		path := "/2/tweets/" + id + "/liking_users"
		if name == "reposted_by" {
			path = "/2/tweets/" + id + "/retweeted_by"
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token")
		return s.listUsers(ctx, path, q, "Nobody yet.")

	case "quote_posts":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		q := url.Values{"max_results": {s.readMax(a, 10)}}
		xCopy(a, q, "pagination_token")
		return s.listPosts(ctx, "/2/tweets/"+id+"/quote_tweets", q, "No quote.")

	case "reposts_of_me":
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token")
		return s.listPosts(ctx, "/2/users/reposts_of_me", q, "None of the connected account's posts was reposted recently.")

	case "followers", "following":
		id, err := s.subject(ctx, a, true)
		if err != nil {
			return xToolErr(err)
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token")
		return s.listUsers(ctx, "/2/users/"+id+"/"+name, q, "None.")

	case "bookmarks":
		id, err := s.me(ctx)
		if err != nil {
			return xToolErr(err)
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token")
		return s.listPosts(ctx, "/2/users/"+id+"/bookmarks", q, "No bookmark.")

	case "muted_users", "blocked_users":
		id, err := s.me(ctx)
		if err != nil {
			return xToolErr(err)
		}
		path := "/2/users/" + id + "/muting"
		if name == "blocked_users" {
			path = "/2/users/" + id + "/blocking"
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token")
		return s.listUsers(ctx, path, q, "None.")

	case "lists":
		id, err := s.subject(ctx, a, true)
		if err != nil {
			return xToolErr(err)
		}
		kinds := map[string]string{"": "owned_lists", "owned": "owned_lists", "followed": "followed_lists", "memberships": "list_memberships", "pinned": "pinned_lists"}
		seg, ok := kinds[a.str("kind")]
		if !ok {
			return errResult("kind is owned, followed, memberships or pinned"), nil
		}
		q := url.Values{"list.fields": {xListFields}}
		if seg != "pinned_lists" {
			q.Set("max_results", s.readMax(a, 1))
			xCopy(a, q, "pagination_token")
		}
		var out struct {
			Data []map[string]any `json:"data"`
			Meta struct {
				NextToken string `json:"next_token"`
			} `json:"meta"`
		}
		if err := s.get(ctx, "/2/users/"+id+"/"+seg, q, &out); err != nil {
			return xToolErr(err)
		}
		if len(out.Data) == 0 {
			return &Result{Text: "No list."}, nil
		}
		return &Result{Text: clipOutput(xMapTable(out.Data, []string{"id", "name", "member_count", "follower_count", "private", "description"}) + "\nRead from X: " + plural(len(out.Data), "list", "lists") + " (billed to your X developer account)." + xMore(out.Meta.NextToken))}, nil

	case "list_posts", "list_members":
		lid := strings.TrimSpace(a.str("list_id"))
		if !xDigits(lid) {
			return errResult("list_id must be a numeric list id"), nil
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}}
		xCopy(a, q, "pagination_token")
		if name == "list_members" {
			return s.listUsers(ctx, "/2/lists/"+lid+"/members", q, "The list has no member.")
		}
		return s.listPosts(ctx, "/2/lists/"+lid+"/tweets", q, "No post in this list.")

	case "list_dm_events", "get_dm_conversation":
		path := "/2/dm_events"
		if name == "get_dm_conversation" {
			if cid := strings.TrimSpace(a.str("conversation_id")); cid != "" {
				if strings.ContainsAny(cid, "/?#") {
					return errResult("conversation_id is not valid"), nil
				}
				path = "/2/dm_conversations/" + url.PathEscape(cid) + "/dm_events"
			} else {
				uid, err := s.subject(ctx, a, false)
				if err != nil {
					return xToolErr(err)
				}
				path = "/2/dm_conversations/with/" + uid + "/dm_events"
			}
		}
		q := url.Values{"max_results": {s.readMax(a, 1)}, "dm_event.fields": {"id,text,event_type,created_at,sender_id,dm_conversation_id,attachments,referenced_tweets"}, "expansions": {"sender_id"}, "user.fields": {"name,username"}}
		xCopy(a, q, "pagination_token")
		if et := a.strings("event_types"); len(et) > 0 {
			q.Set("event_types", strings.Join(et, ","))
		}
		var out struct {
			Data     []map[string]any `json:"data"`
			Includes struct {
				Users []xUser `json:"users"`
			} `json:"includes"`
			Meta struct {
				NextToken string `json:"next_token"`
			} `json:"meta"`
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodGet, Path: path, Query: q}, "dm", &out); err != nil {
			return xToolErr(err)
		}
		if len(out.Data) == 0 {
			return &Result{Text: "No message."}, nil
		}
		users := map[string]xUser{}
		for _, u := range out.Includes.Users {
			users[u.ID] = u
		}
		var b strings.Builder
		for _, e := range out.Data {
			sender, _ := e["sender_id"].(string)
			fmt.Fprintf(&b, "%v · %v · %s · conversation %v", e["id"], xWhen(fmt.Sprint(e["created_at"])), xWho(sender, users), e["dm_conversation_id"])
			if t, _ := e["event_type"].(string); t != "" && t != "MessageCreate" {
				b.WriteString(" · " + t)
			}
			b.WriteByte('\n')
			if t, _ := e["text"].(string); t != "" {
				b.WriteString(xIndent(t) + "\n")
			}
		}
		b.WriteString("\nRead from X: " + plural(len(out.Data), "message", "messages") + " (billed to your X developer account).")
		b.WriteString(xMore(out.Meta.NextToken))
		return &Result{Text: clipOutput(b.String())}, nil

	case "trends":
		if w := a.integer("woeid", 0, 0, 1<<31-1); w > 0 {
			q := url.Values{"max_trends": {strconv.Itoa(a.integer("max_trends", 20, 1, 50))}, "trend.fields": {"trend_name,tweet_count"}}
			var out struct {
				Data []map[string]any `json:"data"`
			}
			if err := s.call(ctx, oauth1Request{Method: http.MethodGet, Path: "/2/trends/by/woeid/" + strconv.Itoa(w), Query: q, App: true}, "", &out); err != nil {
				return xToolErr(err)
			}
			if len(out.Data) == 0 {
				return &Result{Text: "No trend for this place."}, nil
			}
			return &Result{Text: clipOutput(xMapTable(out.Data, []string{"trend_name", "tweet_count"}))}, nil
		}
		var out struct {
			Data []map[string]any `json:"data"`
		}
		if err := s.get(ctx, "/2/users/personalized_trends", url.Values{"personalized_trend.fields": {"category,post_count,trend_name,trending_since"}}, &out); err != nil {
			return xToolErr(err)
		}
		if len(out.Data) == 0 {
			return &Result{Text: "No trend."}, nil
		}
		return &Result{Text: clipOutput(xMapTable(out.Data, []string{"trend_name", "category", "post_count", "trending_since"}))}, nil

	case "usage":
		res, err := s.c.do(ctx, oauth1Request{Method: http.MethodGet, Path: "/2/usage/credits", App: true})
		if err != nil {
			return xToolErr(err)
		}
		if res.Status >= 300 {
			return xToolErr(xFail(res.Status, res.Body, res.Header, "", s.c.scrub))
		}
		return &Result{Text: "Credit balance of the X developer account (USD):\n" + pretty(res.Body)}, nil

	case "post":
		return s.publish(ctx, a)
	case "thread":
		return s.thread(ctx, a)

	case "delete_post":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodDelete, Path: "/2/tweets/" + id}, "write", nil); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: "Deleted post " + id + "."}, nil

	case "like", "repost", "bookmark":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		me, err := s.me(ctx)
		if err != nil {
			return xToolErr(err)
		}
		seg := map[string]string{"like": "likes", "repost": "retweets", "bookmark": "bookmarks"}[name]
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/users/" + me + "/" + seg, JSON: map[string]string{"tweet_id": id}}, "write", nil); err != nil {
			return xToolErr(err)
		}
		done := map[string]string{"like": "Liked", "repost": "Reposted", "bookmark": "Bookmarked"}[name]
		return &Result{Text: done + " post " + id + "."}, nil

	case "unlike", "unrepost", "remove_bookmark":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		me, err := s.me(ctx)
		if err != nil {
			return xToolErr(err)
		}
		seg := map[string]string{"unlike": "likes", "unrepost": "retweets", "remove_bookmark": "bookmarks"}[name]
		if err := s.call(ctx, oauth1Request{Method: http.MethodDelete, Path: "/2/users/" + me + "/" + seg + "/" + id}, "write", nil); err != nil {
			return xToolErr(err)
		}
		done := map[string]string{"unlike": "Removed the like on", "unrepost": "Undid the repost of", "remove_bookmark": "Removed the bookmark on"}[name]
		return &Result{Text: done + " post " + id + "."}, nil

	case "follow", "mute", "block", "unfollow", "unmute", "unblock":
		target, err := s.subject(ctx, a, false)
		if err != nil {
			return xToolErr(err)
		}
		me, err := s.me(ctx)
		if err != nil {
			return xToolErr(err)
		}
		seg := map[string]string{"follow": "following", "unfollow": "following", "mute": "muting", "unmute": "muting", "block": "blocking", "unblock": "blocking"}[name]
		who := strings.TrimSpace(a.str("username"))
		if who == "" {
			who = "user " + target
		} else {
			who = "@" + xHandle(who)
		}
		if strings.HasPrefix(name, "un") {
			if err := s.call(ctx, oauth1Request{Method: http.MethodDelete, Path: "/2/users/" + me + "/" + seg + "/" + target}, "write", nil); err != nil {
				return xToolErr(err)
			}
			done := map[string]string{"unfollow": "Unfollowed", "unmute": "Unmuted", "unblock": "Unblocked"}[name]
			return &Result{Text: done + " " + who + "."}, nil
		}
		var out struct {
			Data struct {
				Pending bool `json:"pending_follow"`
			} `json:"data"`
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/users/" + me + "/" + seg, JSON: map[string]string{"target_user_id": target}}, "write", &out); err != nil {
			return xToolErr(err)
		}
		if name == "follow" && out.Data.Pending {
			return &Result{Text: who + " is protected: a follow request was sent."}, nil
		}
		done := map[string]string{"follow": "Now following", "mute": "Muted", "block": "Blocked"}[name]
		return &Result{Text: done + " " + who + "."}, nil

	case "send_dm":
		return s.sendDM(ctx, a)

	case "create_list":
		listName := strings.TrimSpace(a.str("name"))
		if listName == "" {
			return errResult("name is required"), nil
		}
		body := map[string]any{"name": listName}
		if d := a.str("description"); d != "" {
			body["description"] = d
		}
		if _, ok := a["private"]; ok {
			body["private"] = a.boolean("private")
		}
		var out struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/lists", JSON: body}, "write", &out); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: fmt.Sprintf("Created the list %q (id %s).", listName, out.Data.ID)}, nil

	case "update_list", "delete_list":
		lid := strings.TrimSpace(a.str("list_id"))
		if !xDigits(lid) {
			return errResult("list_id must be a numeric list id"), nil
		}
		if name == "delete_list" {
			if err := s.call(ctx, oauth1Request{Method: http.MethodDelete, Path: "/2/lists/" + lid}, "write", nil); err != nil {
				return xToolErr(err)
			}
			return &Result{Text: "Deleted list " + lid + "."}, nil
		}
		body := map[string]any{}
		for _, k := range []string{"name", "description"} {
			if v, ok := a[k]; ok && string(v) != "null" {
				body[k] = a.str(k)
			}
		}
		if _, ok := a["private"]; ok {
			body["private"] = a.boolean("private")
		}
		if len(body) == 0 {
			return errResult("give name, description or private"), nil
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodPut, Path: "/2/lists/" + lid, JSON: body}, "write", nil); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: "Updated list " + lid + "."}, nil

	case "add_list_member", "remove_list_member":
		lid := strings.TrimSpace(a.str("list_id"))
		if !xDigits(lid) {
			return errResult("list_id must be a numeric list id"), nil
		}
		uid, err := s.subject(ctx, a, false)
		if err != nil {
			return xToolErr(err)
		}
		if name == "add_list_member" {
			if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/lists/" + lid + "/members", JSON: map[string]string{"user_id": uid}}, "write", nil); err != nil {
				return xToolErr(err)
			}
			return &Result{Text: "Added user " + uid + " to list " + lid + "."}, nil
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodDelete, Path: "/2/lists/" + lid + "/members/" + uid}, "write", nil); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: "Removed user " + uid + " from list " + lid + "."}, nil

	case "hide_reply":
		id, err := xPostID(a.str("post_id"))
		if err != nil {
			return errResult("%v", err), nil
		}
		hidden := true
		if _, ok := a["hidden"]; ok {
			hidden = a.boolean("hidden")
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodPut, Path: "/2/tweets/" + id + "/hidden", JSON: map[string]bool{"hidden": hidden}}, "write", nil); err != nil {
			return xToolErr(err)
		}
		if hidden {
			return &Result{Text: "Hid reply " + id + "."}, nil
		}
		return &Result{Text: "Reply " + id + " is visible again."}, nil

	case "api_request":
		return s.apiRequest(ctx, a)
	}
	return nil, ErrUnknownTool
}

func xProfile(u *xUser) string {
	var b strings.Builder
	fmt.Fprintf(&b, "@%s (%s), id %s\n", u.Username, u.Name, u.ID)
	if u.Description != "" {
		b.WriteString(xIndent(u.Description) + "\n")
	}
	var facts []string
	pm := u.PublicMetrics
	for _, f := range [][2]string{{"followers_count", "followers"}, {"following_count", "following"}, {"tweet_count", "posts"}, {"listed_count", "listed"}, {"like_count", "likes"}} {
		if v, ok := pm[f[0]]; ok {
			facts = append(facts, xNum(v)+" "+f[1])
		}
	}
	if len(facts) > 0 {
		b.WriteString(strings.Join(facts, " · ") + "\n")
	}
	var more []string
	if u.Location != "" {
		more = append(more, "location: "+u.Location)
	}
	if u.Verified {
		v := "verified"
		if u.VerifiedType != "" && u.VerifiedType != "none" {
			v += " (" + u.VerifiedType + ")"
		}
		more = append(more, v)
	}
	if u.Protected {
		more = append(more, "protected")
	}
	if u.CreatedAt != "" {
		more = append(more, "joined "+xWhen(u.CreatedAt))
	}
	if len(more) > 0 {
		b.WriteString(strings.Join(more, " · ") + "\n")
	}
	return b.String()
}

// xSplit reads "a, b,c" as a list.
func xSplit(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---- publishing ----

// xPostLink is a published post's address.
func (s *xSession) postLink(id string) string {
	s.mu.Lock()
	acct := s.account
	s.mu.Unlock()
	if acct != "" {
		return "https://x.com/" + acct + "/status/" + id
	}
	return "https://x.com/i/status/" + id
}

// createPost sends POST /2/tweets once.
func (s *xSession) createPost(ctx context.Context, body map[string]any) (string, error) {
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/tweets", JSON: body}, "write", &out); err != nil {
		return "", err
	}
	if out.Data.ID == "" {
		return "", &ProviderError{Kind: ErrKindTransient, Msg: "X did not return the new post's id; check the account before posting again"}
	}
	return out.Data.ID, nil
}

// mediaIDs uploads the media links of a call, in order.
func (s *xSession) mediaIDs(ctx context.Context, a args) ([]string, error) {
	urls := a.strings("media_urls")
	if len(urls) == 0 {
		return nil, nil
	}
	if len(urls) > 4 {
		return nil, errors.New("at most 4 media per post")
	}
	alts := a.strings("alt_texts")
	ids := make([]string, 0, len(urls))
	for i, u := range urls {
		alt := ""
		if i < len(alts) {
			alt = alts[i]
		}
		id, err := s.upload(ctx, u, alt, false)
		if err != nil {
			return nil, fmt.Errorf("media %d: %w", i+1, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *xSession) publish(ctx context.Context, a args) (*Result, error) {
	text := a.str("text")
	body := map[string]any{"text": text}
	if r := strings.TrimSpace(a.str("reply_to")); r != "" {
		id, err := xPostID(r)
		if err != nil {
			return errResult("reply_to: %v", err), nil
		}
		body["reply"] = map[string]any{"in_reply_to_tweet_id": id}
	}
	if r := strings.TrimSpace(a.str("quote")); r != "" {
		id, err := xPostID(r)
		if err != nil {
			return errResult("quote: %v", err), nil
		}
		body["quote_tweet_id"] = id
	}
	if raw, ok := a["poll"]; ok && string(raw) != "null" {
		var p struct {
			Options  []string `json:"options"`
			Duration int      `json:"duration_minutes"`
		}
		if json.Unmarshal(raw, &p) != nil || len(p.Options) < 2 || len(p.Options) > 4 {
			return errResult("poll needs 2 to 4 options"), nil
		}
		if p.Duration == 0 {
			p.Duration = 1440
		}
		if p.Duration < 5 || p.Duration > 10080 {
			return errResult("poll duration_minutes is 5 to 10080"), nil
		}
		body["poll"] = map[string]any{"options": p.Options, "duration_minutes": p.Duration}
	}
	if rs := strings.TrimSpace(a.str("reply_settings")); rs != "" {
		body["reply_settings"] = rs
	}
	if strings.TrimSpace(text) == "" && len(a.strings("media_urls")) == 0 {
		return errResult("text is required"), nil
	}
	ids, err := s.mediaIDs(ctx, a)
	if err != nil {
		return xToolErr(fmt.Errorf("nothing was posted: %w", err))
	}
	if len(ids) > 0 {
		body["media"] = map[string]any{"media_ids": ids}
	}
	id, err := s.createPost(ctx, body)
	if err != nil {
		return xToolErr(err)
	}
	msg := "Posted " + id + ": " + s.postLink(id)
	if len(ids) > 0 {
		msg += " (with " + plural(len(ids), "media", "media") + ")"
	}
	return &Result{Text: msg}, nil
}

func (s *xSession) thread(ctx context.Context, a args) (*Result, error) {
	texts := a.strings("texts")
	if len(texts) < 2 || len(texts) > 25 {
		return errResult("texts needs 2 to 25 posts"), nil
	}
	for i, t := range texts {
		if strings.TrimSpace(t) == "" {
			return errResult("post %d of the thread is empty", i+1), nil
		}
	}
	prev := ""
	if r := strings.TrimSpace(a.str("reply_to")); r != "" {
		id, err := xPostID(r)
		if err != nil {
			return errResult("reply_to: %v", err), nil
		}
		prev = id
	}
	ids, err := s.mediaIDs(ctx, a)
	if err != nil {
		return xToolErr(fmt.Errorf("nothing was posted: %w", err))
	}
	var posted []string
	for i, t := range texts {
		body := map[string]any{"text": t}
		if prev != "" {
			body["reply"] = map[string]any{"in_reply_to_tweet_id": prev}
		}
		if i == 0 && len(ids) > 0 {
			body["media"] = map[string]any{"media_ids": ids}
		}
		id, err := s.createPost(ctx, body)
		if err != nil {
			if len(posted) == 0 {
				return xToolErr(err)
			}
			return errResult("Posted %d of %d (%s), then post %d failed: %v. Not retried: continue with reply_to=%s for the rest.", len(posted), len(texts), strings.Join(posted, ", "), i+1, err, prev), nil
		}
		posted = append(posted, id)
		prev = id
	}
	return &Result{Text: fmt.Sprintf("Posted a thread of %d: %s (first: %s)", len(posted), strings.Join(posted, ", "), s.postLink(posted[0]))}, nil
}

func (s *xSession) sendDM(ctx context.Context, a args) (*Result, error) {
	text := a.str("text")
	if strings.TrimSpace(text) == "" {
		return errResult("text is required"), nil
	}
	var path string
	if cid := strings.TrimSpace(a.str("conversation_id")); cid != "" {
		if strings.ContainsAny(cid, "/?#") {
			return errResult("conversation_id is not valid"), nil
		}
		path = "/2/dm_conversations/" + url.PathEscape(cid) + "/messages"
	} else {
		uid, err := s.subject(ctx, a, false)
		if err != nil {
			return xToolErr(err)
		}
		path = "/2/dm_conversations/with/" + uid + "/messages"
	}
	body := map[string]any{"text": text}
	if mu := strings.TrimSpace(a.str("media_url")); mu != "" {
		id, err := s.upload(ctx, mu, "", true)
		if err != nil {
			return xToolErr(fmt.Errorf("nothing was sent: %w", err))
		}
		body["attachments"] = []map[string]string{{"media_id": id}}
	}
	var out struct {
		Data struct {
			ConversationID string `json:"dm_conversation_id"`
			EventID        string `json:"dm_event_id"`
		} `json:"data"`
	}
	if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: path, JSON: body}, "dm", &out); err != nil {
		return xToolErr(err)
	}
	return &Result{Text: fmt.Sprintf("Sent (message %s in conversation %s).", out.Data.EventID, out.Data.ConversationID)}, nil
}

// ---- media ----

const (
	xChunk       = 4 << 20   // APPEND segment (X: at most 5 MB recommended)
	xMaxImage    = 5 << 20   // tweet_image, dm_image
	xMaxGIF      = 15 << 20  // tweet_gif, dm_gif
	xMaxVideo    = 512 << 20 // what Exorails relays (X takes more)
	xMaxBuffered = 64 << 20  // a file whose size is not announced is read first
)

// xMediaTypes are the types X's upload accepts, by kind.
var xMediaTypes = map[string]string{
	"image/jpeg": "image", "image/png": "image", "image/webp": "image", "image/bmp": "image", "image/tiff": "image",
	"image/gif": "gif",
	"video/mp4": "video", "video/quicktime": "video", "video/webm": "video", "video/mp2t": "video",
}

// upload fetches a public link through the dialer (no credentials) and
// relays it to X's v2 chunked upload: initialize, append, finalize, then
// status until X has processed it. Returns the media id.
func (s *xSession) upload(ctx context.Context, link, alt string, dm bool) (string, error) {
	link = strings.TrimSpace(link)
	if !hasHTTPScheme(link) {
		return "", errors.New("a media link must be an https URL")
	}
	u, err := s.g.ValidateURL(link)
	if err != nil {
		return "", errors.New("the media link was refused (public https addresses only)")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("the media link is not valid")
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	res, err := s.media.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		return "", errors.New("the media link could not be fetched")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the media link answered %d", res.StatusCode)
	}
	br := bufio.NewReaderSize(res.Body, 64<<10)
	head, _ := br.Peek(512)
	mediaType := http.DetectContentType(head)
	if _, ok := xMediaTypes[mediaType]; !ok {
		ct, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		mediaType = strings.ToLower(ct)
	}
	kind, ok := xMediaTypes[mediaType]
	if !ok {
		return "", fmt.Errorf("unsupported media type %q (JPEG, PNG, WebP, GIF, MP4, MOV)", mediaType)
	}
	limit, category := int64(xMaxImage), "tweet_image"
	switch kind {
	case "gif":
		limit, category = xMaxGIF, "tweet_gif"
	case "video":
		limit, category = xMaxVideo, "tweet_video"
	}
	if dm {
		category = "dm_" + strings.TrimPrefix(category, "tweet_")
	}
	var body io.Reader
	size := res.ContentLength
	switch {
	case size > limit:
		return "", fmt.Errorf("the %s is %d MB; the limit is %d MB", kind, size>>20, limit>>20)
	case size > 0:
		body = io.LimitReader(br, size)
	default:
		buffered := min(limit, int64(xMaxBuffered))
		data, err := io.ReadAll(io.LimitReader(br, buffered+1))
		if err != nil {
			return "", errors.New("the media link could not be read")
		}
		if int64(len(data)) > buffered {
			return "", fmt.Errorf("the %s is larger than %d MB, or its server does not give its size", kind, buffered>>20)
		}
		size, body = int64(len(data)), bytes.NewReader(data)
	}
	if size == 0 {
		return "", errors.New("the media link is empty")
	}

	var init struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/media/upload/initialize", JSON: map[string]any{"media_type": mediaType, "total_bytes": size, "media_category": category}}, "write", &init); err != nil {
		return "", err
	}
	id := init.Data.ID
	if !xDigits(id) {
		return "", &ProviderError{Kind: ErrKindTransient, Msg: "X did not open an upload"}
	}
	buf := make([]byte, xChunk)
	var sent int64
	for seg := 0; ; seg++ {
		n, rerr := io.ReadFull(body, buf)
		if n > 0 {
			var mp bytes.Buffer
			w := multipart.NewWriter(&mp)
			_ = w.WriteField("segment_index", strconv.Itoa(seg))
			part, _ := w.CreateFormFile("media", "media")
			_, _ = part.Write(buf[:n])
			_ = w.Close()
			if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/media/upload/" + id + "/append", Body: mp.Bytes(), ContentType: w.FormDataContentType()}, "write", nil); err != nil {
				return "", err
			}
			sent += int64(n)
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return "", cerr
			}
			return "", errors.New("the media link stopped sending")
		}
	}
	if sent != size {
		return "", errors.New("the media link sent fewer bytes than it announced")
	}
	var fin xMediaState
	if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/media/upload/" + id + "/finalize"}, "write", &fin); err != nil {
		return "", err
	}
	for state := fin.Data.Processing; state != nil && state.State != "succeeded"; {
		if state.State == "failed" {
			msg := "X could not process the media"
			if state.Error != nil && state.Error.Message != "" {
				msg += ": " + state.Error.Message
			}
			return "", &ProviderError{Kind: ErrKindInvalid, Msg: msg}
		}
		wait := time.Duration(state.CheckAfter) * time.Second
		if wait < time.Second {
			wait = time.Second
		}
		if wait > 10*time.Second {
			wait = 10 * time.Second
		}
		if err := s.sleep(ctx, wait); err != nil {
			return "", err
		}
		var st xMediaState
		if err := s.get(ctx, "/2/media/upload", url.Values{"command": {"STATUS"}, "media_id": {id}}, &st); err != nil {
			return "", err
		}
		state = st.Data.Processing
	}
	if alt = strings.TrimSpace(alt); alt != "" && kind != "video" {
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: "/2/media/metadata", JSON: map[string]any{"id": id, "metadata": map[string]any{"alt_text": map[string]string{"text": cutBytes(alt, 1000)}}}}, "write", nil); err != nil {
			return "", err
		}
	}
	return id, nil
}

type xMediaState struct {
	Data struct {
		ID         string `json:"id"`
		Processing *struct {
			State      string `json:"state"`
			CheckAfter int    `json:"check_after_secs"`
			Error      *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"processing_info"`
	} `json:"data"`
}

// ---- api_request ----

var xPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@%/-]*$`)

// xCleanPath accepts a path on the API host: never a URL, a query or a
// way out of the API's paths.
func xCleanPath(p string, prefixes ...string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path is required")
	}
	if strings.Contains(p, "://") || strings.HasPrefix(p, "//") || !strings.HasPrefix(p, "/") {
		return "", errors.New("give a path on the API host, like " + prefixes[0] + "…; full URLs are refused")
	}
	if strings.Contains(p, "..") || !xPathRe.MatchString(p) {
		return "", errors.New("the path has characters that are not allowed (put parameters in query, not in the path)")
	}
	for _, pre := range prefixes {
		if strings.HasPrefix(p, pre) {
			return p, nil
		}
	}
	return "", fmt.Errorf("the path must start with %s", strings.Join(prefixes, " or "))
}

// xQuery turns the agent's query object into parameters: arrays are
// comma-separated, as X takes them.
func xQuery(raw json.RawMessage) (url.Values, error) {
	q := url.Values{}
	if len(raw) == 0 || string(raw) == "null" {
		return q, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, errors.New("query must be an object of parameters")
	}
	for k, v := range m {
		switch x := v.(type) {
		case nil:
		case string:
			q.Set(k, x)
		case float64:
			q.Set(k, strconv.FormatFloat(x, 'f', -1, 64))
		case bool:
			q.Set(k, strconv.FormatBool(x))
		case []any:
			parts := make([]string, 0, len(x))
			for _, e := range x {
				parts = append(parts, fmt.Sprint(e))
			}
			q.Set(k, strings.Join(parts, ","))
		default:
			j, _ := json.Marshal(x)
			q.Set(k, string(j))
		}
	}
	return q, nil
}

// xRawRequest is the request of an api_request call, before it is sent.
type xRawRequest struct {
	req  oauth1Request
	body any // the decoded JSON body, for the spending guard of X Ads
}

func xBuildRequest(a args, prefixes ...string) (*xRawRequest, error) {
	method := strings.ToUpper(strings.TrimSpace(a.str("method")))
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		return nil, errors.New("method is GET, POST, PUT or DELETE")
	}
	path, err := xCleanPath(a.str("path"), prefixes...)
	if err != nil {
		return nil, err
	}
	q, err := xQuery(a["query"])
	if err != nil {
		return nil, err
	}
	r := &xRawRequest{req: oauth1Request{Method: method, Path: path, Query: q}}
	if raw, ok := a["body"]; ok && string(raw) != "null" {
		var body any
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, errors.New("body must be JSON")
		}
		// A body given as a JSON string holding JSON is taken as that JSON.
		if s, ok := body.(string); ok {
			if json.Unmarshal([]byte(s), &body) != nil {
				return nil, errors.New("body must be a JSON object or array")
			}
		}
		r.body, r.req.JSON = body, body
	}
	if raw, ok := a["form"]; ok && string(raw) != "null" {
		if r.req.JSON != nil {
			return nil, errors.New("give body or form, not both")
		}
		form, err := xQuery(raw)
		if err != nil {
			return nil, errors.New("form must be an object of parameters")
		}
		r.req.Form = form
	}
	if method == http.MethodGet && (r.req.JSON != nil || r.req.Form != nil) {
		return nil, errors.New("a GET has no body: put the parameters in query")
	}
	return r, nil
}

// xRawResult writes an api_request answer: its status and its JSON.
func xRawResult(res *oauth1Response, need string, scrub func(string) string) *Result {
	if res.Status >= 300 {
		pe := xFail(res.Status, res.Body, res.Header, need, scrub)
		return errResult("%v\n\n%s", pe, scrub(pretty(res.Body)))
	}
	text := fmt.Sprintf("HTTP %d", res.Status)
	if rem := res.Header.Get("x-rate-limit-remaining"); rem != "" {
		text += " · rate limit remaining " + rem
	}
	if len(bytes.TrimSpace(res.Body)) > 0 {
		text += "\n" + scrub(pretty(res.Body))
	}
	if res.Truncated {
		text += "\n… the answer was cut at 200 KB"
	}
	return &Result{Text: clipOutput(text)}
}

func (s *xSession) apiRequest(ctx context.Context, a args) (*Result, error) {
	r, err := xBuildRequest(a, "/2/", "/1.1/")
	if err != nil {
		return errResult("%v", err), nil
	}
	switch strings.ToLower(strings.TrimSpace(a.str("auth"))) {
	case "", "user":
	case "app":
		r.req.App = true
	default:
		return errResult("auth is user or app"), nil
	}
	need := ""
	if r.req.Method != http.MethodGet {
		need = "write"
	}
	if strings.Contains(r.req.Path, "dm_") {
		need = "dm"
	}
	res, err := s.c.do(ctx, r.req)
	if err != nil {
		return xToolErr(err)
	}
	return xRawResult(res, need, s.c.scrub), nil
}

// ---- errors ----

// xErrBody is an error answer of the X API (problem details, or the v1.1
// and Ads API errors list).
type xErrBody struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Type     string `json:"type"`
	Reason   string `json:"reason"`
	Required string `json:"required_enrollment"`
	Errors   []struct {
		Code      any    `json:"code"`
		Message   string `json:"message"`
		Title     string `json:"title"`
		Detail    string `json:"detail"`
		Type      string `json:"type"`
		Parameter string `json:"parameter"`
	} `json:"errors"`
}

// xFail turns a non-2xx answer of the X API or the X Ads API into an error
// a person can act on. need is what the call needed from the app: "write",
// "dm", "ads" or "" (a read).
func xFail(status int, body []byte, hdr http.Header, need string, scrub func(string) string) *ProviderError {
	var e xErrBody
	_ = json.Unmarshal(body, &e)
	var details, codes []string
	add := func(s string) {
		s = strings.TrimSpace(urlInText.ReplaceAllString(s, "<url>"))
		if s != "" && !xContains(details, s) {
			details = append(details, s)
		}
	}
	add(e.Detail)
	if e.Detail == "" {
		add(e.Title)
	}
	for _, x := range e.Errors {
		code := ""
		switch c := x.Code.(type) {
		case string:
			code = c
		case float64:
			code = strconv.Itoa(int(c))
		}
		if code != "" {
			codes = append(codes, code)
		}
		msg := x.Message
		if msg == "" {
			msg = x.Detail
		}
		if msg == "" {
			msg = x.Title
		}
		if x.Parameter != "" {
			msg += " (" + x.Parameter + ")"
		}
		if code != "" && !xDigits(code) {
			msg = code + ": " + msg
		}
		add(msg)
	}
	detail := cutBytes(scrub(strings.Join(details, "; ")), maxErrorMessage)
	if detail == "" && len(bytes.TrimSpace(body)) > 0 && body[0] != '{' && body[0] != '<' {
		detail = cutBytes(scrub(errorMessage(body)), maxErrorMessage)
	}
	low := strings.ToLower(detail + " " + e.Type + " " + e.Title + " " + e.Reason + " " + strings.Join(codes, " "))
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, strings.ToLower(s)) {
				return true
			}
		}
		return false
	}
	pe := &ProviderError{Status: status, Reason: strings.Join(codes, ",")}
	with := func(msg string) string {
		if detail != "" {
			return msg + " X said: " + detail
		}
		return msg
	}
	switch {
	case status == http.StatusUnauthorized:
		pe.Kind = ErrKindAuth
		pe.Msg = "X refused the keys: the API key, API key secret, access token or access token secret is wrong, or was regenerated or revoked. Regenerate them in the " + xKeysPage + " and update this credential in Exorails."
	case status == http.StatusPaymentRequired || has("creditsdepleted", "/problems/credits", "does not have any credits"):
		pe.Kind = ErrKindInvalid
		pe.Msg = "the X developer account behind these keys has no credits left. Buy credits in the X developer console (console.x.com → Billing → Credits) or turn on auto-recharge: every X API call is billed to that account."
	case status == http.StatusTooManyRequests && has("usage-capped", "usagecap"):
		pe.Kind = ErrKindDailyQuota
		pe.Msg = with("the X developer account reached its usage cap or its spending limit. Raise the limit in the X developer console (Billing), or wait for the next billing cycle.")
	case status == http.StatusTooManyRequests:
		pe.Kind = ErrKindThrottle
		pe.Msg = "X's rate limit for this endpoint is used up"
		if at, wait := xRateReset(hdr, time.Now()); !at.IsZero() {
			pe.RetryAfter = wait
			pe.Msg += fmt.Sprintf("; it resets at %s UTC (in %s). Calls before then fail the same way.", at.Format("15:04"), xMinutes(wait))
		} else {
			pe.Msg += "; wait a few minutes before calling it again."
		}
	case status == http.StatusForbidden:
		pe.Kind = ErrKindDenied
		pe.Msg = xForbidden(has, need, e.Required, detail)
	case status == http.StatusNotFound:
		pe.Kind = ErrKindNotFound
		pe.Msg = with("X has no such item, or it was deleted or is not visible to this account.")
	case status >= 500:
		pe.Kind = ErrKindTransient
		pe.Msg = fmt.Sprintf("X is not answering properly right now (%d); try again in a few minutes.", status)
	default:
		pe.Kind = ErrKindInvalid
		pe.Msg = with("X rejected the request.")
	}
	return pe
}

// xForbidden says why X refused a call with these keys, and what to change.
func xForbidden(has func(...string) bool, need, required, detail string) string {
	said := ""
	if detail != "" {
		said = " X said: " + detail
	}
	perm := "\"Read and write\""
	if need == "dm" {
		perm = "\"Read and write and Direct message\""
	}
	fix := " In the X developer console open your app → User authentication settings → App permissions, choose " + perm + ", save, then regenerate the access token and secret (Keys and tokens: a token keeps the permissions it was made with) and update this credential in Exorails."
	switch {
	case has("unauthorized_client_application"):
		return "this X app is not approved for the Ads API. Apply for Ads API access for the app (X's Ads API access form, linked from docs.x.com → X Ads API → Getting started); once it is approved, regenerate the access token and secret and update this credential." + said
	case has("readonly_client_application", "oauth1-permissions", "app permissions", "not allowed to access or delete your direct messages", "not permitted to perform this action with oauth1"):
		return "the X app's permissions do not allow this." + fix + said
	case has("account_not_found"):
		return "this ad account was not found, or the X account of the access token has no access to it (ads.x.com → the ad account → Edit access to account)." + said
	case has("client-not-enrolled", "client-forbidden", "client forbidden"):
		msg := "this endpoint is not part of the X developer account's access"
		if required != "" {
			msg += " (it needs: " + required + ")"
		}
		return msg + "; check the app is in a project of the developer account and that the account has credits." + said
	case has("recipient", "not messageable", "cannot send messages", "cannot be sent", "you cannot send"):
		return "X refused the message: the recipient does not accept direct messages from this account." + said
	case need == "ads":
		return "X Ads refused this: the X account of the access token may lack the role it needs on the ad account (an Ad manager or Account administrator can change campaigns; ads.x.com → Edit access to account)." + said
	case need == "write" || need == "dm":
		return "X refused this action. If the app's permissions are Read only, that is why:" + fix + said
	}
	return "X refused this request." + said
}

// xRateReset reads when a rate limit resets: the ad account's limit when
// the Ads API gives one, else the user's.
func xRateReset(hdr http.Header, now time.Time) (time.Time, time.Duration) {
	for _, h := range []string{"x-account-rate-limit-reset", "x-rate-limit-reset"} {
		if v := strings.TrimSpace(hdr.Get(h)); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				at := time.Unix(n, 0).UTC()
				wait := at.Sub(now)
				if wait < 0 {
					wait = 0
				}
				return at, wait
			}
		}
	}
	return time.Time{}, 0
}

func xMinutes(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	m := int((d + 30*time.Second) / time.Minute)
	return plural(m, "minute", "minutes")
}

func xContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
