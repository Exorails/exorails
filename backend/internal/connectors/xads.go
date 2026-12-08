package connectors

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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

// X Ads: the X Ads API on the customer's own developer app, approved for
// the Ads API, signed like the X API (oauth1.go). Nothing here makes an ad
// spend unless the person asked: campaigns and line items are created
// paused, only activate_campaign and activate_line_item set one active,
// and they take the daily budget the person stated; budgets change through
// update_budget only, and api_request refuses what would go around them.

func init() { register(xadsConnector{}) }

// xadsVersion is the Ads API version in every path: 12 is the current one
// (docs.x.com/x-ads-api/fundamentals/versioning). X serves two versions at
// once and gives six months to move: bump it when a new one ships.
const xadsVersion = "12"

// xadsAPIBase is where the Ads API answers.
const xadsAPIBase = "https://ads-api.x.com"

type xadsConnector struct {
	// ads and api are the Ads API's and the X API's addresses: X's when
	// empty (tests point them at a fake).
	ads, api string
}

func (c xadsConnector) bases() (string, string) {
	ads, api := c.ads, c.api
	if ads == "" {
		ads = xadsAPIBase
	}
	if api == "" {
		api = xAPIBase
	}
	return ads, api
}

func (xadsConnector) Spec() Spec {
	return Spec{
		Type: "x_ads", Name: "X Ads", SecretKind: "credentials",
		Description: "Manage X ad campaigns with your own developer app approved for the Ads API: campaigns, line items, targeting, promoted posts, audiences and stats. Everything is created paused; an ad goes live only when you ask, with the daily budget you state.",
		SecretLabel: "X API keys", SecretHint: "API key, API key secret, access token and access token secret of an app approved for the Ads API (" + xKeysPage + ")",
		SecretParts: xSecretParts(true),
		Fields: []Field{
			{Key: "defaultAccountId", Label: "Default ad account", Type: "text", Placeholder: "18ce54d4x5t", Hint: "The ad account the tools use when a call names none (list_ad_accounts gives the ids). Empty: the only one the key reaches, else each call names it."},
			{Key: "allowedAccountIds", Label: "Allowed ad accounts", Type: "textarea", Placeholder: "18ce54d4x5t", Hint: "One id per line. Empty: every ad account the key reaches. When set, every tool refuses the others."},
		},
		Docs: "/docs/connectors/x",
	}
}

var xadsIDRe = regexp.MustCompile(`^[A-Za-z0-9]{1,40}$`)

func (xadsConnector) Validate(cfg Config) (Config, error) {
	def := cfg.str("defaultAccountId", "")
	allowed := cfg.list("allowedAccountIds")
	for _, id := range append([]string{def}, allowed...) {
		if id != "" && !xadsIDRe.MatchString(id) {
			return nil, fmt.Errorf("%q is not an ad account id (letters and digits, like 18ce54d4x5t)", id)
		}
	}
	if def != "" && len(allowed) > 0 && !xContains(allowed, def) {
		return nil, errors.New("the default ad account must be one of the allowed ones")
	}
	if allowed == nil {
		allowed = []string{}
	}
	return Config{"defaultAccountId": def, "allowedAccountIds": allowed}, nil
}

const (
	xadsAcctProp  = `"account_id":{"type":"string","description":"ad account id; default from the options"}`
	xadsPageProps = `"count":{"type":"integer","description":"1 to 1000, default 100"},"cursor":{"type":"string","description":"next page: the cursor the previous call gave"},"with_deleted":{"type":"boolean"}`
	xadsMoneyNote = "in the currency of the campaign's funding instrument (50 means 50.00), not micros"
)

func (xadsConnector) Tools(Config) []model.ToolSnapshot {
	obj := func(props string, required ...string) string {
		s := `{"type":"object","properties":{` + props + `}`
		if len(required) > 0 {
			s += `,"required":["` + strings.Join(required, `","`) + `"]`
		}
		return s + "}"
	}
	acct := xadsAcctProp
	page := xadsPageProps
	lineItemProps := `"name":{"type":"string"},"start_time":{"type":"string","description":"ISO 8601; default now"},"end_time":{"type":"string","description":"ISO 8601"},"bid_strategy":{"type":"string","enum":["AUTO","MAX","TARGET"]},"bid_amount":{"type":"number","description":"bid ` + xadsMoneyNote + `; needed with MAX or TARGET"},"goal":{"type":"string","description":"optimization, e.g. ENGAGEMENT, LINK_CLICKS, SITE_VISITS, FOLLOWERS, VIDEO_VIEW, MAX_REACH, APP_INSTALLS, WEBSITE_CONVERSIONS"},"pay_by":{"type":"string","enum":["APP_CLICK","IMPRESSION","LINK_CLICK"]},"frequency_cap":{"type":"integer"},"duration_in_days":{"type":"integer","enum":[1,7,30]},"audience_expansion":{"type":"string","enum":["BROAD","DEFINED","EXPANDED"]},"advertiser_domain":{"type":"string"},"categories":{"type":"array","items":{"type":"string"},"description":"IAB categories (publisher network)"},"primary_web_event_tag":{"type":"string"},"android_app_store_identifier":{"type":"string"},"ios_app_store_identifier":{"type":"string"},"standard_delivery":{"type":"boolean"},"extra":{"type":"object","description":"any other line item parameter of the Ads API (never a status or a budget)"}`
	criteria := `"criteria":{"type":"array","items":{"type":"object","properties":{"targeting_type":{"type":"string"},"targeting_value":{"type":"string"},"operator_type":{"type":"string","enum":["EQ","NE","GTE","LT"]}},"required":["targeting_type","targeting_value"]},"description":"targeting_type is LOCATION, INTEREST, BROAD_KEYWORD, PHRASE_KEYWORD, EXACT_KEYWORD, UNORDERED_KEYWORD, FOLLOWERS_OF_USER, SIMILAR_TO_FOLLOWERS_OF_USER, LANGUAGE, GENDER, AGE, PLATFORM, DEVICE, CUSTOM_AUDIENCE, CONVERSATION, EVENT…; the values come from targeting_options (a location's or interest's targeting_value, a keyword, a user id, a custom audience id)"}`
	return []model.ToolSnapshot{
		tool("list_ad_accounts", "Ad accounts", "The ad accounts the access token's X account can reach (only the allowed ones when the options restrict them).", obj(`"q":{"type":"string","description":"name prefix"},`+page), true, false),
		tool("get_ad_account", "An ad account", "One ad account: name, time zone, approval status, and the access token's role and permissions on it.", obj(acct), true, false),
		tool("list_funding_instruments", "Funding instruments", "How an ad account pays: card, credit line or insertion order, currency, credit remaining. A campaign is created under one of these.", obj(acct+","+page), true, false),
		tool("list_campaigns", "Campaigns", "Campaigns of an ad account: status, whether they serve, daily and total budget, currency.", obj(acct+`,"campaign_ids":{"type":"array","items":{"type":"string"}},"funding_instrument_ids":{"type":"array","items":{"type":"string"}},"q":{"type":"string","description":"name prefix"},"with_draft":{"type":"boolean"},`+page), true, false),
		tool("list_line_items", "Line items", "Line items (ad groups) of an ad account: campaign, status, objective, placements, bid, budgets, dates.", obj(acct+`,"campaign_ids":{"type":"array","items":{"type":"string"}},"line_item_ids":{"type":"array","items":{"type":"string"}},"q":{"type":"string"},"with_draft":{"type":"boolean"},`+page), true, false),
		tool("list_promoted_posts", "Promoted posts", "Posts promoted in line items: the promoted post id (to remove it), the post id, status and approval.", obj(acct+`,"line_item_ids":{"type":"array","items":{"type":"string"}},"promoted_post_ids":{"type":"array","items":{"type":"string"}},`+page), true, false),
		tool("list_targeting_criteria", "Targeting of line items", "The targeting criteria of line items.", obj(acct+`,"line_item_ids":{"type":"array","items":{"type":"string"},"description":"up to 200"},`+page, "line_item_ids"), true, false),
		tool("targeting_options", "Targeting values", "Look up the values targeting takes: locations (country, region, metro, city, postal code), interests, languages, platforms, devices, events, conversations, network operators, platform versions, app store categories, TV shows and markets.", obj(`"type":{"type":"string","enum":["locations","interests","languages","platforms","devices","events","conversations","network_operators","platform_versions","app_store_categories","tv_markets","tv_shows"]},"q":{"type":"string","description":"search text, e.g. Paris"},"location_type":{"type":"string","enum":["COUNTRIES","REGIONS","METROS","CITIES","POSTAL_CODES"]},"country_code":{"type":"string","description":"two letters, e.g. FR"},"os_type":{"type":"string","enum":["IOS","ANDROID"]},"locale":{"type":"string"},"count":{"type":"integer"},"cursor":{"type":"string"}`, "type"), true, false),
		tool("list_custom_audiences", "Custom audiences", "The custom audiences (formerly tailored audiences) of an ad account: size, whether they can be targeted.", obj(acct+`,"q":{"type":"string"},`+page), true, false),
		tool("list_account_posts", "Posts of the ad account", "Posts of the ad account's users, promoted-only ones included: what promote_post can promote.", obj(acct+`,"timeline_type":{"type":"string","enum":["ALL","NULLCAST","ORGANIC"],"description":"NULLCAST: promoted-only"},"post_ids":{"type":"array","items":{"type":"string"}},`+page), true, false),
		tool("stats", "Ad stats", "Performance of campaigns, line items, promoted posts, funding instruments or the account: impressions, engagements, clicks, spend (billed charge) and more. Up to 7 days answers at once; a longer range (90 days, 45 when segmented) or a segmentation runs as an X job that this tool waits for, within about a minute, else it gives the job id for stats_job.", obj(acct+`,"entity":{"type":"string","enum":["ACCOUNT","FUNDING_INSTRUMENT","CAMPAIGN","LINE_ITEM","PROMOTED_TWEET","PROMOTED_ACCOUNT","MEDIA_CREATIVE"]},"entity_ids":{"type":"array","items":{"type":"string"},"description":"up to 20; default the account for ACCOUNT"},"start_time":{"type":"string","description":"YYYY-MM-DD (the account's midnight) or ISO 8601 on the hour; default 7 days ago"},"end_time":{"type":"string","description":"exclusive; default now"},"granularity":{"type":"string","enum":["TOTAL","DAY","HOUR"]},"metric_groups":{"type":"array","items":{"type":"string","enum":["ENGAGEMENT","BILLING","VIDEO","WEB_CONVERSION","MOBILE_CONVERSION","LIFE_TIME_VALUE_MOBILE_CONVERSION"]},"description":"default ENGAGEMENT and BILLING"},"placement":{"type":"string","enum":["ALL_ON_TWITTER","PUBLISHER_NETWORK","SPOTLIGHT","TREND"]},"segmentation_type":{"type":"string","description":"e.g. LOCATIONS, GENDER, AGE, INTERESTS, KEYWORDS, LANGUAGES, PLATFORMS, DEVICES (runs as a job)"},"country":{"type":"string","description":"country targeting value, for some segmentations"},"platform":{"type":"string"}`, "entity"), true, false),
		tool("stats_job", "Ad stats job", "The result of a stats job that stats left running.", obj(acct+`,"job_id":{"type":"string"}`, "job_id"), true, false),
		tool("audience_estimate", "Audience estimate", "How many accounts a set of targeting criteria reaches (at least one primary criterion: location, interest, keyword, follower look-alike, custom audience…). Changes nothing.", obj(acct+`,`+criteria, "criteria"), true, false),

		tool("create_campaign", "Create a campaign (paused)", "Create a campaign under a funding instrument. It is always created PAUSED and spends nothing: going live is activate_campaign, only when the user asks. The daily budget is required by most funding instruments.", obj(acct+`,"funding_instrument_id":{"type":"string"},"name":{"type":"string"},"daily_budget":{"type":"number","description":"`+xadsMoneyNote+`"},"total_budget":{"type":"number","description":"`+xadsMoneyNote+`"},"purchase_order_number":{"type":"string"}`, "funding_instrument_id", "name"), false, false),
		tool("create_line_item", "Create a line item (paused)", "Create a line item (ad group) in a campaign: objective, placements, dates, bid, optimization. It is always created PAUSED and spends nothing: going live is activate_line_item, only when the user asks. Then add_targeting and promote_post.", obj(acct+`,"campaign_id":{"type":"string"},"objective":{"type":"string","enum":["REACH","ENGAGEMENTS","FOLLOWERS","VIDEO_VIEWS","PREROLL_VIEWS","WEBSITE_CLICKS","APP_INSTALLS","APP_ENGAGEMENTS"]},"product_type":{"type":"string","enum":["PROMOTED_TWEETS","PROMOTED_ACCOUNT","MEDIA"],"description":"default PROMOTED_TWEETS"},"placements":{"type":"array","items":{"type":"string","enum":["ALL_ON_TWITTER","PUBLISHER_NETWORK","TWITTER_TIMELINE","TWITTER_SEARCH","TWITTER_PROFILE","TWITTER_REPLIES"]},"description":"default ALL_ON_TWITTER"},"daily_budget":{"type":"number","description":"`+xadsMoneyNote+`"},"total_budget":{"type":"number","description":"`+xadsMoneyNote+`"},`+lineItemProps, "campaign_id", "objective"), false, false),
		tool("update_campaign", "Update a campaign", "Rename a campaign or change its purchase order number. Status and budget are not changed here: activate_campaign, pause_campaign, update_budget.", obj(acct+`,"campaign_id":{"type":"string"},"name":{"type":"string"},"purchase_order_number":{"type":"string"},"extra":{"type":"object","description":"any other campaign parameter of the Ads API (never a status or a budget)"}`, "campaign_id"), false, false),
		tool("update_line_item", "Update a line item", "Change a line item's name, dates, bid, optimization, frequency cap and other settings. Status and budget are not changed here: activate_line_item, pause_line_item, update_budget.", obj(acct+`,"line_item_id":{"type":"string"},`+lineItemProps, "line_item_id"), false, false),
		tool("update_budget", "Change a budget", "Change the daily and/or total budget of a campaign or a line item, "+xadsMoneyNote+". Call it only when the user asked for this budget. The status does not change; on an active campaign or line item the new budget applies at once. Reports the budget before and after.", obj(acct+`,"entity":{"type":"string","enum":["campaign","line_item"]},"id":{"type":"string","description":"campaign or line item id"},"daily_budget":{"type":"number"},"total_budget":{"type":"number"}`, "entity", "id"), false, true),
		tool("activate_campaign", "Activate a campaign (spends)", "Set a campaign ACTIVE so it can spend. Call it only when the user explicitly asked to activate it, with the daily budget they stated: daily_budget is required, "+xadsMoneyNote+", and is applied together with the activation. Its line items must be active too for ads to serve. Reports the status and budget before and after.", obj(acct+`,"campaign_id":{"type":"string"},"daily_budget":{"type":"number","description":"the daily budget the user stated, `+xadsMoneyNote+`"}`, "campaign_id", "daily_budget"), false, true),
		tool("activate_line_item", "Activate a line item (spends)", "Set a line item ACTIVE so its ads can serve. Call it only when the user explicitly asked to activate it, with the daily budget they stated: daily_budget is required, "+xadsMoneyNote+", and is applied together with the activation. Its campaign must be active too. Reports the status and budget before and after.", obj(acct+`,"line_item_id":{"type":"string"},"daily_budget":{"type":"number","description":"the daily budget the user stated, `+xadsMoneyNote+`"}`, "line_item_id", "daily_budget"), false, true),
		tool("pause_campaign", "Pause a campaign", "Pause a campaign: it stops spending.", obj(acct+`,"campaign_id":{"type":"string"}`, "campaign_id"), false, false),
		tool("pause_line_item", "Pause a line item", "Pause a line item: its ads stop serving.", obj(acct+`,"line_item_id":{"type":"string"}`, "line_item_id"), false, false),
		tool("add_targeting", "Add targeting", "Add targeting criteria to a line item, all at once or none (operator_type NE excludes). On an active line item it changes who sees the ads at once.", obj(acct+`,"line_item_id":{"type":"string"},`+criteria, "line_item_id", "criteria"), false, false),
		tool("remove_targeting", "Remove targeting", "Remove targeting criteria by id (list_targeting_criteria gives them).", obj(acct+`,"targeting_criterion_ids":{"type":"array","items":{"type":"string"}}`, "targeting_criterion_ids"), false, true),
		tool("promote_post", "Promote posts", "Promote posts (up to 50, ids or links) in a line item. A paused line item spends nothing; in an active one the posts serve within its existing budget.", obj(acct+`,"line_item_id":{"type":"string"},"post_ids":{"type":"array","items":{"type":"string"}}`, "line_item_id", "post_ids"), false, false),
		tool("remove_promoted_post", "Stop promoting a post", "Remove a promoted post from its line item (the id from list_promoted_posts, not the post id).", obj(acct+`,"promoted_post_id":{"type":"string"}`, "promoted_post_id"), false, true),
		tool("create_ad_post", "Create an ad post", "Create a post for ads as one of the ad account's users: promoted-only by default (not on the timeline, not shown to followers), or organic with nullcast=false. Spends nothing until promoted in an active line item.", obj(acct+`,"text":{"type":"string"},"as_user_id":{"type":"string","description":"default: the access token's account"},"nullcast":{"type":"boolean","description":"default true: promoted-only"},"card_uri":{"type":"string"},"media_keys":{"type":"array","items":{"type":"string"}},"name":{"type":"string"},"conversation_settings":{"type":"string","enum":["EVERYONE","FOLLOWING","MENTIONED_USERS"]}`, "text"), false, false),
		tool("delete_campaign", "Delete a campaign", "Delete a campaign and stop it for good. Cannot be undone.", obj(acct+`,"campaign_id":{"type":"string"}`, "campaign_id"), false, true),
		tool("delete_line_item", "Delete a line item", "Delete a line item. Cannot be undone.", obj(acct+`,"line_item_id":{"type":"string"}`, "line_item_id"), false, true),
		tool("api_request", "Call the X Ads API", "Any Ads API endpoint the other tools do not cover, signed with these keys: method, a path on https://ads-api.x.com starting with /"+xadsVersion+"/ (never a full URL), query parameters (where the Ads API takes them, POST and PUT included) and a JSON body for batch endpoints. Refused: setting anything ACTIVE, any budget field, and creating a campaign or line item without entity_status PAUSED; use activate_*, update_budget and the create tools. See docs.x.com/x-ads-api.", obj(`"method":{"type":"string","enum":["GET","POST","PUT","DELETE"]},"path":{"type":"string","description":"starts with /`+xadsVersion+`/"},"query":{"type":"object"},"body":{"description":"JSON body"}`, "method", "path"), false, true),
	}
}

// ---- session ----

type xadsAccount struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type xadsSession struct {
	c     *oauth1Client // the Ads API
	x     *oauth1Client // the X API, for the account's @username only
	cfg   Config
	g     Dialer
	files *http.Client // stats job files, fetched without credentials
	sleep func(ctx context.Context, d time.Duration) error
	poll  time.Duration // between two looks at a stats job
	wait  time.Duration // how long stats waits for a job

	mu       sync.Mutex
	uid      string
	account  string
	accounts []xadsAccount
	listed   bool
}

func (c xadsConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	creds, err := xParseSecret(secret)
	if err != nil {
		return nil, err
	}
	ads, api := c.bases()
	cl, err := newOAuth1Client(g, ads, creds, 60*time.Second)
	if err != nil {
		return nil, err
	}
	xc, err := newOAuth1Client(g, api, creds, 15*time.Second)
	if err != nil {
		return nil, err
	}
	return &xadsSession{c: cl, x: xc, cfg: cfg, g: g, files: guardedClient(g, 2*time.Minute), sleep: xSleep, poll: 3 * time.Second, wait: 60 * time.Second, uid: xTokenUser(creds.Token)}, nil
}

// Ping lists the ad accounts the key reaches (the Ads API is not billed
// per call) and, at best, names the X account of the token.
func (s *xadsSession) Ping(ctx context.Context) error {
	list, err := s.listAccounts(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		if allowed := s.cfg.list("allowedAccountIds"); len(allowed) > 0 {
			return &ProviderError{Kind: ErrKindDenied, Msg: "the access token's X account reaches none of the allowed ad accounts (" + strings.Join(allowed, ", ") + ")"}
		}
		return &ProviderError{Kind: ErrKindDenied, Msg: "the access token's X account reaches no ad account. Give it access in ads.x.com (the ad account → Edit access to account), or use the keys of a user who has it."}
	}
	// The @username comes from the X API, which bills the developer
	// account per read: best effort, never a reason to fail.
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if res, err := s.x.do(pctx, oauth1Request{Method: http.MethodGet, Path: "/2/users/me", Max: 64 << 10}); err == nil && res.Status < 300 {
		var me struct {
			Data struct {
				ID       string `json:"id"`
				Username string `json:"username"`
			} `json:"data"`
		}
		if json.Unmarshal(res.Body, &me) == nil && me.Data.Username != "" {
			s.mu.Lock()
			s.uid, s.account = me.Data.ID, me.Data.Username
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *xadsSession) Facts() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.listed {
		return nil
	}
	facts := map[string]any{}
	switch {
	case s.account != "":
		facts["account"] = "@" + s.account
	case s.uid != "":
		facts["account"] = "X user " + s.uid
	}
	accts := make([]string, 0, len(s.accounts))
	for _, a := range s.accounts {
		accts = append(accts, strings.TrimSpace(a.ID+" "+a.Name))
	}
	facts["adAccounts"] = accts
	return facts
}

func (s *xadsSession) Close() error {
	s.c.http.CloseIdleConnections()
	s.x.http.CloseIdleConnections()
	s.files.CloseIdleConnections()
	return nil
}

func (s *xadsSession) allowed(id string) bool {
	allowed := s.cfg.list("allowedAccountIds")
	return len(allowed) == 0 || xContains(allowed, id)
}

// listAccounts reads the ad accounts the key reaches, keeping the allowed
// ones.
func (s *xadsSession) listAccounts(ctx context.Context) ([]xadsAccount, error) {
	var out struct {
		Data []xadsAccount `json:"data"`
	}
	if err := s.get(ctx, xadsPath("accounts"), url.Values{"count": {"1000"}}, &out); err != nil {
		return nil, err
	}
	list := make([]xadsAccount, 0, len(out.Data))
	for _, a := range out.Data {
		if s.allowed(a.ID) {
			list = append(list, a)
		}
	}
	s.mu.Lock()
	s.accounts, s.listed = list, true
	s.mu.Unlock()
	return list, nil
}

// accountID is the ad account a call is about: the call's, else the
// default, else the only one there is. An account outside the allowed
// ones is refused.
func (s *xadsSession) accountID(ctx context.Context, a args) (string, error) {
	id := strings.TrimSpace(a.str("account_id"))
	if id == "" {
		id = s.cfg.str("defaultAccountId", "")
	}
	if id == "" {
		if allowed := s.cfg.list("allowedAccountIds"); len(allowed) == 1 {
			id = allowed[0]
		}
	}
	if id == "" {
		s.mu.Lock()
		list, listed := s.accounts, s.listed
		s.mu.Unlock()
		if !listed {
			var err error
			if list, err = s.listAccounts(ctx); err != nil {
				return "", err
			}
		}
		if len(list) != 1 {
			return "", errors.New("account_id is required: list_ad_accounts gives the ids (or set a default ad account in the options)")
		}
		id = list[0].ID
	}
	if !xadsIDRe.MatchString(id) {
		return "", fmt.Errorf("%q is not an ad account id", id)
	}
	if !s.allowed(id) {
		return "", fmt.Errorf("ad account %s is not one of the ad accounts this connector may use (%s)", id, strings.Join(s.cfg.list("allowedAccountIds"), ", "))
	}
	return id, nil
}

func xadsPath(parts ...string) string {
	return "/" + xadsVersion + "/" + strings.Join(parts, "/")
}

// xadsID checks an entity id before it goes into a path.
func xadsID(a args, key string) (string, error) {
	id := strings.TrimSpace(a.str(key))
	if id == "" {
		return "", errors.New(key + " is required")
	}
	if !xadsIDRe.MatchString(id) {
		return "", fmt.Errorf("%s %q is not an Ads API id", key, id)
	}
	return id, nil
}

func (s *xadsSession) call(ctx context.Context, r oauth1Request, out any) error {
	res, err := s.c.do(ctx, r)
	if err != nil {
		return err
	}
	if res.Status >= 300 {
		return xFail(res.Status, res.Body, res.Header, "ads", s.c.scrub)
	}
	if out == nil || len(bytes.TrimSpace(res.Body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(res.Body, out); err != nil {
		if res.Truncated {
			return &ProviderError{Status: res.Status, Kind: ErrKindTooLarge, Msg: "the answer was too large; ask for fewer results (count)"}
		}
		return &ProviderError{Status: res.Status, Kind: ErrKindTransient, Msg: "the answer was not JSON"}
	}
	return nil
}

func (s *xadsSession) get(ctx context.Context, path string, q url.Values, out any) error {
	return s.call(ctx, oauth1Request{Method: http.MethodGet, Path: path, Query: q}, out)
}

// ---- answers ----

type xadsList struct {
	Data       []map[string]any `json:"data"`
	NextCursor string           `json:"next_cursor"`
}

type xadsOne struct {
	Data map[string]any `json:"data"`
}

// xadsMoney writes an amount in micros in currency units.
func xadsMoney(v any) string {
	f, ok := v.(float64)
	if !ok {
		return ""
	}
	return strconv.FormatFloat(f/1e6, 'f', 2, 64)
}

// xadsCell writes an Ads API value for a table.
func xadsCell(key string, v any) any {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		if strings.HasSuffix(key, "_local_micro") {
			return xadsMoney(x)
		}
		return xNum(x)
	case bool:
		if x {
			return "yes"
		}
		return "no"
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, fmt.Sprint(e))
		}
		return strings.Join(parts, ", ")
	}
	j, _ := json.Marshal(v)
	return string(j)
}

var xadsLabels = map[string]string{
	"entity_status": "status", "daily_budget_amount_local_micro": "daily budget", "total_budget_amount_local_micro": "total budget",
	"bid_amount_local_micro": "bid", "funding_instrument_id": "funding instrument", "credit_remaining_local_micro": "credit remaining",
	"funded_amount_local_micro": "funded", "credit_limit_local_micro": "credit limit", "tweet_id": "post id", "id_str": "id",
	"reasons_not_servable": "not serving because",
}

// xadsTable writes Ads API objects with the given columns, dropping the
// ones no object has.
func xadsTable(items []map[string]any, cols []string, next string) string {
	var keep []string
	for _, c := range cols {
		for _, it := range items {
			if v, ok := it[c]; ok && v != nil {
				keep = append(keep, c)
				break
			}
		}
	}
	labels := make([]string, len(keep))
	for i, c := range keep {
		labels[i] = c
		if l, ok := xadsLabels[c]; ok {
			labels[i] = l
		}
	}
	rows := make([][]any, 0, len(items))
	for _, it := range items {
		r := make([]any, len(keep))
		for i, c := range keep {
			r[i] = xadsCell(c, it[c])
		}
		rows = append(rows, r)
	}
	out := table(labels, rows, false)
	if next != "" {
		out += "\nMore: call again with cursor=" + strconv.Quote(next) + "."
	}
	return clipOutput(out)
}

var (
	xadsCampaignCols  = []string{"id", "name", "entity_status", "servable", "reasons_not_servable", "daily_budget_amount_local_micro", "total_budget_amount_local_micro", "currency", "funding_instrument_id", "created_at"}
	xadsLineItemCols  = []string{"id", "name", "campaign_id", "entity_status", "objective", "product_type", "placements", "goal", "bid_strategy", "bid_amount_local_micro", "daily_budget_amount_local_micro", "total_budget_amount_local_micro", "currency", "start_time", "end_time"}
	xadsPromotedCols  = []string{"id", "line_item_id", "tweet_id", "entity_status", "approval_status", "created_at"}
	xadsTargetingCols = []string{"id", "line_item_id", "targeting_type", "targeting_value", "name", "operator_type"}
	xadsFundingCols   = []string{"id", "type", "description", "currency", "entity_status", "able_to_fund", "reasons_not_able_to_fund", "credit_remaining_local_micro", "funded_amount_local_micro", "credit_limit_local_micro", "start_time", "end_time"}
	xadsAccountCols   = []string{"id", "name", "business_name", "timezone", "approval_status", "created_at"}
	xadsAudienceCols  = []string{"id", "name", "audience_size", "targetable", "audience_type", "permission_level", "reasons_not_targetable", "updated_at"}
	xadsOptionCols    = []string{"name", "targeting_value", "targeting_type", "location_type", "country_code", "os_type", "locale"}
)

// xadsListQuery copies the paging and filter arguments of a listing.
func xadsListQuery(a args, lists ...[2]string) url.Values {
	q := url.Values{"count": {strconv.Itoa(a.integer("count", 100, 1, 1000))}}
	if c := strings.TrimSpace(a.str("cursor")); c != "" {
		q.Set("cursor", c)
	}
	for _, k := range []string{"with_deleted", "with_draft"} {
		if a.boolean(k) {
			q.Set(k, "true")
		}
	}
	if v := strings.TrimSpace(a.str("q")); v != "" {
		q.Set("q", v)
	}
	for _, l := range lists {
		if ids := a.strings(l[0]); len(ids) > 0 {
			q.Set(l[1], strings.Join(ids, ","))
		}
	}
	return q
}

func (s *xadsSession) list(ctx context.Context, path string, q url.Values, cols []string, empty string) (*Result, error) {
	var out xadsList
	if err := s.get(ctx, path, q, &out); err != nil {
		return xToolErr(err)
	}
	if len(out.Data) == 0 {
		return &Result{Text: empty}, nil
	}
	return &Result{Text: xadsTable(out.Data, cols, out.NextCursor)}, nil
}

// ---- money ----

// xadsAmount reads an amount in currency units; ok is false when the call
// did not give it.
func xadsAmount(a args, key string) (micros int64, ok bool, err error) {
	raw, present := a[key]
	if !present || string(raw) == "null" {
		return 0, false, nil
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, true, fmt.Errorf("%s must be a number", key)
		}
		if f, err = strconv.ParseFloat(strings.TrimSpace(s), 64); err != nil {
			return 0, true, fmt.Errorf("%s must be a number", key)
		}
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, true, fmt.Errorf("%s must be more than 0", key)
	}
	// A model that passes micros instead of units would ask for a million
	// times the budget: amounts that large are refused, not guessed.
	if f > 1_000_000 {
		return 0, true, fmt.Errorf("%s is %s: amounts are in currency units (50 means 50.00), not micros", key, strconv.FormatFloat(f, 'f', -1, 64))
	}
	return int64(math.Round(f * 1e6)), true, nil
}

func xadsMicrosText(m int64) string { return strconv.FormatFloat(float64(m)/1e6, 'f', 2, 64) }

// xadsBudgetOf writes an entity's budgets: "daily 20.00 USD, total none".
func xadsBudgetOf(e map[string]any) string {
	cur, _ := e["currency"].(string)
	part := func(key string) string {
		if v := xadsMoney(e[key]); v != "" {
			return strings.TrimSpace(v + " " + cur)
		}
		return "none"
	}
	return "daily " + part("daily_budget_amount_local_micro") + ", total " + part("total_budget_amount_local_micro")
}

// ---- the spending guard ----

// xadsSpendKey reports a parameter that changes what may be spent.
func xadsSpendKey(k string) bool { return strings.Contains(strings.ToLower(k), "budget") }

func xadsActive(v any) bool {
	s, ok := v.(string)
	return ok && strings.EqualFold(strings.TrimSpace(s), "ACTIVE")
}

var xadsCreatePath = regexp.MustCompile(`^/[0-9]+/(batch/)?accounts/[^/]+/(campaigns|line_items)/?$`)

// xadsSpendGuard refuses an api_request that would make an ad spend or
// change what it may spend: an entity set ACTIVE, any budget field, and a
// campaign or line item created without a paused (or draft) status, since
// the Ads API creates them ACTIVE by default.
func xadsSpendGuard(method, path string, q, form url.Values, body any) error {
	if method == http.MethodGet {
		return nil
	}
	refuse := func(what string) error {
		return fmt.Errorf("refused: %s. Activating goes through activate_campaign or activate_line_item, with the daily budget the user stated, and budgets through update_budget, only when the user asked", what)
	}
	for _, vals := range []url.Values{q, form} {
		for k, vs := range vals {
			if xadsSpendKey(k) {
				return refuse("the request sets a budget (" + k + ")")
			}
			if strings.EqualFold(k, "entity_status") {
				for _, v := range vs {
					if xadsActive(v) {
						return refuse("the request sets an entity ACTIVE")
					}
				}
			}
		}
	}
	var walk func(v any) error
	walk = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if xadsSpendKey(k) {
					return refuse("the body sets a budget (" + k + ")")
				}
				if strings.EqualFold(k, "entity_status") && xadsActive(e) {
					return refuse("the body sets an entity ACTIVE")
				}
				if err := walk(e); err != nil {
					return err
				}
			}
		case []any:
			for _, e := range x {
				if err := walk(e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(body); err != nil {
		return err
	}
	if method != http.MethodPost || !xadsCreatePath.MatchString(path) {
		return nil
	}
	paused := func(v any) bool {
		s, _ := v.(string)
		s = strings.ToUpper(strings.TrimSpace(s))
		return s == "PAUSED" || s == "DRAFT"
	}
	if !strings.Contains(path, "/batch/") {
		if !paused(q.Get("entity_status")) && !paused(form.Get("entity_status")) {
			return refuse("a campaign or line item created here must say entity_status=PAUSED (the Ads API's default is ACTIVE); create_campaign and create_line_item do that")
		}
		return nil
	}
	items, ok := body.([]any)
	if !ok {
		return refuse("a batch body must be a list of operations")
	}
	for _, it := range items {
		op, _ := it.(map[string]any)
		if t, _ := op["operation_type"].(string); !strings.EqualFold(t, "Create") {
			continue
		}
		params, _ := op["params"].(map[string]any)
		if !paused(params["entity_status"]) {
			return refuse("each Create of a batch must say entity_status PAUSED (the Ads API's default is ACTIVE)")
		}
	}
	return nil
}

var xadsAccountInPath = regexp.MustCompile(`/accounts/([^/]+)`)

// ---- tools ----

func (s *xadsSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	if name == "api_request" {
		return s.apiRequest(ctx, a)
	}
	if name == "targeting_options" {
		return s.targetingOptions(ctx, a)
	}
	if name == "list_ad_accounts" {
		q := xadsListQuery(a)
		var out xadsList
		if err := s.get(ctx, xadsPath("accounts"), q, &out); err != nil {
			return xToolErr(err)
		}
		var keep []map[string]any
		for _, it := range out.Data {
			if id, _ := it["id"].(string); s.allowed(id) {
				keep = append(keep, it)
			}
		}
		if len(keep) == 0 {
			return &Result{Text: "No ad account (that this connector may use) is reachable with these keys."}, nil
		}
		return &Result{Text: xadsTable(keep, xadsAccountCols, out.NextCursor)}, nil
	}
	acct, err := s.accountID(ctx, a)
	if err != nil {
		return xToolErr(err)
	}
	switch name {
	case "get_ad_account":
		var one xadsOne
		if err := s.get(ctx, xadsPath("accounts", acct), nil, &one); err != nil {
			return xToolErr(err)
		}
		text := xadsTable([]map[string]any{one.Data}, xadsAccountCols, "")
		var access xadsOne
		if err := s.get(ctx, xadsPath("accounts", acct, "authenticated_user_access"), nil, &access); err == nil && access.Data != nil {
			text += fmt.Sprintf("\nThe access token's account (user %v) has: %s", access.Data["user_id"], xadsCell("permissions", access.Data["permissions"]))
		}
		return &Result{Text: text}, nil

	case "list_funding_instruments":
		return s.list(ctx, xadsPath("accounts", acct, "funding_instruments"), xadsListQuery(a), xadsFundingCols, "No funding instrument: add a payment method in ads.x.com first.")
	case "list_campaigns":
		return s.list(ctx, xadsPath("accounts", acct, "campaigns"), xadsListQuery(a, [2]string{"campaign_ids", "campaign_ids"}, [2]string{"funding_instrument_ids", "funding_instrument_ids"}), xadsCampaignCols, "No campaign.")
	case "list_line_items":
		return s.list(ctx, xadsPath("accounts", acct, "line_items"), xadsListQuery(a, [2]string{"campaign_ids", "campaign_ids"}, [2]string{"line_item_ids", "line_item_ids"}), xadsLineItemCols, "No line item.")
	case "list_promoted_posts":
		return s.list(ctx, xadsPath("accounts", acct, "promoted_tweets"), xadsListQuery(a, [2]string{"line_item_ids", "line_item_ids"}, [2]string{"promoted_post_ids", "promoted_tweet_ids"}), xadsPromotedCols, "No promoted post.")
	case "list_targeting_criteria":
		q := xadsListQuery(a, [2]string{"line_item_ids", "line_item_ids"})
		if q.Get("line_item_ids") == "" {
			return errResult("line_item_ids is required"), nil
		}
		return s.list(ctx, xadsPath("accounts", acct, "targeting_criteria"), q, xadsTargetingCols, "No targeting: these line items reach everyone their placements allow.")
	case "list_custom_audiences":
		return s.list(ctx, xadsPath("accounts", acct, "custom_audiences"), xadsListQuery(a), xadsAudienceCols, "No custom audience.")
	case "list_account_posts":
		q := xadsListQuery(a, [2]string{"post_ids", "tweet_ids"})
		q.Set("tweet_type", "PUBLISHED")
		q.Set("timeline_type", "ALL")
		if t := strings.ToUpper(strings.TrimSpace(a.str("timeline_type"))); t != "" {
			q.Set("timeline_type", t)
		}
		q.Set("trim_user", "true")
		var out xadsList
		if err := s.get(ctx, xadsPath("accounts", acct, "tweets"), q, &out); err != nil {
			return xToolErr(err)
		}
		if len(out.Data) == 0 {
			return &Result{Text: "No post."}, nil
		}
		for _, it := range out.Data {
			if _, ok := it["text"]; !ok {
				it["text"] = it["full_text"]
			}
			if t, ok := it["text"].(string); ok {
				it["text"] = strings.ReplaceAll(t, "\n", " ")
			}
		}
		return &Result{Text: xadsTable(out.Data, []string{"id_str", "created_at", "text", "nullcast"}, out.NextCursor)}, nil

	case "stats":
		return s.stats(ctx, acct, a)
	case "stats_job":
		job := strings.TrimSpace(a.str("job_id"))
		if !xDigits(job) {
			return errResult("job_id is the numeric id stats gave"), nil
		}
		return s.statsJob(ctx, acct, job, 0)

	case "audience_estimate":
		crit, err := xadsCriteria(a, "")
		if err != nil {
			return errResult("%v", err), nil
		}
		var out struct {
			Data struct {
				Size struct {
					Min float64 `json:"min"`
					Max float64 `json:"max"`
				} `json:"audience_size"`
			} `json:"data"`
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("accounts", acct, "audience_estimate"), JSON: map[string]any{"targeting_criteria": crit}}, &out); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: fmt.Sprintf("Estimated audience: %s to %s accounts.", xNum(out.Data.Size.Min), xNum(out.Data.Size.Max))}, nil

	case "create_campaign":
		fi, err := xadsID(a, "funding_instrument_id")
		if err != nil {
			return errResult("%v", err), nil
		}
		cname := strings.TrimSpace(a.str("name"))
		if cname == "" {
			return errResult("name is required"), nil
		}
		q := url.Values{"funding_instrument_id": {fi}, "name": {cname}, "entity_status": {"PAUSED"}}
		for _, k := range [][2]string{{"daily_budget", "daily_budget_amount_local_micro"}, {"total_budget", "total_budget_amount_local_micro"}} {
			m, ok, err := xadsAmount(a, k[0])
			if err != nil {
				return errResult("%v", err), nil
			}
			if ok {
				q.Set(k[1], strconv.FormatInt(m, 10))
			}
		}
		if po := strings.TrimSpace(a.str("purchase_order_number")); po != "" {
			q.Set("purchase_order_number", po)
		}
		var one xadsOne
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("accounts", acct, "campaigns"), Query: q}, &one); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: fmt.Sprintf("Created campaign %q (id %v), PAUSED: it spends nothing until activate_campaign. Budget: %s.", cname, one.Data["id"], xadsBudgetOf(one.Data))}, nil

	case "create_line_item":
		cid, err := xadsID(a, "campaign_id")
		if err != nil {
			return errResult("%v", err), nil
		}
		objective := strings.ToUpper(strings.TrimSpace(a.str("objective")))
		if objective == "" {
			return errResult("objective is required"), nil
		}
		q := url.Values{"campaign_id": {cid}, "objective": {objective}, "product_type": {"PROMOTED_TWEETS"}, "placements": {"ALL_ON_TWITTER"}, "entity_status": {"PAUSED"}, "start_time": {time.Now().UTC().Format(time.RFC3339)}}
		if err := xadsLineItemParams(a, q); err != nil {
			return errResult("%v", err), nil
		}
		for _, k := range [][2]string{{"daily_budget", "daily_budget_amount_local_micro"}, {"total_budget", "total_budget_amount_local_micro"}} {
			m, ok, err := xadsAmount(a, k[0])
			if err != nil {
				return errResult("%v", err), nil
			}
			if ok {
				q.Set(k[1], strconv.FormatInt(m, 10))
			}
		}
		q.Set("entity_status", "PAUSED")
		var one xadsOne
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("accounts", acct, "line_items"), Query: q}, &one); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: fmt.Sprintf("Created line item %v in campaign %s (%s, %s), PAUSED: it spends nothing until activate_line_item. Next: add_targeting, promote_post.", one.Data["id"], cid, objective, q.Get("placements"))}, nil

	case "update_campaign", "update_line_item":
		key, kind := "campaign_id", "campaigns"
		if name == "update_line_item" {
			key, kind = "line_item_id", "line_items"
		}
		id, err := xadsID(a, key)
		if err != nil {
			return errResult("%v", err), nil
		}
		q := url.Values{}
		if name == "update_campaign" {
			for _, k := range []string{"name", "purchase_order_number"} {
				if v := strings.TrimSpace(a.str(k)); v != "" {
					q.Set(k, v)
				}
			}
			if err := xadsExtra(a, q); err != nil {
				return errResult("%v", err), nil
			}
		} else if err := xadsLineItemParams(a, q); err != nil {
			return errResult("%v", err), nil
		}
		if len(q) == 0 {
			return errResult("nothing to change"), nil
		}
		var one xadsOne
		if err := s.call(ctx, oauth1Request{Method: http.MethodPut, Path: xadsPath("accounts", acct, kind, id), Query: q}, &one); err != nil {
			return xToolErr(err)
		}
		keys := make([]string, 0, len(q))
		for k := range q {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return &Result{Text: fmt.Sprintf("Updated %s %s: %s. Status %v.", strings.ReplaceAll(strings.TrimSuffix(kind, "s"), "_", " "), id, strings.Join(keys, ", "), one.Data["entity_status"])}, nil

	case "update_budget":
		kind := map[string]string{"campaign": "campaigns", "line_item": "line_items"}[strings.ToLower(strings.TrimSpace(a.str("entity")))]
		if kind == "" {
			return errResult("entity is campaign or line_item"), nil
		}
		id, err := xadsID(a, "id")
		if err != nil {
			return errResult("%v", err), nil
		}
		q := url.Values{}
		for _, k := range [][2]string{{"daily_budget", "daily_budget_amount_local_micro"}, {"total_budget", "total_budget_amount_local_micro"}} {
			m, ok, err := xadsAmount(a, k[0])
			if err != nil {
				return errResult("%v", err), nil
			}
			if ok {
				q.Set(k[1], strconv.FormatInt(m, 10))
			}
		}
		if len(q) == 0 {
			return errResult("give daily_budget and/or total_budget"), nil
		}
		return s.change(ctx, acct, kind, id, q, "budget")

	case "activate_campaign", "activate_line_item":
		key, kind := "campaign_id", "campaigns"
		if name == "activate_line_item" {
			key, kind = "line_item_id", "line_items"
		}
		id, err := xadsID(a, key)
		if err != nil {
			return errResult("%v", err), nil
		}
		m, ok, err := xadsAmount(a, "daily_budget")
		if err != nil {
			return errResult("%v", err), nil
		}
		if !ok {
			return errResult("daily_budget is required: activate only with the daily budget the user stated, in the account's currency"), nil
		}
		q := url.Values{"entity_status": {"ACTIVE"}, "daily_budget_amount_local_micro": {strconv.FormatInt(m, 10)}}
		return s.change(ctx, acct, kind, id, q, "activate")

	case "pause_campaign", "pause_line_item":
		key, kind := "campaign_id", "campaigns"
		if name == "pause_line_item" {
			key, kind = "line_item_id", "line_items"
		}
		id, err := xadsID(a, key)
		if err != nil {
			return errResult("%v", err), nil
		}
		var one xadsOne
		if err := s.call(ctx, oauth1Request{Method: http.MethodPut, Path: xadsPath("accounts", acct, kind, id), Query: url.Values{"entity_status": {"PAUSED"}}}, &one); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: fmt.Sprintf("Paused %s %s (%v): status %v.", strings.ReplaceAll(strings.TrimSuffix(kind, "s"), "_", " "), id, one.Data["name"], one.Data["entity_status"])}, nil

	case "add_targeting", "remove_targeting":
		var ops []map[string]any
		if name == "add_targeting" {
			li, err := xadsID(a, "line_item_id")
			if err != nil {
				return errResult("%v", err), nil
			}
			crit, err := xadsCriteria(a, li)
			if err != nil {
				return errResult("%v", err), nil
			}
			for _, c := range crit {
				ops = append(ops, map[string]any{"operation_type": "Create", "params": c})
			}
		} else {
			ids := a.strings("targeting_criterion_ids")
			if len(ids) == 0 {
				return errResult("targeting_criterion_ids is required"), nil
			}
			for _, id := range ids {
				if !xadsIDRe.MatchString(strings.TrimSpace(id)) {
					return errResult("%q is not a targeting criterion id", id), nil
				}
				ops = append(ops, map[string]any{"operation_type": "Delete", "params": map[string]any{"targeting_criterion_id": strings.TrimSpace(id)}})
			}
		}
		if len(ops) > 500 {
			return errResult("at most 500 criteria at once"), nil
		}
		var out struct {
			xadsList
			OperationErrors []any `json:"operation_errors"`
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("batch", "accounts", acct, "targeting_criteria"), JSON: ops}, &out); err != nil {
			return xToolErr(err)
		}
		for _, e := range out.OperationErrors {
			if e != nil {
				if l, ok := e.([]any); ok && len(l) == 0 {
					continue
				}
				j, _ := json.Marshal(out.OperationErrors)
				return errResult("X Ads refused some criteria, so none was applied: %s", cutBytes(string(j), 2000)), nil
			}
		}
		verb := "Added"
		if name == "remove_targeting" {
			verb = "Removed"
		}
		return &Result{Text: verb + " " + plural(len(ops), "targeting criterion", "targeting criteria") + ":\n\n" + xadsTable(out.Data, xadsTargetingCols, "")}, nil

	case "promote_post":
		li, err := xadsID(a, "line_item_id")
		if err != nil {
			return errResult("%v", err), nil
		}
		ids, err := xPostIDs(a.strings("post_ids"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if len(ids) > 50 {
			return errResult("at most 50 posts at once"), nil
		}
		var out xadsList
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("accounts", acct, "promoted_tweets"), Query: url.Values{"line_item_id": {li}, "tweet_ids": {strings.Join(ids, ",")}}}, &out); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: "Promoted in line item " + li + ":\n\n" + xadsTable(out.Data, xadsPromotedCols, "")}, nil

	case "remove_promoted_post", "delete_campaign", "delete_line_item":
		spec := map[string][3]string{
			"remove_promoted_post": {"promoted_post_id", "promoted_tweets", "Stopped promoting: promoted post %s removed."},
			"delete_campaign":      {"campaign_id", "campaigns", "Deleted campaign %s."},
			"delete_line_item":     {"line_item_id", "line_items", "Deleted line item %s."},
		}[name]
		id, err := xadsID(a, spec[0])
		if err != nil {
			return errResult("%v", err), nil
		}
		if err := s.call(ctx, oauth1Request{Method: http.MethodDelete, Path: xadsPath("accounts", acct, spec[1], id)}, nil); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: fmt.Sprintf(spec[2], id)}, nil

	case "create_ad_post":
		text := a.str("text")
		if strings.TrimSpace(text) == "" && len(a.strings("media_keys")) == 0 {
			return errResult("text is required"), nil
		}
		as := strings.TrimSpace(a.str("as_user_id"))
		if as == "" {
			s.mu.Lock()
			as = s.uid
			s.mu.Unlock()
		}
		if !xDigits(as) {
			return errResult("as_user_id is required (the numeric id of one of the ad account's users)"), nil
		}
		q := url.Values{"as_user_id": {as}, "nullcast": {"true"}}
		if text != "" {
			q.Set("text", text)
		}
		if _, ok := a["nullcast"]; ok {
			q.Set("nullcast", strconv.FormatBool(a.boolean("nullcast")))
		}
		for _, k := range []string{"card_uri", "name", "conversation_settings"} {
			if v := strings.TrimSpace(a.str(k)); v != "" {
				q.Set(k, v)
			}
		}
		if mk := a.strings("media_keys"); len(mk) > 0 {
			q.Set("media_keys", strings.Join(mk, ","))
		}
		var one xadsOne
		if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("accounts", acct, "tweet"), Query: q}, &one); err != nil {
			return xToolErr(err)
		}
		id := one.Data["id_str"]
		if id == nil {
			id = one.Data["id"]
		}
		kind := "promoted-only post"
		if q.Get("nullcast") == "false" {
			kind = "post"
		}
		return &Result{Text: fmt.Sprintf("Created %s %v: promote it with promote_post.", kind, id)}, nil
	}
	return nil, ErrUnknownTool
}

// change applies a status or budget change to a campaign or line item and
// says what it was before and what it is after.
func (s *xadsSession) change(ctx context.Context, acct, kind, id string, q url.Values, what string) (*Result, error) {
	var before xadsOne
	if err := s.get(ctx, xadsPath("accounts", acct, kind, id), nil, &before); err != nil {
		return xToolErr(err)
	}
	var after xadsOne
	if err := s.call(ctx, oauth1Request{Method: http.MethodPut, Path: xadsPath("accounts", acct, kind, id), Query: q}, &after); err != nil {
		return xToolErr(err)
	}
	if after.Data == nil {
		after.Data = map[string]any{}
	}
	label := strings.ReplaceAll(strings.TrimSuffix(kind, "s"), "_", " ")
	nameOf := ""
	if n, _ := before.Data["name"].(string); n != "" {
		nameOf = " (" + n + ")"
	}
	var b strings.Builder
	switch what {
	case "activate":
		fmt.Fprintf(&b, "Activated %s %s%s: status %v (was %v). Budget now %s (was %s).", label, id, nameOf, after.Data["entity_status"], before.Data["entity_status"], xadsBudgetOf(after.Data), xadsBudgetOf(before.Data))
		if cur, _ := after.Data["currency"].(string); cur != "" {
			fmt.Fprintf(&b, " It may spend up to %s %s a day from now.", xadsMicrosText(xadsInt(q.Get("daily_budget_amount_local_micro"))), cur)
		}
		if kind == "line_items" {
			if cid, _ := after.Data["campaign_id"].(string); cid != "" && xadsIDRe.MatchString(cid) {
				var camp xadsOne
				if s.get(ctx, xadsPath("accounts", acct, "campaigns", cid), nil, &camp) == nil {
					if st, _ := camp.Data["entity_status"].(string); st != "" && !strings.EqualFold(st, "ACTIVE") {
						fmt.Fprintf(&b, " Its campaign %s is %s, so nothing serves until the campaign is activated too (activate_campaign, only if the user asks).", cid, st)
					}
				}
			}
		}
	default:
		fmt.Fprintf(&b, "Changed the budget of %s %s%s: %s (was %s). Status %v, unchanged.", label, id, nameOf, xadsBudgetOf(after.Data), xadsBudgetOf(before.Data), after.Data["entity_status"])
		if xadsActive(after.Data["entity_status"]) {
			b.WriteString(" It is active: the new budget applies now.")
		}
	}
	return &Result{Text: b.String()}, nil
}

func xadsInt(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// xadsEnums are the line item settings that take upper-case constants.
var xadsEnums = map[string]bool{"objective": true, "product_type": true, "placements": true, "bid_strategy": true, "goal": true, "pay_by": true, "audience_expansion": true}

// xadsLineItemParams copies the line item settings a call gives, never a
// status or a budget.
func xadsLineItemParams(a args, q url.Values) error {
	for _, k := range []string{"name", "objective", "product_type", "placements", "start_time", "end_time", "bid_strategy", "goal", "pay_by", "frequency_cap", "duration_in_days", "audience_expansion", "advertiser_domain", "categories", "primary_web_event_tag", "android_app_store_identifier", "ios_app_store_identifier", "standard_delivery"} {
		raw, ok := a[k]
		if !ok || string(raw) == "null" {
			continue
		}
		v := strings.TrimSpace(a.str(k))
		if list := a.strings(k); len(list) > 0 {
			v = strings.Join(list, ",")
		}
		if v == "" {
			continue
		}
		if xadsEnums[k] {
			v = strings.ToUpper(v)
		}
		q.Set(k, v)
	}
	if m, ok, err := xadsAmount(a, "bid_amount"); err != nil {
		return err
	} else if ok {
		q.Set("bid_amount_local_micro", strconv.FormatInt(m, 10))
	}
	return xadsExtra(a, q)
}

// xadsExtra copies the extra parameters of a create or update call,
// refusing a status or a budget: those have their own tools.
func xadsExtra(a args, q url.Values) error {
	raw, ok := a["extra"]
	if !ok || string(raw) == "null" {
		return nil
	}
	extra, err := xQuery(raw)
	if err != nil {
		return errors.New("extra must be an object of parameters")
	}
	for k, vs := range extra {
		if xadsSpendKey(k) || strings.EqualFold(k, "entity_status") {
			return fmt.Errorf("extra may not set %s: the status changes through activate_* and pause_*, budgets through update_budget", k)
		}
		q[k] = vs
	}
	return nil
}

// xadsCriteria reads targeting criteria; with a line item, each one names it.
func xadsCriteria(a args, lineItem string) ([]map[string]any, error) {
	var list []struct {
		Type     string `json:"targeting_type"`
		Value    any    `json:"targeting_value"`
		Operator string `json:"operator_type"`
	}
	if raw, ok := a["criteria"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, errors.New("criteria must be a list of {targeting_type, targeting_value, operator_type}")
		}
	}
	if len(list) == 0 {
		return nil, errors.New("criteria is required")
	}
	out := make([]map[string]any, 0, len(list))
	for i, c := range list {
		t := strings.ToUpper(strings.TrimSpace(c.Type))
		v := strings.TrimSpace(fmt.Sprint(c.Value))
		if c.Value == nil {
			v = ""
		}
		if f, ok := c.Value.(float64); ok {
			v = strconv.FormatFloat(f, 'f', -1, 64)
		}
		if t == "" || v == "" {
			return nil, fmt.Errorf("criterion %d needs targeting_type and targeting_value", i+1)
		}
		m := map[string]any{"targeting_type": t, "targeting_value": v}
		if op := strings.ToUpper(strings.TrimSpace(c.Operator)); op != "" {
			m["operator_type"] = op
		}
		if lineItem != "" {
			m["line_item_id"] = lineItem
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *xadsSession) targetingOptions(ctx context.Context, a args) (*Result, error) {
	kinds := map[string]bool{"locations": true, "interests": true, "languages": true, "platforms": true, "devices": true, "events": true, "conversations": true, "network_operators": true, "platform_versions": true, "app_store_categories": true, "tv_markets": true, "tv_shows": true}
	kind := strings.ToLower(strings.TrimSpace(a.str("type")))
	if !kinds[kind] {
		return errResult("type is one of locations, interests, languages, platforms, devices, events, conversations, network_operators, platform_versions, app_store_categories, tv_markets, tv_shows"), nil
	}
	q := url.Values{}
	if n := a.integer("count", 0, 1, 1000); n > 0 {
		q.Set("count", strconv.Itoa(n))
	}
	for _, k := range []string{"q", "location_type", "country_code", "os_type", "locale", "cursor"} {
		if v := strings.TrimSpace(a.str(k)); v != "" {
			q.Set(k, v)
		}
	}
	return s.list(ctx, xadsPath("targeting_criteria", kind), q, xadsOptionCols, "Nothing matches.")
}

// ---- stats ----

// xadsWhen reads a stats bound: a date (passed as is: the Ads API takes it
// as the account's midnight) or a time, put on the hour as the API needs.
func xadsWhen(s string) (string, time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return s, t, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC().Truncate(time.Hour)
			return t.Format(time.RFC3339), t, nil
		}
	}
	return "", time.Time{}, fmt.Errorf("unreadable time %q (YYYY-MM-DD or ISO 8601)", s)
}

func (s *xadsSession) stats(ctx context.Context, acct string, a args) (*Result, error) {
	entity := strings.ToUpper(strings.TrimSpace(a.str("entity")))
	if entity == "" {
		return errResult("entity is required"), nil
	}
	ids := a.strings("entity_ids")
	if len(ids) == 0 && entity == "ACCOUNT" {
		ids = []string{acct}
	}
	if len(ids) == 0 || len(ids) > 20 {
		return errResult("entity_ids takes 1 to 20 ids"), nil
	}
	for _, id := range ids {
		if !xadsIDRe.MatchString(strings.TrimSpace(id)) {
			return errResult("%q is not an Ads API id", id), nil
		}
	}
	end := time.Now().UTC().Truncate(time.Hour)
	endS := end.Format(time.RFC3339)
	var err error
	if v := a.str("end_time"); v != "" {
		if endS, end, err = xadsWhen(v); err != nil {
			return errResult("%v", err), nil
		}
	}
	start := end.Add(-7 * 24 * time.Hour)
	startS := start.Format(time.RFC3339)
	if len(endS) == len("2006-01-02") {
		startS = start.Format("2006-01-02")
	}
	if v := a.str("start_time"); v != "" {
		if startS, start, err = xadsWhen(v); err != nil {
			return errResult("%v", err), nil
		}
	}
	if !end.After(start) {
		return errResult("end_time must be after start_time"), nil
	}
	groups := a.strings("metric_groups")
	if len(groups) == 0 {
		groups = []string{"ENGAGEMENT", "BILLING"}
	}
	q := url.Values{
		"entity": {entity}, "entity_ids": {strings.Join(ids, ",")}, "start_time": {startS}, "end_time": {endS},
		"granularity": {"TOTAL"}, "metric_groups": {strings.Join(groups, ",")}, "placement": {"ALL_ON_TWITTER"},
	}
	for _, k := range []string{"granularity", "placement"} {
		if v := strings.ToUpper(strings.TrimSpace(a.str(k))); v != "" {
			q.Set(k, v)
		}
	}
	seg := strings.ToUpper(strings.TrimSpace(a.str("segmentation_type")))
	if seg == "" && end.Sub(start) <= 7*24*time.Hour {
		var out xadsStats
		if err := s.get(ctx, xadsPath("stats", "accounts", acct), q, &out); err != nil {
			return xToolErr(err)
		}
		return &Result{Text: xadsRenderStats(&out, q)}, nil
	}
	// Longer than 7 days, or segmented: an asynchronous job.
	if seg != "" {
		q.Set("segmentation_type", seg)
	}
	for _, k := range []string{"country", "platform"} {
		if v := strings.TrimSpace(a.str(k)); v != "" {
			q.Set(k, v)
		}
	}
	var job struct {
		Data struct {
			IDStr string `json:"id_str"`
		} `json:"data"`
	}
	if err := s.call(ctx, oauth1Request{Method: http.MethodPost, Path: xadsPath("stats", "jobs", "accounts", acct), Query: q}, &job); err != nil {
		return xToolErr(err)
	}
	if job.Data.IDStr == "" {
		return errResult("X Ads did not return a job id"), nil
	}
	return s.statsJob(ctx, acct, job.Data.IDStr, s.wait)
}

// statsJob looks at a stats job, waiting up to wait for it, and reads its
// file when it is done.
func (s *xadsSession) statsJob(ctx context.Context, acct, job string, wait time.Duration) (*Result, error) {
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Add(-5*time.Second).Before(deadline) {
		deadline = d.Add(-5 * time.Second)
	}
	for {
		var out struct {
			Data []struct {
				Status string `json:"status"`
				URL    string `json:"url"`
			} `json:"data"`
		}
		if err := s.get(ctx, xadsPath("stats", "jobs", "accounts", acct), url.Values{"job_ids": {job}}, &out); err != nil {
			return xToolErr(err)
		}
		if len(out.Data) == 0 {
			return errResult("no stats job %s on ad account %s", job, acct), nil
		}
		st := strings.ToUpper(out.Data[0].Status)
		switch {
		case st == "SUCCESS" && out.Data[0].URL != "":
			return s.statsFile(ctx, out.Data[0].URL)
		case st == "FAILED":
			return errResult("X Ads could not compute stats job %s; try a shorter range or fewer entities", job), nil
		}
		if time.Now().Add(s.poll).After(deadline) {
			return &Result{Text: fmt.Sprintf("Stats job %s is still %s at X. Call stats_job with job_id=%q in a minute for the result.", job, strings.ToLower(st), job)}, nil
		}
		if err := s.sleep(ctx, s.poll); err != nil {
			return nil, err
		}
	}
}

// statsFile reads a finished job's gzipped file. It is a plain download
// from X's file host: no credentials go with it, and it goes through the
// dialer like everything else.
func (s *xadsSession) statsFile(ctx context.Context, link string) (*Result, error) {
	u, err := s.g.ValidateURL(link)
	if err != nil {
		return errResult("the stats file's address was refused"), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return errResult("the stats file's address is not valid"), nil
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	res, err := s.files.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return errResult("the stats file could not be downloaded"), nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errResult("the stats file answered %d", res.StatusCode), nil
	}
	const limit = 32 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit {
		return errResult("the stats file is too large; ask for fewer entities or a shorter range"), nil
	}
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return errResult("the stats file is not readable"), nil
		}
		data, err = io.ReadAll(io.LimitReader(zr, 4*limit+1))
		if err != nil || len(data) > 4*limit {
			return errResult("the stats file is too large; ask for fewer entities or a shorter range"), nil
		}
	}
	var out xadsStats
	if err := json.Unmarshal(data, &out); err != nil {
		return errResult("the stats file is not JSON"), nil
	}
	q := url.Values{}
	if out.Request.Params != nil {
		for _, k := range []string{"entity", "start_time", "end_time", "granularity", "placement", "segmentation_type"} {
			if v, ok := out.Request.Params[k].(string); ok {
				q.Set(k, v)
			}
		}
	}
	return &Result{Text: xadsRenderStats(&out, q)}, nil
}

type xadsStats struct {
	Data []struct {
		ID     string `json:"id"`
		IDData []struct {
			Segment map[string]any             `json:"segment"`
			Metrics map[string]json.RawMessage `json:"metrics"`
		} `json:"id_data"`
	} `json:"data"`
	Request struct {
		Params map[string]any `json:"params"`
	} `json:"request"`
}

// xadsMetric writes one metric: a number for a total, a series otherwise;
// amounts in micros are written in currency units.
func xadsMetric(name string, raw json.RawMessage) (string, string) {
	micro := strings.HasSuffix(name, "_local_micro")
	label := strings.TrimSuffix(name, "_local_micro")
	var nums []*float64
	if json.Unmarshal(raw, &nums) == nil {
		parts := make([]string, 0, len(nums))
		for _, n := range nums {
			switch {
			case n == nil:
				parts = append(parts, "-")
			case micro:
				parts = append(parts, xadsMoney(*n))
			default:
				parts = append(parts, xNum(*n))
			}
		}
		if len(parts) == 1 {
			return label, parts[0]
		}
		return label, "[" + strings.Join(parts, ", ") + "]"
	}
	return label, string(raw)
}

func xadsRenderStats(out *xadsStats, q url.Values) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s stats, %s to %s (%s, %s):\n", q.Get("entity"), q.Get("start_time"), q.Get("end_time"), q.Get("granularity"), q.Get("placement"))
	if len(out.Data) == 0 {
		b.WriteString("no data for these entities in this period.")
		return b.String()
	}
	for _, d := range out.Data {
		for _, idd := range d.IDData {
			label := d.ID
			if idd.Segment != nil {
				if n, _ := idd.Segment["segment_name"].(string); n != "" {
					label += " · " + n
				}
			}
			keys := make([]string, 0, len(idd.Metrics))
			for k, v := range idd.Metrics {
				if string(v) != "null" && len(v) > 0 {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			if len(keys) == 0 {
				b.WriteString(label + ": no activity\n")
				continue
			}
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				n, v := xadsMetric(k, idd.Metrics[k])
				parts = append(parts, n+" "+v)
			}
			b.WriteString(label + ": " + strings.Join(parts, " · ") + "\n")
		}
	}
	return clipOutput(b.String())
}

// ---- api_request ----

func (s *xadsSession) apiRequest(ctx context.Context, a args) (*Result, error) {
	r, err := xBuildRequest(a, "/"+xadsVersion+"/")
	if err != nil {
		return errResult("%v", err), nil
	}
	if err := xadsSpendGuard(r.req.Method, r.req.Path, r.req.Query, r.req.Form, r.body); err != nil {
		return errResult("%v", err), nil
	}
	for _, m := range xadsAccountInPath.FindAllStringSubmatch(r.req.Path, -1) {
		if !s.allowed(m[1]) {
			return errResult("ad account %s is not one of the ad accounts this connector may use", m[1]), nil
		}
	}
	if allowed := s.cfg.list("allowedAccountIds"); len(allowed) > 0 && strings.TrimSuffix(r.req.Path, "/") == xadsPath("accounts") {
		// The account listing is narrowed to the allowed ones.
		ids := allowed
		if asked := xSplit(r.req.Query.Get("account_ids")); len(asked) > 0 {
			ids = nil
			for _, id := range asked {
				if xContains(allowed, id) {
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				return errResult("none of these ad accounts is one this connector may use"), nil
			}
		}
		r.req.Query.Set("account_ids", strings.Join(ids, ","))
	}
	res, err := s.c.do(ctx, r.req)
	if err != nil {
		return xToolErr(err)
	}
	return xRawResult(res, "ads", s.c.scrub), nil
}
