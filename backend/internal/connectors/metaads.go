package connectors

import (
	"bytes"
	"context"
	"encoding/base64"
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

// Meta Ads: the Marketing API on the customer's ad accounts. Reporting,
// and building campaigns, ad sets, creatives and ads, which are always
// created paused. Nothing spends until an activate_* tool is called, which
// takes the daily budget as a parameter and sets it with the activation;
// budgets change only through update_budget. The generic api_request
// refuses activations and budgets (meta.go).

func init() { register(metaAdsConnector{}) }

type metaAdsConnector struct {
	// base is the Graph API root: Meta's when empty (tests point it at a
	// fake).
	base string
}

var metaAdsPermissions = []string{"ads_read", "ads_management", "business_management", "pages_show_list", "pages_read_engagement"}

var metaAdsNeed = map[string]string{
	"list_ad_accounts": "ads_read", "get_ad_account": "ads_read", "insights": "ads_read", "list_campaigns": "ads_read",
	"list_ad_sets": "ads_read", "list_ads": "ads_read", "get_campaign": "ads_read", "get_ad_set": "ads_read", "get_ad": "ads_read",
	"get_creative": "ads_read", "list_creatives": "ads_read", "ad_preview": "ads_read", "list_audiences": "ads_read",
	"targeting_search": "ads_read", "reach_estimate": "ads_read", "list_pixels": "ads_read", "list_ad_images": "ads_read",
	"list_activities": "ads_read", "list_pages": "pages_show_list",
}

func (metaAdsConnector) Spec() Spec {
	return Spec{
		Type: "meta_ads", Name: "Meta Ads", SecretKind: "credentials",
		Description: "Report on your Facebook and Instagram ads (spend, results, cost per result, ROAS, breakdowns) and build campaigns, ad sets, creatives and ads. Everything is created paused: ads go live only through an activation tool given the daily budget. Runs on your own Meta app's system user token.",
		SecretLabel: "System user access token", SecretHint: "EAA… from Business settings > System users, and the app secret if you want calls signed",
		SecretParts: metaSecretParts(),
		Fields: []Field{
			{Key: "adAccountIds", Label: "Allowed ad accounts", Type: "textarea", Placeholder: "act_1234567890", Hint: "Ad account ids, one per line (act_ optional). Empty: every ad account the token reaches. When set, the tools refuse any other account and its campaigns, ad sets and ads."},
			{Key: "defaultAdAccountId", Label: "Default ad account", Type: "text", Placeholder: "act_1234567890", Hint: "The account a tool uses when none is given. Not needed when the token reaches a single ad account."},
		},
		Docs: "/docs/connectors/meta#meta-ads",
	}
}

// metaActID writes an ad account id as the Graph API names it: act_<id>.
func metaActID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "act_") {
		return id
	}
	return "act_" + id
}

func (metaAdsConnector) Validate(cfg Config) (Config, error) {
	return metaValidateAssets(cfg, "adAccountIds", "defaultAdAccountId", "ad account", metaActID)
}

const (
	adsAccountParam = `"adAccountId":{"type":"string","description":"ad account id, act_… (list_ad_accounts). Optional with a default account, or when the token reaches one."}`
	adsPaging       = `"limit":{"type":"integer","description":"1 to 100, default 25"},"after":{"type":"string","description":"cursor from the previous page"}`
)

func (metaAdsConnector) Tools(cfg Config) []model.ToolSnapshot {
	acct := `{"type":"object","properties":{` + adsAccountParam + `,` + adsPaging + `}}`
	idOnly := func(key, desc string) string {
		return `{"type":"object","properties":{"` + key + `":{"type":"string","description":"` + desc + `"}},"required":["` + key + `"]}`
	}
	return []model.ToolSnapshot{
		tool("whoami", "Who is the token", "The account behind the token (usually a system user), its app, expiry, granted and missing permissions, and the ad accounts it reaches.", `{"type":"object","properties":{}}`, true, false),
		tool("list_ad_accounts", "List ad accounts", "The ad accounts the token reaches (within the allowed ones): id, name, status, currency, time zone, amount spent, spending cap, business.", `{"type":"object","properties":{}}`, true, false),
		tool("get_ad_account", "Get an ad account", "An ad account's details: status and why disabled, currency, time zone, amount spent, balance, spending cap, minimum daily budget, business.", `{"type":"object","properties":{`+adsAccountParam+`}}`, true, false),
		tool("insights", "Ads insights", "Performance of an ad account, campaign, ad set or ad: spend, impressions, reach, frequency, clicks, CTR, CPC, CPM, actions (results by type), cost per action, purchase ROAS. `level` splits it by campaign, adset or ad; `datePreset` (today, yesterday, last_7d, last_14d, last_30d, last_90d, this_month, last_month, this_quarter, this_year, maximum…; default last_30d) or `since`/`until` (YYYY-MM-DD); `timeIncrement` 1 for daily rows, monthly, or a number of days; `breakdowns` (age, gender, country, region, publisher_platform, platform_position, device_platform, impression_device…); `actionBreakdowns`; `fields` replaces the default metrics. Large reports run as Meta report jobs, polled by the tool; one still running returns a reportRunId to call again with.",
			`{"type":"object","properties":{`+adsAccountParam+`,"objectId":{"type":"string","description":"a campaign, ad set or ad id instead of the account"},"level":{"type":"string","enum":["account","campaign","adset","ad"]},"datePreset":{"type":"string"},"since":{"type":"string"},"until":{"type":"string"},"timeIncrement":{"type":"string"},"breakdowns":{"type":"array","items":{"type":"string"}},"actionBreakdowns":{"type":"array","items":{"type":"string"}},"fields":{"type":"array","items":{"type":"string"}},"filtering":{"type":"array","description":"like [{\"field\":\"campaign.name\",\"operator\":\"CONTAIN\",\"value\":\"summer\"}]","items":{"type":"object"}},"sort":{"type":"string","description":"like spend_descending"},"attributionWindows":{"type":"array","items":{"type":"string"},"description":"like [\"7d_click\",\"1d_view\"]"},"async":{"type":"boolean","description":"run as a report job"},"reportRunId":{"type":"string","description":"get the result of a report job"},`+adsPaging+`}}`, true, false),
		tool("list_campaigns", "List campaigns", "An ad account's campaigns: objective, status, delivery, budgets (in the account currency), bid strategy, dates. `statuses` filters by delivery status (ACTIVE, PAUSED, ARCHIVED, WITH_ISSUES…).",
			`{"type":"object","properties":{`+adsAccountParam+`,"statuses":{"type":"array","items":{"type":"string"}},`+adsPaging+`}}`, true, false),
		tool("list_ad_sets", "List ad sets", "The ad sets of a campaign (campaignId) or of an ad account: status, budgets, optimization goal, billing event, bid, schedule, targeting.",
			`{"type":"object","properties":{`+adsAccountParam+`,"campaignId":{"type":"string"},"statuses":{"type":"array","items":{"type":"string"}},`+adsPaging+`}}`, true, false),
		tool("list_ads", "List ads", "The ads of an ad set (adSetId), a campaign (campaignId) or an ad account: status, delivery, creative, review issues.",
			`{"type":"object","properties":{`+adsAccountParam+`,"campaignId":{"type":"string"},"adSetId":{"type":"string"},"statuses":{"type":"array","items":{"type":"string"}},`+adsPaging+`}}`, true, false),
		tool("get_campaign", "Get a campaign", "One campaign with all its settings.", idOnly("campaignId", "campaign id"), true, false),
		tool("get_ad_set", "Get an ad set", "One ad set with its budget, schedule, optimization, bid, targeting and promoted object.", idOnly("adSetId", "ad set id"), true, false),
		tool("get_ad", "Get an ad", "One ad with its creative, delivery status, review feedback and issues.", idOnly("adId", "ad id"), true, false),
		tool("get_creative", "Get a creative", "One ad creative: text, link, image or video, call to action, story spec.", idOnly("creativeId", "creative id"), true, false),
		tool("list_creatives", "List creatives", "An ad account's creatives: name, title, text, image, call to action, the post they run as.", acct, true, false),
		tool("ad_preview", "Preview an ad", "A preview link (valid 24 hours) of an ad or a creative in a placement. `adFormat`: MOBILE_FEED_STANDARD (default), DESKTOP_FEED_STANDARD, INSTAGRAM_STANDARD, INSTAGRAM_STORY, INSTAGRAM_REELS, FACEBOOK_REELS_MOBILE, FACEBOOK_STORY_MOBILE, RIGHT_COLUMN_STANDARD, MARKETPLACE_MOBILE…",
			`{"type":"object","properties":{"adId":{"type":"string"},"creativeId":{"type":"string"},"adFormat":{"type":"string"}}}`, true, false),
		tool("list_audiences", "List audiences", "An ad account's custom and lookalike audiences (size, delivery status, retention), or its saved audiences with `saved: true`.",
			`{"type":"object","properties":{`+adsAccountParam+`,"saved":{"type":"boolean"},`+adsPaging+`}}`, true, false),
		tool("targeting_search", "Search targeting options", "Find ids for targeting: `type` interest (default), interest_suggestion (q is a comma-separated list of interests), location (with `locationTypes`: country, region, city, zip, geo_market…), locale, category (with `class`: behaviors, demographics, life_events, industries, income, family_statuses, user_device), work_position, employer, school, major.",
			`{"type":"object","properties":{"type":{"type":"string","enum":["interest","interest_suggestion","location","locale","category","work_position","employer","school","major"]},"q":{"type":"string"},"locationTypes":{"type":"array","items":{"type":"string"}},"class":{"type":"string"},"limit":{"type":"integer","description":"1 to 100, default 25"}}}`, true, false),
		tool("reach_estimate", "Estimate an audience", "The estimated audience size of a targeting spec in an ad account; with `optimizationGoal`, Meta's delivery estimate for it.",
			`{"type":"object","properties":{`+adsAccountParam+`,"targeting":{"type":"object","description":"a targeting spec, like {\"geo_locations\":{\"countries\":[\"FR\"]},\"age_min\":25,\"age_max\":45}"},"optimizationGoal":{"type":"string"}},"required":["targeting"]}`, true, false),
		tool("list_pixels", "List pixels", "An ad account's pixels (datasets) and when each last received an event.", acct, true, false),
		tool("list_ad_images", "List ad images", "An ad account's image library: hash (to use in a creative), name, size.", acct, true, false),
		tool("list_activities", "Account activity", "An ad account's change history: who changed what and when (budgets, statuses, creations).", acct, true, false),
		tool("list_pages", "Pages for ads", "The Facebook Pages an ad account can advertise for (the pageId of a creative).", acct, true, false),
		tool("create_campaign", "Create a campaign", "Create a campaign, always PAUSED. `objective`: OUTCOME_AWARENESS, OUTCOME_TRAFFIC, OUTCOME_ENGAGEMENT, OUTCOME_LEADS, OUTCOME_APP_PROMOTION, OUTCOME_SALES. `dailyBudget` (in the account currency) makes it a campaign budget (Advantage campaign budget); without it, each ad set carries its own. `specialAdCategories` is required by Meta for housing, employment, financial products, politics, gambling (with `specialAdCategoryCountries`); empty otherwise.",
			`{"type":"object","properties":{`+adsAccountParam+`,"name":{"type":"string"},"objective":{"type":"string","enum":["OUTCOME_AWARENESS","OUTCOME_TRAFFIC","OUTCOME_ENGAGEMENT","OUTCOME_LEADS","OUTCOME_APP_PROMOTION","OUTCOME_SALES"]},"specialAdCategories":{"type":"array","items":{"type":"string"}},"specialAdCategoryCountries":{"type":"array","items":{"type":"string"}},"dailyBudget":{"type":"number","description":"campaign daily budget in the account currency, like 25.50"},"bidStrategy":{"type":"string","enum":["LOWEST_COST_WITHOUT_CAP","LOWEST_COST_WITH_BID_CAP","COST_CAP","LOWEST_COST_WITH_MIN_ROAS"]},"startTime":{"type":"string"},"stopTime":{"type":"string"}},"required":["name","objective"]}`, false, false),
		tool("create_ad_set", "Create an ad set", "Create an ad set in a campaign, always PAUSED. `dailyBudget` (account currency) is required unless the campaign carries the budget. `targeting` is a Meta targeting spec (ids from targeting_search), like {\"geo_locations\":{\"countries\":[\"FR\"]},\"age_min\":25,\"age_max\":55,\"targeting_automation\":{\"advantage_audience\":1}}. `optimizationGoal` (LINK_CLICKS, LANDING_PAGE_VIEWS, REACH, IMPRESSIONS, OFFSITE_CONVERSIONS, LEAD_GENERATION, POST_ENGAGEMENT, THRUPLAY, VALUE…) must fit the campaign objective; `promotedObject` names the pixel and event, the Page or the app when the goal needs one. In the EU, `dsaPayor` and `dsaBeneficiary` name who pays and who benefits (the account defaults apply otherwise).",
			`{"type":"object","properties":{"campaignId":{"type":"string"},"name":{"type":"string"},"dailyBudget":{"type":"number"},"optimizationGoal":{"type":"string"},"billingEvent":{"type":"string","description":"default IMPRESSIONS"},"targeting":{"type":"object"},"bidStrategy":{"type":"string"},"bidAmount":{"type":"number","description":"bid cap or cost cap in the account currency"},"startTime":{"type":"string"},"endTime":{"type":"string"},"promotedObject":{"type":"object"},"destinationType":{"type":"string"},"attributionSpec":{"type":"array","items":{"type":"object"}},"dsaPayor":{"type":"string"},"dsaBeneficiary":{"type":"string"}},"required":["campaignId","name","optimizationGoal","targeting"]}`, false, false),
		tool("upload_image", "Upload an ad image", "Add an image to an ad account's library from a public https URL; returns the image hash to use in create_creative.",
			`{"type":"object","properties":{`+adsAccountParam+`,"url":{"type":"string"},"name":{"type":"string"}},"required":["url"]}`, false, false),
		tool("create_creative", "Create a creative", "Create an ad creative. Either an existing post (`objectStoryId`, a Page post id; or `sourceInstagramMediaId`, an Instagram post), or a new link ad from `pageId` (list_pages), `link`, `message` (main text), `headline`, `description`, an image (`imageHash` from upload_image, or `imageUrl`) or a video (`videoId`), and `callToAction` (LEARN_MORE, SHOP_NOW, SIGN_UP, BOOK_NOW, CONTACT_US, DOWNLOAD, GET_OFFER, SUBSCRIBE…). `instagramUserId` runs it on that Instagram account too. `objectStorySpec`, `assetFeedSpec` and `degreesOfFreedomSpec` pass Meta's own specs as they are.",
			`{"type":"object","properties":{`+adsAccountParam+`,"name":{"type":"string"},"pageId":{"type":"string"},"instagramUserId":{"type":"string"},"link":{"type":"string"},"message":{"type":"string"},"headline":{"type":"string"},"description":{"type":"string"},"imageHash":{"type":"string"},"imageUrl":{"type":"string"},"videoId":{"type":"string"},"callToAction":{"type":"string"},"objectStoryId":{"type":"string"},"sourceInstagramMediaId":{"type":"string"},"objectStorySpec":{"type":"object"},"assetFeedSpec":{"type":"object"},"degreesOfFreedomSpec":{"type":"object"},"urlTags":{"type":"string"}},"required":["name"]}`, false, false),
		tool("create_ad", "Create an ad", "Create an ad in an ad set with a creative, always PAUSED. Meta reviews it once active.",
			`{"type":"object","properties":{"adSetId":{"type":"string"},"name":{"type":"string"},"creativeId":{"type":"string"},"trackingSpecs":{"type":"array","items":{"type":"object"}},"conversionDomain":{"type":"string"}},"required":["adSetId","name","creativeId"]}`, false, false),
		tool("update_campaign", "Update a campaign", "Change a campaign's settings other than its status and budget: `name`, and Meta fields in `fields` (bid_strategy, start_time, stop_time, special_ad_categories…). Use activate_*/pause_* for the status and update_budget for budgets.",
			`{"type":"object","properties":{"campaignId":{"type":"string"},"name":{"type":"string"},"fields":{"type":"object"}},"required":["campaignId"]}`, false, true),
		tool("update_ad_set", "Update an ad set", "Change an ad set's settings other than its status and budget: `name`, `targeting`, `bidAmount` (account currency), and Meta fields in `fields` (optimization_goal, bid_strategy, start_time, end_time, promoted_object, attribution_spec…).",
			`{"type":"object","properties":{"adSetId":{"type":"string"},"name":{"type":"string"},"targeting":{"type":"object"},"bidAmount":{"type":"number"},"fields":{"type":"object"}},"required":["adSetId"]}`, false, true),
		tool("update_ad", "Update an ad", "Change an ad's `name`, its creative (`creativeId`), or Meta fields in `fields` (tracking_specs, conversion_domain…), not its status.",
			`{"type":"object","properties":{"adId":{"type":"string"},"name":{"type":"string"},"creativeId":{"type":"string"},"fields":{"type":"object"}},"required":["adId"]}`, false, true),
		tool("update_budget", "Change a budget", "Change the budget of a campaign (when it carries the budget) or of an ad set, in the account currency: `dailyBudget`, or `lifetimeBudget` for one that has a lifetime budget; `spendCap` for a campaign's total cap (0 removes it). Call it only when the user asked for this budget. Returns the budget before and after.",
			`{"type":"object","properties":{"campaignId":{"type":"string"},"adSetId":{"type":"string"},"dailyBudget":{"type":"number"},"lifetimeBudget":{"type":"number"},"spendCap":{"type":"number"}}}`, false, true),
		tool("activate_campaign", "Activate a campaign", "Turn a campaign on, which can start spending. Call it ONLY when the user explicitly asked to activate this campaign. `dailyBudget` (account currency, required, no default: ask the user) is set with the activation: on the campaign when it carries the budget, else on its ad set (`adSetId` when it has several). Its ad sets and ads keep their own status: activate them too for delivery.",
			`{"type":"object","properties":{"campaignId":{"type":"string"},"dailyBudget":{"type":"number","description":"daily budget in the account currency, as the user stated it"},"adSetId":{"type":"string"}},"required":["campaignId","dailyBudget"]}`, false, false),
		tool("activate_ad_set", "Activate an ad set", "Turn an ad set on, which can start spending. Call it ONLY when the user explicitly asked to activate it. `dailyBudget` (account currency, required, no default: ask the user) is set with the activation: on the campaign when it carries the budget, else on the ad set.",
			`{"type":"object","properties":{"adSetId":{"type":"string"},"dailyBudget":{"type":"number","description":"daily budget in the account currency, as the user stated it"}},"required":["adSetId","dailyBudget"]}`, false, false),
		tool("activate_ad", "Activate an ad", "Turn an ad on (Meta reviews it first), which can start spending when its ad set and campaign are active. Call it ONLY when the user explicitly asked to activate it.", idOnly("adId", "ad id"), false, false),
		tool("pause_campaign", "Pause a campaign", "Pause a campaign: nothing under it is delivered.", idOnly("campaignId", "campaign id"), false, false),
		tool("pause_ad_set", "Pause an ad set", "Pause an ad set.", idOnly("adSetId", "ad set id"), false, false),
		tool("pause_ad", "Pause an ad", "Pause an ad.", idOnly("adId", "ad id"), false, false),
		tool("duplicate", "Duplicate", "Copy a campaign, an ad set or an ad; the copy is PAUSED. `deepCopy` copies what is under it too (Meta copies at most 3 ads this way). An ad set can be copied into another campaign (`campaignId`), an ad into another ad set (`adSetId`).",
			`{"type":"object","properties":{"type":{"type":"string","enum":["campaign","ad_set","ad"]},"id":{"type":"string"},"deepCopy":{"type":"boolean"},"renameSuffix":{"type":"string","description":"like \" - copy\""},"campaignId":{"type":"string"},"adSetId":{"type":"string"}},"required":["type","id"]}`, false, false),
		tool("create_custom_audience", "Create an audience", "Create an audience: `kind` customer_list (then add hashed people with api_request POST /{audience-id}/users), website (with `rule`, Meta's pixel rule), engagement (with `rule` on a Page or Instagram account), or lookalike (from `originAudienceId`, `ratio` 0.01 to 0.20, `country`).",
			`{"type":"object","properties":{`+adsAccountParam+`,"kind":{"type":"string","enum":["customer_list","website","engagement","lookalike"]},"name":{"type":"string"},"description":{"type":"string"},"customerFileSource":{"type":"string","enum":["USER_PROVIDED_ONLY","PARTNER_PROVIDED_ONLY","BOTH_USER_AND_PARTNER_PROVIDED"]},"rule":{"type":"object"},"retentionDays":{"type":"integer"},"prefill":{"type":"boolean"},"originAudienceId":{"type":"string"},"ratio":{"type":"number"},"country":{"type":"string"}},"required":["kind","name"]}`, false, false),
		tool("delete_campaign", "Delete a campaign", "Delete a campaign and everything under it, or archive it (`archive: true`: kept in reports, cannot run again). This cannot be undone.", `{"type":"object","properties":{"campaignId":{"type":"string"},"archive":{"type":"boolean"}},"required":["campaignId"]}`, false, true),
		tool("delete_ad_set", "Delete an ad set", "Delete an ad set and its ads, or archive it (`archive: true`). This cannot be undone.", `{"type":"object","properties":{"adSetId":{"type":"string"},"archive":{"type":"boolean"}},"required":["adSetId"]}`, false, true),
		tool("delete_ad", "Delete an ad", "Delete an ad, or archive it (`archive: true`). This cannot be undone.", `{"type":"object","properties":{"adId":{"type":"string"},"archive":{"type":"boolean"}},"required":["adId"]}`, false, true),
		tool("delete_creative", "Delete a creative", "Delete an ad creative no ad uses.", idOnly("creativeId", "creative id"), false, true),
		tool("delete_audience", "Delete an audience", "Delete a custom or lookalike audience.", idOnly("audienceId", "audience id"), false, true),
		metaRequestTool("e.g. act_123/customconversions, act_123/adrules_library, /{ad-id}/leads"),
	}
}

type metaAdsSession struct {
	*metaSession
	allowed map[string]bool

	cmu        sync.Mutex
	currencies map[string]string // act id → currency
	accounts   []string          // the ad accounts the token reaches, once listed
}

func (c metaAdsConnector) Open(ctx context.Context, d Dialer, cfg Config, secret []byte) (Session, error) {
	ms, err := openMetaSession(ctx, d, c.base, cfg, secret, "meta_ads", metaAdsPermissions)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, id := range cfg.list("adAccountIds") {
		allowed[metaActID(id)] = true
	}
	if len(allowed) == 0 {
		allowed = nil
	}
	return &metaAdsSession{metaSession: ms, allowed: allowed, currencies: map[string]string{}}, nil
}

func (s *metaAdsSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	res, err := s.call(ctx, name, a)
	if errors.Is(err, ErrUnknownTool) {
		return nil, err
	}
	if err != nil {
		need := metaAdsNeed[name]
		if need == "" {
			need = "ads_management"
		}
		return s.g.metaFailure(err, need), nil
	}
	return res, nil
}

// errNotAllowed is the allow-list's refusal of an account.
func adsNotAllowed(act string) error {
	return fmt.Errorf("the ad account %s is not among this connector's allowed ad accounts", act)
}

// account decides the ad account a call acts on.
func (s *metaAdsSession) account(ctx context.Context, a args) (string, error) {
	id := metaActID(a.str("adAccountId"))
	if id != "" {
		var err error
		if id, err = metaID("adAccountId", id); err != nil {
			return "", err
		}
	}
	if id == "" {
		id = metaActID(s.cfg.str("defaultAdAccountId", ""))
	}
	if id == "" {
		reach, err := s.reachable(ctx)
		if err != nil {
			return "", err
		}
		switch len(reach) {
		case 1:
			id = reach[0]
		case 0:
			return "", errors.New("the token reaches no ad account: assign the ad account to the system user (Business settings > System users > Assign assets)")
		default:
			return "", fmt.Errorf("adAccountId is required: the token reaches %d ad accounts (list_ad_accounts)", len(reach))
		}
	}
	if s.allowed != nil && !s.allowed[id] {
		return "", adsNotAllowed(id)
	}
	return id, nil
}

// reachable lists the allowed ad accounts the token reaches.
func (s *metaAdsSession) reachable(ctx context.Context) ([]string, error) {
	s.cmu.Lock()
	if s.accounts != nil {
		out := s.accounts
		s.cmu.Unlock()
		return out, nil
	}
	s.cmu.Unlock()
	var out struct {
		Data []struct {
			ID       string `json:"id"`
			Currency string `json:"currency"`
		} `json:"data"`
	}
	if err := s.g.get(ctx, "/me/adaccounts", url.Values{"fields": {"id,currency"}, "limit": {"100"}}, &out); err != nil {
		return nil, err
	}
	reach := []string{}
	s.cmu.Lock()
	defer s.cmu.Unlock()
	for _, a := range out.Data {
		if a.Currency != "" {
			s.currencies[a.ID] = a.Currency
		}
		if s.allowed == nil || s.allowed[a.ID] {
			reach = append(reach, a.ID)
		}
	}
	s.accounts = reach
	return reach, nil
}

// currency is an ad account's currency, read once.
func (s *metaAdsSession) currency(ctx context.Context, act string) (string, error) {
	s.cmu.Lock()
	cur := s.currencies[act]
	s.cmu.Unlock()
	if cur != "" {
		return cur, nil
	}
	var out struct {
		Currency string `json:"currency"`
	}
	if err := s.g.get(ctx, "/"+act, url.Values{"fields": {"currency"}}, &out); err != nil {
		return "", err
	}
	if out.Currency == "" {
		return "", fmt.Errorf("Meta gave no currency for %s", act)
	}
	s.cmu.Lock()
	s.currencies[act] = out.Currency
	s.cmu.Unlock()
	return out.Currency, nil
}

// owner is the ad account of a campaign, ad set, ad, creative or
// audience, refused when outside the allow-list.
func (s *metaAdsSession) owner(ctx context.Context, id string) (string, error) {
	var out struct {
		AccountID string `json:"account_id"`
	}
	if err := s.g.get(ctx, "/"+id, url.Values{"fields": {"account_id"}}, &out); err != nil {
		return "", err
	}
	if out.AccountID == "" {
		return "", fmt.Errorf("%s is not an object of an ad account", id)
	}
	act := metaActID(out.AccountID)
	if s.allowed != nil && !s.allowed[act] {
		return "", adsNotAllowed(act)
	}
	return act, nil
}

// allowPath is api_request's allow-list check: an ad account outside the
// list, or an object of one, is refused.
func (s *metaAdsSession) allowPath(ctx context.Context, path, _ string) error {
	if s.allowed == nil {
		return nil
	}
	first := metaFirstSegment(path)
	switch {
	case strings.HasPrefix(first, "act_"):
		if !s.allowed[first] {
			return adsNotAllowed(first)
		}
	case metaRootNodes[first]:
	default:
		// Any other object must belong to an allowed ad account.
		if _, err := s.owner(ctx, first); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			return fmt.Errorf("with an ad account allow-list, api_request reaches only objects of the allowed accounts: %v", s.g.redact(err.Error()))
		}
	}
	return nil
}

// metaRootNodes are the Graph roots that are no ad object: the token's own
// node and the searches.
var metaRootNodes = map[string]bool{"me": true, "search": true, "ig_hashtag_search": true, "debug_token": true, "app": true}

// ---- money ----

// metaNoMinor are the currencies Meta counts in whole units (offset 1);
// every other is counted in hundredths.
var metaNoMinor = map[string]bool{"CLP": true, "COP": true, "CRC": true, "HUF": true, "ISK": true, "IDR": true, "JPY": true, "KRW": true, "PYG": true, "TWD": true, "VND": true}

func metaOffset(cur string) float64 {
	if metaNoMinor[strings.ToUpper(cur)] {
		return 1
	}
	return 100
}

// metaMinor converts an amount in the account currency into the minor
// units Meta takes (cents for EUR and USD, yen for JPY).
func metaMinor(amount float64, cur string) (int64, error) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 {
		return 0, errors.New("the amount must be a positive number in the account currency")
	}
	v := math.Round(amount * metaOffset(cur))
	if v < 1 || v > 1e15 {
		return 0, fmt.Errorf("%v %s is not an amount Meta takes", amount, cur)
	}
	return int64(v), nil
}

// metaMoney writes minor units as an amount: "25.50 EUR". Empty or zero
// is "".
func metaMoney(v any, cur string) string {
	s := strings.TrimSpace(metaValue(v))
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n == 0 {
		return ""
	}
	off := metaOffset(cur)
	if off == 1 {
		return strconv.FormatFloat(n, 'f', 0, 64) + " " + cur
	}
	return strconv.FormatFloat(n/off, 'f', 2, 64) + " " + cur
}

// metaMoneyKeys are the fields Meta gives in minor units.
var metaMoneyKeys = []string{"daily_budget", "lifetime_budget", "budget_remaining", "spend_cap", "bid_amount", "amount_spent", "balance", "min_daily_budget"}

// moneyIn rewrites the money fields of an object (and of each item of a
// listing) as amounts in the currency.
func metaMoneyIn(data []byte, cur string) []byte {
	v, err := metaDecode(data)
	if err != nil || cur == "" {
		return data
	}
	conv := func(m map[string]any) {
		for _, k := range metaMoneyKeys {
			if x, ok := m[k]; ok {
				m[k] = metaMoney(x, cur)
			}
		}
	}
	if m, ok := v.(map[string]any); ok {
		conv(m)
		if list, ok := m["data"].([]any); ok {
			for _, it := range list {
				if im, ok := it.(map[string]any); ok {
					conv(im)
				}
			}
		}
	}
	out, err := json.Marshal(v)
	if err != nil {
		return data
	}
	return out
}

// amount reads a money argument; present reports whether it was given.
func (a args) amount(key string) (v float64, present bool, err error) {
	raw, ok := a[key]
	if !ok || string(raw) == "null" {
		return 0, false, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, true, fmt.Errorf("%s must be a number in the account currency", key)
		}
		s = strings.TrimSpace(strings.ReplaceAll(s, ",", "."))
		if v, err = strconv.ParseFloat(s, 64); err != nil {
			return 0, true, fmt.Errorf("%s must be a number in the account currency", key)
		}
	}
	return v, true, nil
}

// ---- tools ----

var adsAccountStatus = map[string]string{"1": "ACTIVE", "2": "DISABLED", "3": "UNSETTLED", "7": "PENDING_RISK_REVIEW", "8": "PENDING_SETTLEMENT", "9": "IN_GRACE_PERIOD", "100": "PENDING_CLOSURE", "101": "CLOSED", "201": "ANY_ACTIVE", "202": "ANY_CLOSED"}

const (
	adsCampaignFields = "id,name,objective,status,effective_status,daily_budget,lifetime_budget,budget_remaining,bid_strategy,spend_cap,special_ad_categories,start_time,stop_time,created_time"
	adsAdSetFields    = "id,name,campaign_id,status,effective_status,daily_budget,lifetime_budget,budget_remaining,optimization_goal,billing_event,bid_strategy,bid_amount,start_time,end_time,targeting"
	adsAdFields       = "id,name,adset_id,campaign_id,status,effective_status,creative{id,name},created_time,issues_info"
)

func (s *metaAdsSession) call(ctx context.Context, name string, a args) (*Result, error) {
	switch name {
	case "whoami":
		return s.whoami(ctx)
	case "list_ad_accounts":
		var out struct {
			Data []struct {
				ID       string      `json:"id"`
				Name     string      `json:"name"`
				Status   json.Number `json:"account_status"`
				Currency string      `json:"currency"`
				TZ       string      `json:"timezone_name"`
				Spent    string      `json:"amount_spent"`
				Cap      string      `json:"spend_cap"`
				Business *struct {
					Name string `json:"name"`
				} `json:"business"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/me/adaccounts", url.Values{"fields": {"id,name,account_status,currency,timezone_name,amount_spent,spend_cap,business{name}"}, "limit": {"100"}}, &out); err != nil {
			return nil, err
		}
		rows := [][]any{}
		for _, ac := range out.Data {
			if s.allowed != nil && !s.allowed[ac.ID] {
				continue
			}
			biz := ""
			if ac.Business != nil {
				biz = ac.Business.Name
			}
			st := adsAccountStatus[ac.Status.String()]
			if st == "" {
				st = ac.Status.String()
			}
			rows = append(rows, []any{ac.ID, ac.Name, st, ac.Currency, ac.TZ, metaMoney(ac.Spent, ac.Currency), metaMoney(ac.Cap, ac.Currency), biz})
		}
		if len(rows) == 0 {
			return &Result{Text: "The token reaches no ad account (within the allowed ones). Assign the ad accounts to the system user in Business settings > System users > Assign assets."}, nil
		}
		return &Result{Text: table([]string{"id", "name", "status", "currency", "time zone", "spent", "spending cap", "business"}, rows, false)}, nil
	case "get_ad_account":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act, query: url.Values{"fields": {"id,account_id,name,account_status,disable_reason,currency,timezone_name,amount_spent,balance,spend_cap,min_daily_budget,is_prepay_account,business{id,name},owner,created_time"}}})
		if err != nil {
			return nil, err
		}
		var cur struct {
			Currency string `json:"currency"`
		}
		_ = json.Unmarshal(data, &cur)
		return &Result{Text: s.g.object(metaMoneyIn(data, cur.Currency))}, nil
	case "insights":
		return s.insights(ctx, a)
	case "list_campaigns":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		return s.listing(ctx, act, "/"+act+"/campaigns", adsCampaignFields, a, metaCols("id", "name", "objective", "status", "delivery=effective_status", "daily=daily_budget", "lifetime=lifetime_budget", "remaining=budget_remaining", "bid=bid_strategy", "start=start_time", "stop=stop_time"), "No campaign.")
	case "list_ad_sets":
		path, act, err := s.parentPath(ctx, a, "adsets", "campaignId")
		if err != nil {
			return errResult("%v", err), nil
		}
		return s.listing(ctx, act, path, adsAdSetFields, a, metaCols("id", "name", "campaign=campaign_id", "status", "delivery=effective_status", "daily=daily_budget", "lifetime=lifetime_budget", "goal=optimization_goal", "billing=billing_event", "bid=bid_amount", "start=start_time", "end=end_time", "targeting"), "No ad set.")
	case "list_ads":
		path, act, err := s.parentPath(ctx, a, "ads", "adSetId", "campaignId")
		if err != nil {
			return errResult("%v", err), nil
		}
		return s.listing(ctx, act, path, adsAdFields, a, metaCols("id", "name", "ad_set=adset_id", "campaign=campaign_id", "status", "delivery=effective_status", "creative=creative.id", "created=created_time", "issues=issues_info"), "No ad.")
	case "get_campaign", "get_ad_set", "get_ad", "get_creative":
		get := adsGetFields[name]
		key, fields := get[0], get[1]
		id, err := metaID(key, a.str(key))
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + id, query: url.Values{"fields": {fields}}})
		if err != nil {
			return nil, err
		}
		var own struct {
			AccountID string `json:"account_id"`
		}
		_ = json.Unmarshal(data, &own)
		act := metaActID(own.AccountID)
		if s.allowed != nil && !s.allowed[act] {
			return errResult("%v", adsNotAllowed(act)), nil
		}
		cur, err := s.currency(ctx, act)
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(metaMoneyIn(data, cur)) + "\nAmounts are in " + cur + "."}, nil
	case "list_creatives":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act + "/adcreatives", query: metaPaging(url.Values{"fields": {"id,name,status,object_type,title,body,image_hash,thumbnail_url,call_to_action_type,effective_object_story_id,effective_instagram_media_id"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "name", "status", "type=object_type", "title", "text=body", "image=image_hash", "cta=call_to_action_type", "post=effective_object_story_id", "instagram=effective_instagram_media_id"), "No creative.")}, nil
	case "ad_preview":
		id, key := strings.TrimSpace(a.str("adId")), "adId"
		if id == "" {
			id, key = strings.TrimSpace(a.str("creativeId")), "creativeId"
		}
		id, err := metaID(key, id)
		if err != nil {
			return errResult("adId or creativeId is required"), nil
		}
		if _, err := s.owner(ctx, id); err != nil {
			return nil, err
		}
		format := strings.TrimSpace(a.str("adFormat"))
		if format == "" {
			format = "MOBILE_FEED_STANDARD"
		}
		var out struct {
			Data []struct {
				Body string `json:"body"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/"+id+"/previews", url.Values{"ad_format": {format}}, &out); err != nil {
			return nil, err
		}
		if len(out.Data) == 0 {
			return &Result{Text: "Meta gave no preview for this format."}, nil
		}
		if m := metaIframeSrc.FindStringSubmatch(out.Data[0].Body); m != nil {
			return &Result{Text: "Preview (" + format + ", the link works for 24 hours): " + strings.ReplaceAll(m[1], "&amp;", "&")}, nil
		}
		return &Result{Text: clipOutput(s.g.redact(out.Data[0].Body))}, nil
	case "list_audiences":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		if a.boolean("saved") {
			data, err := s.g.do(ctx, metaCall{path: "/" + act + "/saved_audiences", query: metaPaging(url.Values{"fields": {"id,name,description,targeting,approximate_count_lower_bound,approximate_count_upper_bound,time_updated"}}, a, 25)})
			if err != nil {
				return nil, err
			}
			return &Result{Text: s.g.table(data, metaCols("id", "name", "size_min=approximate_count_lower_bound", "size_max=approximate_count_upper_bound", "targeting", "updated=time_updated"), "No saved audience.")}, nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act + "/customaudiences", query: metaPaging(url.Values{"fields": {"id,name,subtype,description,approximate_count_lower_bound,approximate_count_upper_bound,retention_days,delivery_status,operation_status,lookalike_spec,time_updated"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "name", "subtype", "size_min=approximate_count_lower_bound", "size_max=approximate_count_upper_bound", "retention_days", "delivery=delivery_status.description", "operation=operation_status.description", "lookalike=lookalike_spec", "updated=time_updated"), "No audience.")}, nil
	case "targeting_search":
		return s.targetingSearch(ctx, a)
	case "reach_estimate":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		spec, err := metaObj(a, "targeting")
		if err != nil || spec == nil {
			return errResult("targeting is required (a Meta targeting spec)"), nil
		}
		q := url.Values{"targeting_spec": {metaJSON(spec)}}
		path := "/" + act + "/reachestimate"
		if g := strings.TrimSpace(a.str("optimizationGoal")); g != "" {
			path = "/" + act + "/delivery_estimate"
			q.Set("optimization_goal", g)
		}
		data, err := s.g.do(ctx, metaCall{path: path, query: q})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.object(data)}, nil
	case "list_pixels":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act + "/adspixels", query: metaPaging(url.Values{"fields": {"id,name,last_fired_time,is_unavailable,creation_time"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "name", "last_event=last_fired_time", "unavailable=is_unavailable", "created=creation_time"), "No pixel.")}, nil
	case "list_ad_images":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act + "/adimages", query: metaPaging(url.Values{"fields": {"hash,name,width,height,status,created_time,permalink_url"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("hash", "name", "width", "height", "status", "created=created_time", "link=permalink_url"), "No image.")}, nil
	case "list_activities":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act + "/activities", query: metaPaging(url.Values{"fields": {"event_time,event_type,translated_event_type,object_id,object_name,object_type,actor_name,extra_data"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("date=event_time", "event=translated_event_type", "object=object_name", "object_id", "type=object_type", "by=actor_name", "details=extra_data"), "No activity.")}, nil
	case "list_pages":
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		data, err := s.g.do(ctx, metaCall{path: "/" + act + "/promote_pages", query: metaPaging(url.Values{"fields": {"id,name,category,instagram_business_account{id,username}"}}, a, 25)})
		if err != nil {
			return nil, err
		}
		return &Result{Text: s.g.table(data, metaCols("id", "name", "category", "instagram=instagram_business_account.username", "instagram_id=instagram_business_account.id"), "The account can advertise for no Page.")}, nil
	case "create_campaign":
		return s.createCampaign(ctx, a)
	case "create_ad_set":
		return s.createAdSet(ctx, a)
	case "upload_image":
		return s.uploadImage(ctx, a)
	case "create_creative":
		return s.createCreative(ctx, a)
	case "create_ad":
		adset, err := metaID("adSetId", a.str("adSetId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		creative, err := metaID("creativeId", a.str("creativeId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		name := strings.TrimSpace(a.str("name"))
		if name == "" {
			return errResult("name is required"), nil
		}
		act, err := s.owner(ctx, adset)
		if err != nil {
			return nil, err
		}
		form := url.Values{"name": {name}, "adset_id": {adset}, "creative": {metaJSON(map[string]string{"creative_id": creative})}, "status": {"PAUSED"}}
		if raw, ok := a["trackingSpecs"]; ok && string(raw) != "null" {
			form.Set("tracking_specs", string(raw))
		}
		if d := strings.TrimSpace(a.str("conversionDomain")); d != "" {
			form.Set("conversion_domain", d)
		}
		data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + act + "/ads", form: form})
		if err != nil {
			return nil, err
		}
		return &Result{Text: "Ad " + metaCreated(data) + " created, PAUSED. It runs only after activate_ad (and an active ad set and campaign), when the user asks."}, nil
	case "update_campaign", "update_ad_set", "update_ad":
		return s.update(ctx, name, a)
	case "update_budget":
		return s.updateBudget(ctx, a)
	case "activate_campaign":
		return s.activateCampaign(ctx, a)
	case "activate_ad_set":
		return s.activateAdSet(ctx, a)
	case "activate_ad":
		id, err := metaID("adId", a.str("adId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		var ad struct {
			Name      string `json:"name"`
			AccountID string `json:"account_id"`
			AdSet     struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"adset"`
			Campaign struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"campaign"`
		}
		if err := s.g.get(ctx, "/"+id, url.Values{"fields": {"name,account_id,adset{name,status},campaign{name,status}"}}, &ad); err != nil {
			return nil, err
		}
		if act := metaActID(ad.AccountID); s.allowed != nil && !s.allowed[act] {
			return errResult("%v", adsNotAllowed(act)), nil
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"status": {"ACTIVE"}}}); err != nil {
			return nil, err
		}
		text := fmt.Sprintf("Ad %q (%s) is now ACTIVE; Meta reviews it before delivery.", ad.Name, id)
		if ad.AdSet.Status != "ACTIVE" {
			text += fmt.Sprintf(" Its ad set %q is %s: activate_ad_set when the user asks.", ad.AdSet.Name, ad.AdSet.Status)
		}
		if ad.Campaign.Status != "ACTIVE" {
			text += fmt.Sprintf(" Its campaign %q is %s: activate_campaign when the user asks.", ad.Campaign.Name, ad.Campaign.Status)
		}
		return &Result{Text: text}, nil
	case "pause_campaign", "pause_ad_set", "pause_ad":
		key := map[string]string{"pause_campaign": "campaignId", "pause_ad_set": "adSetId", "pause_ad": "adId"}[name]
		id, err := metaID(key, a.str(key))
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, err := s.owner(ctx, id); err != nil {
			return nil, err
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"status": {"PAUSED"}}}); err != nil {
			return nil, err
		}
		return &Result{Text: strings.TrimPrefix(name, "pause_") + " " + id + " paused."}, nil
	case "duplicate":
		return s.duplicate(ctx, a)
	case "create_custom_audience":
		return s.createAudience(ctx, a)
	case "delete_campaign", "delete_ad_set", "delete_ad", "delete_creative", "delete_audience":
		key := map[string]string{"delete_campaign": "campaignId", "delete_ad_set": "adSetId", "delete_ad": "adId", "delete_creative": "creativeId", "delete_audience": "audienceId"}[name]
		id, err := metaID(key, a.str(key))
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, err := s.owner(ctx, id); err != nil {
			return nil, err
		}
		what := strings.ReplaceAll(strings.TrimPrefix(name, "delete_"), "_", " ")
		if a.boolean("archive") && (name == "delete_campaign" || name == "delete_ad_set" || name == "delete_ad") {
			if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"status": {"ARCHIVED"}}}); err != nil {
				return nil, err
			}
			return &Result{Text: what + " " + id + " archived."}, nil
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodDelete, path: "/" + id}); err != nil {
			return nil, err
		}
		return &Result{Text: what + " " + id + " deleted."}, nil
	case "api_request":
		return s.apiRequest(ctx, a, s.allowPath)
	}
	return nil, ErrUnknownTool
}

// adsGetFields is the id argument and the fields of each get_* tool.
var adsGetFields = map[string][2]string{
	"get_campaign": {"campaignId", "id,account_id,name,objective,status,configured_status,effective_status,buying_type,bid_strategy,daily_budget,lifetime_budget,budget_remaining,spend_cap,is_adset_budget_sharing_enabled,special_ad_categories,special_ad_category_country,start_time,stop_time,created_time,updated_time,issues_info,promoted_object"},
	"get_ad_set":   {"adSetId", "id,account_id,campaign_id,name,status,configured_status,effective_status,daily_budget,lifetime_budget,budget_remaining,optimization_goal,billing_event,bid_strategy,bid_amount,start_time,end_time,targeting,promoted_object,destination_type,attribution_spec,dsa_payor,dsa_beneficiary,issues_info,created_time,updated_time"},
	"get_ad":       {"adId", "id,account_id,campaign_id,adset_id,name,status,configured_status,effective_status,creative{id,name},tracking_specs,conversion_domain,issues_info,ad_review_feedback,preview_shareable_link,created_time,updated_time"},
	"get_creative": {"creativeId", "id,account_id,name,status,object_type,title,body,link_url,image_hash,image_url,video_id,thumbnail_url,call_to_action_type,object_story_spec,object_story_id,effective_object_story_id,effective_instagram_media_id,asset_feed_spec,degrees_of_freedom_spec,url_tags"},
}

// metaIframeSrc finds the link of a preview's iframe.
var metaIframeSrc = regexp.MustCompile(`src="([^"]+)"`)

// parentPath is the listing path of an edge under the most precise parent
// given (an ad set, a campaign), else under the ad account.
func (s *metaAdsSession) parentPath(ctx context.Context, a args, edge string, keys ...string) (path, act string, err error) {
	for _, k := range keys {
		if v := strings.TrimSpace(a.str(k)); v != "" {
			id, err := metaID(k, v)
			if err != nil {
				return "", "", err
			}
			act, err := s.owner(ctx, id)
			if err != nil {
				return "", "", err
			}
			return "/" + id + "/" + edge, act, nil
		}
	}
	act, err = s.account(ctx, a)
	if err != nil {
		return "", "", err
	}
	return "/" + act + "/" + edge, act, nil
}

// listing reads a list of campaigns, ad sets or ads with their amounts in
// the account currency.
func (s *metaAdsSession) listing(ctx context.Context, act, path, fields string, a args, cols []metaCol, empty string) (*Result, error) {
	q := metaPaging(url.Values{"fields": {fields}}, a, 25)
	if st := a.strings("statuses"); len(st) > 0 {
		for i := range st {
			st[i] = strings.ToUpper(strings.TrimSpace(st[i]))
		}
		q.Set("effective_status", metaJSON(st))
	}
	data, err := s.g.do(ctx, metaCall{path: path, query: q})
	if err != nil {
		return nil, err
	}
	cur, err := s.currency(ctx, act)
	if err != nil {
		return nil, err
	}
	return &Result{Text: s.g.table(metaMoneyIn(data, cur), cols, empty) + "\nAmounts are in " + cur + "."}, nil
}

// ---- insights ----

// adsInsightFields are the metrics asked by default.
var adsInsightFields = []string{"spend", "impressions", "reach", "frequency", "clicks", "inline_link_clicks", "ctr", "cpc", "cpm", "actions", "cost_per_action_type", "purchase_roas", "account_currency"}

var adsDateOnly = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func (s *metaAdsSession) insights(ctx context.Context, a args) (*Result, error) {
	deadline := time.Now().Add(metaWaitMax)
	if d, ok := ctx.Deadline(); ok && d.Add(-10*time.Second).Before(deadline) {
		deadline = d.Add(-10 * time.Second)
	}
	if run := strings.TrimSpace(a.str("reportRunId")); run != "" {
		id, err := metaID("reportRunId", run)
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, err := s.owner(ctx, id); err != nil {
			return nil, err
		}
		return s.report(ctx, id, a, deadline)
	}
	var obj string
	if o := strings.TrimSpace(a.str("objectId")); o != "" {
		// An account comes with its act_ prefix; a bare number is a
		// campaign, an ad set or an ad.
		id, err := metaID("objectId", o)
		if err != nil {
			return errResult("%v", err), nil
		}
		if strings.HasPrefix(id, "act_") {
			if s.allowed != nil && !s.allowed[id] {
				return errResult("%v", adsNotAllowed(id)), nil
			}
		} else if _, err := s.owner(ctx, id); err != nil {
			return nil, err
		}
		obj = id
	} else {
		act, err := s.account(ctx, a)
		if err != nil {
			return errResult("%v", err), nil
		}
		obj = act
	}
	q := url.Values{}
	fields := a.strings("fields")
	if len(fields) == 0 {
		fields = append([]string{}, adsInsightFields...)
	}
	level := strings.TrimSpace(a.str("level"))
	switch level {
	case "":
	case "account", "campaign", "adset", "ad":
		q.Set("level", level)
		if level != "account" {
			fields = append([]string{level + "_id", level + "_name"}, fields...)
		}
	default:
		return errResult("level must be account, campaign, adset or ad"), nil
	}
	q.Set("fields", strings.Join(fields, ","))
	since, until := strings.TrimSpace(a.str("since")), strings.TrimSpace(a.str("until"))
	switch {
	case since != "" || until != "":
		if !adsDateOnly.MatchString(since) || !adsDateOnly.MatchString(until) {
			return errResult("since and until are both needed, as YYYY-MM-DD"), nil
		}
		q.Set("time_range", metaJSON(map[string]string{"since": since, "until": until}))
	case strings.TrimSpace(a.str("datePreset")) != "":
		q.Set("date_preset", strings.TrimSpace(a.str("datePreset")))
	default:
		q.Set("date_preset", "last_30d")
	}
	if v := strings.TrimSpace(a.str("timeIncrement")); v != "" {
		q.Set("time_increment", v)
	}
	if b := a.strings("breakdowns"); len(b) > 0 {
		q.Set("breakdowns", strings.Join(b, ","))
	}
	if b := a.strings("actionBreakdowns"); len(b) > 0 {
		q.Set("action_breakdowns", strings.Join(b, ","))
	}
	if w := a.strings("attributionWindows"); len(w) > 0 {
		q.Set("action_attribution_windows", metaJSON(w))
	}
	if f := a.anyList("filtering"); len(f) > 0 {
		q.Set("filtering", metaJSON(f))
	}
	if v := strings.TrimSpace(a.str("sort")); v != "" {
		q.Set("sort", metaJSON([]string{v}))
	}
	if !a.boolean("async") {
		data, err := s.g.do(ctx, metaCall{path: "/" + obj + "/insights", query: metaPaging(q, a, 25)})
		var ae *metaAPIError
		switch {
		case err == nil:
			return &Result{Text: metaAdsInsights(s.g, data)}, nil
		case errors.As(err, &ae) && (ae.subcode == 1487534 || ae.code == 1):
			// Too much data for one call: the same report as a job.
		default:
			return nil, err
		}
	}
	form := url.Values{}
	for k, v := range q {
		form[k] = v
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + obj + "/insights", form: form})
	if err != nil {
		return nil, err
	}
	var run struct {
		ID json.Number `json:"report_run_id"`
	}
	if json.Unmarshal(data, &run) != nil || run.ID == "" {
		var alt struct {
			ID string `json:"report_run_id"`
		}
		if json.Unmarshal(data, &alt) != nil || alt.ID == "" {
			return errResult("Meta did not start the report job"), nil
		}
		run.ID = json.Number(alt.ID)
	}
	return s.report(ctx, run.ID.String(), a, deadline)
}

// report polls a report job and reads its rows once done.
func (s *metaAdsSession) report(ctx context.Context, id string, a args, deadline time.Time) (*Result, error) {
	wait := metaPollEvery
	for {
		var st struct {
			Status  string      `json:"async_status"`
			Percent json.Number `json:"async_percent_completion"`
			Message string      `json:"error_message"`
			UserMsg string      `json:"error_user_msg"`
		}
		if err := s.g.get(ctx, "/"+id, url.Values{"fields": {"async_status,async_percent_completion,error_message,error_user_msg"}}, &st); err != nil {
			return nil, err
		}
		switch st.Status {
		case "Job Completed":
			data, err := s.g.do(ctx, metaCall{path: "/" + id + "/insights", query: metaPaging(url.Values{}, a, 25)})
			if err != nil {
				return nil, err
			}
			return &Result{Text: "Report " + id + ":\n\n" + metaAdsInsights(s.g, data)}, nil
		case "Job Failed", "Job Skipped":
			why := strings.TrimSpace(st.UserMsg + " " + st.Message)
			if why == "" {
				why = "no reason given"
			}
			return errResult("Meta's report job %s ended: %s (%s). Narrow the dates or breakdowns and try again.", id, st.Status, s.g.redact(why)), nil
		}
		if time.Now().Add(wait).After(deadline) {
			return &Result{Text: fmt.Sprintf("The report is still running at Meta (%s, %s%%). Call insights with reportRunId=%q in a minute for the result.", st.Status, metaNum(st.Percent), id)}, nil
		}
		select {
		case <-ctx.Done():
			return &Result{Text: fmt.Sprintf("The report is still running at Meta. Call insights with reportRunId=%q in a minute for the result.", id)}, nil
		case <-time.After(wait):
		}
		wait = min(wait*2, 5*metaPollEvery)
	}
}

// adsInsightOrder puts the identifying columns first.
var adsInsightOrder = []string{"date_start", "date_stop", "account_id", "account_name", "campaign_id", "campaign_name", "adset_id", "adset_name", "ad_id", "ad_name"}

// metaAdsInsights renders insight rows: the columns Meta returned, ids and
// dates first, action lists as "type: value".
func metaAdsInsights(g *metaGraph, data []byte) string {
	var l metaListing
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&l); err != nil {
		return g.object(data)
	}
	if len(l.Data) == 0 {
		return "No data for this period." + metaMore(l.Paging)
	}
	seen := map[string]bool{}
	var keys []string
	for _, it := range l.Data {
		if m, ok := it.(map[string]any); ok {
			for k := range m {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
	}
	rank := map[string]int{}
	for i, k := range adsInsightOrder {
		rank[k] = i + 1
	}
	sort.SliceStable(keys, func(i, j int) bool {
		ri, rj := rank[keys[i]], rank[keys[j]]
		switch {
		case ri != 0 && rj != 0:
			return ri < rj
		case ri != 0 || rj != 0:
			return ri != 0
		}
		return keys[i] < keys[j]
	})
	rows := make([][]any, 0, len(l.Data))
	for _, it := range l.Data {
		m, _ := it.(map[string]any)
		row := make([]any, len(keys))
		for i, k := range keys {
			row[i] = metaActions(m[k])
		}
		rows = append(rows, row)
	}
	return clipOutput(table(keys, rows, false) + metaMore(l.Paging))
}

// metaActions writes an action list ([{action_type, value}]) compactly.
func metaActions(v any) any {
	list, ok := v.([]any)
	if !ok {
		if v == nil {
			return ""
		}
		return v
	}
	parts := make([]string, 0, len(list))
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["action_type"].(string)
		if t == "" {
			b, _ := json.Marshal(m)
			parts = append(parts, string(b))
			continue
		}
		label := t
		for k, x := range m {
			if k != "action_type" && k != "value" {
				label += " " + k + "=" + metaValue(x)
			}
		}
		parts = append(parts, label+": "+metaValue(m["value"]))
	}
	return strings.Join(parts, "; ")
}

// ---- targeting ----

var adsSearchTypes = map[string]string{
	"": "adinterest", "interest": "adinterest", "interest_suggestion": "adinterestsuggestion", "location": "adgeolocation", "locale": "adlocale",
	"category": "adTargetingCategory", "work_position": "adworkposition", "employer": "adworkemployer", "school": "adeducationschool", "major": "adeducationmajor",
}

func (s *metaAdsSession) targetingSearch(ctx context.Context, a args) (*Result, error) {
	typ, ok := adsSearchTypes[strings.TrimSpace(a.str("type"))]
	if !ok {
		return errResult("type must be interest, interest_suggestion, location, locale, category, work_position, employer, school or major"), nil
	}
	q := url.Values{"type": {typ}, "limit": {strconv.Itoa(a.integer("limit", 25, 1, 100))}}
	text := strings.TrimSpace(a.str("q"))
	switch typ {
	case "adinterestsuggestion":
		var list []string
		for _, p := range strings.Split(text, ",") {
			if p = strings.TrimSpace(p); p != "" {
				list = append(list, p)
			}
		}
		if len(list) == 0 {
			return errResult("q is required: the interests to find suggestions for, comma-separated"), nil
		}
		q.Set("interest_list", metaJSON(list))
	case "adTargetingCategory":
		class := strings.TrimSpace(a.str("class"))
		if class == "" {
			class = "behaviors"
		}
		q.Set("class", class)
	default:
		if text == "" {
			return errResult("q is required"), nil
		}
		q.Set("q", text)
		if typ == "adgeolocation" {
			if lt := a.strings("locationTypes"); len(lt) > 0 {
				q.Set("location_types", metaJSON(lt))
			}
		}
	}
	data, err := s.g.do(ctx, metaCall{path: "/search", query: q})
	if err != nil {
		return nil, err
	}
	switch typ {
	case "adgeolocation":
		return &Result{Text: s.g.table(data, metaCols("key", "name", "type", "country=country_code", "region", "region_id", "supports_city", "supports_region"), "Nothing found.")}, nil
	case "adlocale":
		return &Result{Text: s.g.table(data, metaCols("key", "name"), "Nothing found.")}, nil
	}
	return &Result{Text: s.g.table(data, metaCols("id", "name", "type", "path", "size_min=audience_size_lower_bound", "size_max=audience_size_upper_bound", "description", "topic"), "Nothing found.")}, nil
}

// ---- writes ----

// adsTime reads a date-time argument for Meta (ISO 8601).
func adsTime(a args, key string) (string, error) {
	v := strings.TrimSpace(a.str(key))
	if v == "" {
		return "", nil
	}
	t, _, err := when(v)
	if err != nil {
		return "", fmt.Errorf("%s: %v", key, err)
	}
	return t.Format(time.RFC3339), nil
}

func (s *metaAdsSession) createCampaign(ctx context.Context, a args) (*Result, error) {
	act, err := s.account(ctx, a)
	if err != nil {
		return errResult("%v", err), nil
	}
	name, objective := strings.TrimSpace(a.str("name")), strings.TrimSpace(a.str("objective"))
	if name == "" || objective == "" {
		return errResult("name and objective are required"), nil
	}
	cats := a.strings("specialAdCategories")
	if cats == nil {
		cats = []string{}
	}
	form := url.Values{"name": {name}, "objective": {objective}, "status": {"PAUSED"}, "special_ad_categories": {metaJSON(cats)}}
	if c := a.strings("specialAdCategoryCountries"); len(c) > 0 {
		form.Set("special_ad_category_country", metaJSON(c))
	}
	if b := strings.TrimSpace(a.str("bidStrategy")); b != "" {
		form.Set("bid_strategy", b)
	}
	for key, field := range map[string]string{"startTime": "start_time", "stopTime": "stop_time"} {
		t, err := adsTime(a, key)
		if err != nil {
			return errResult("%v", err), nil
		}
		if t != "" {
			form.Set(field, t)
		}
	}
	budget, has, err := a.amount("dailyBudget")
	if err != nil {
		return errResult("%v", err), nil
	}
	cur, err := s.currency(ctx, act)
	if err != nil {
		return nil, err
	}
	how := "Budgets go on its ad sets (create_ad_set with dailyBudget)."
	if has {
		minor, err := metaMinor(budget, cur)
		if err != nil {
			return errResult("dailyBudget: %v", err), nil
		}
		form.Set("daily_budget", strconv.FormatInt(minor, 10))
		how = "Campaign daily budget: " + metaMoney(minor, cur) + "."
	} else {
		// Since v24 Meta wants to be told that ad set budgets are not shared.
		form.Set("is_adset_budget_sharing_enabled", "false")
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + act + "/campaigns", form: form})
	if err != nil {
		return nil, err
	}
	return &Result{Text: "Campaign " + metaCreated(data) + " created in " + act + ", PAUSED. " + how + " Nothing spends until activate_campaign is called with the daily budget the user states."}, nil
}

func (s *metaAdsSession) createAdSet(ctx context.Context, a args) (*Result, error) {
	cid, err := metaID("campaignId", a.str("campaignId"))
	if err != nil {
		return errResult("%v", err), nil
	}
	name, goal := strings.TrimSpace(a.str("name")), strings.TrimSpace(a.str("optimizationGoal"))
	if name == "" || goal == "" {
		return errResult("name and optimizationGoal are required"), nil
	}
	targeting, err := metaObj(a, "targeting")
	if err != nil || targeting == nil {
		return errResult("targeting is required (a Meta targeting spec, like {\"geo_locations\":{\"countries\":[\"FR\"]}})"), nil
	}
	var camp struct {
		AccountID string `json:"account_id"`
		Daily     string `json:"daily_budget"`
		Lifetime  string `json:"lifetime_budget"`
	}
	if err := s.g.get(ctx, "/"+cid, url.Values{"fields": {"account_id,daily_budget,lifetime_budget"}}, &camp); err != nil {
		return nil, err
	}
	act := metaActID(camp.AccountID)
	if s.allowed != nil && !s.allowed[act] {
		return errResult("%v", adsNotAllowed(act)), nil
	}
	cur, err := s.currency(ctx, act)
	if err != nil {
		return nil, err
	}
	billing := strings.TrimSpace(a.str("billingEvent"))
	if billing == "" {
		billing = "IMPRESSIONS"
	}
	form := url.Values{"name": {name}, "campaign_id": {cid}, "optimization_goal": {goal}, "billing_event": {billing}, "targeting": {metaJSON(targeting)}, "status": {"PAUSED"}}
	budget, has, err := a.amount("dailyBudget")
	if err != nil {
		return errResult("%v", err), nil
	}
	campaignBudget := metaPositive(camp.Daily) || metaPositive(camp.Lifetime)
	how := ""
	switch {
	case campaignBudget && has:
		return errResult("this campaign carries the budget (campaign budget): create the ad set without dailyBudget"), nil
	case !campaignBudget && !has:
		return errResult("dailyBudget is required: this campaign has no campaign budget, so each ad set carries its own"), nil
	case has:
		minor, err := metaMinor(budget, cur)
		if err != nil {
			return errResult("dailyBudget: %v", err), nil
		}
		form.Set("daily_budget", strconv.FormatInt(minor, 10))
		how = " Daily budget: " + metaMoney(minor, cur) + "."
	default:
		how = " The campaign carries the budget."
	}
	if bid, has, err := a.amount("bidAmount"); err != nil {
		return errResult("%v", err), nil
	} else if has {
		minor, err := metaMinor(bid, cur)
		if err != nil {
			return errResult("bidAmount: %v", err), nil
		}
		form.Set("bid_amount", strconv.FormatInt(minor, 10))
	}
	for key, field := range map[string]string{"bidStrategy": "bid_strategy", "destinationType": "destination_type", "dsaPayor": "dsa_payor", "dsaBeneficiary": "dsa_beneficiary"} {
		if v := strings.TrimSpace(a.str(key)); v != "" {
			form.Set(field, v)
		}
	}
	for key, field := range map[string]string{"startTime": "start_time", "endTime": "end_time"} {
		t, err := adsTime(a, key)
		if err != nil {
			return errResult("%v", err), nil
		}
		if t != "" {
			form.Set(field, t)
		}
	}
	if po, err := metaObj(a, "promotedObject"); err != nil {
		return errResult("%v", err), nil
	} else if po != nil {
		form.Set("promoted_object", metaJSON(po))
	}
	if as := a.anyList("attributionSpec"); len(as) > 0 {
		form.Set("attribution_spec", metaJSON(as))
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + act + "/adsets", form: form})
	if err != nil {
		return nil, err
	}
	return &Result{Text: "Ad set " + metaCreated(data) + " created in campaign " + cid + ", PAUSED." + how + " Nothing spends until activate_ad_set is called with the daily budget the user states."}, nil
}

// metaPositive reports a Graph amount above zero.
func metaPositive(s string) bool {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return err == nil && n > 0
}

// metaMaxImage bounds an image fetched for upload_image.
const metaMaxImage = 30 << 20

func (s *metaAdsSession) uploadImage(ctx context.Context, a args) (*Result, error) {
	act, err := s.account(ctx, a)
	if err != nil {
		return errResult("%v", err), nil
	}
	src := strings.TrimSpace(a.str("url"))
	if !strings.HasPrefix(src, "https://") {
		return errResult("url must be a public https URL of the image"), nil
	}
	// Meta takes the bytes, not a URL: the gateway fetches the image itself,
	// through the same guard as everything else.
	if _, err := s.g.h.g.ValidateURL(src); err != nil {
		return errResult("this image address is refused"), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return errResult("this image address is not valid"), nil
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	res, err := guardedClient(s.g.h.g, 60*time.Second).Do(req)
	if err != nil {
		return errResult("the image could not be downloaded"), nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errResult("the image could not be downloaded (HTTP %d)", res.StatusCode), nil
	}
	if ct := res.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "image/") {
		return errResult("the URL does not serve an image (%s)", ct), nil
	}
	img, err := io.ReadAll(io.LimitReader(res.Body, metaMaxImage+1))
	if err != nil {
		return errResult("the image could not be downloaded"), nil
	}
	if len(img) > metaMaxImage {
		return errResult("the image is larger than 30 MB"), nil
	}
	if len(img) == 0 {
		return errResult("the image is empty"), nil
	}
	name := strings.TrimSpace(a.str("name"))
	if name == "" {
		name = "image.jpg"
		if u, err := url.Parse(src); err == nil {
			if base := u.Path[strings.LastIndex(u.Path, "/")+1:]; base != "" {
				name = base
			}
		}
	}
	form := url.Values{"bytes": {base64.StdEncoding.EncodeToString(img)}, "name": {name}}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + act + "/adimages", form: form})
	if err != nil {
		return nil, err
	}
	var out struct {
		Images map[string]struct {
			Hash   string `json:"hash"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"images"`
	}
	if json.Unmarshal(data, &out) != nil || len(out.Images) != 1 {
		return &Result{Text: s.g.object(data)}, nil
	}
	var text string
	for n, im := range out.Images {
		text = fmt.Sprintf("Image %q added to %s: hash %s (%dx%d). Use imageHash=%q in create_creative.", n, act, im.Hash, im.Width, im.Height, im.Hash)
	}
	return &Result{Text: text}, nil
}

func (s *metaAdsSession) createCreative(ctx context.Context, a args) (*Result, error) {
	act, err := s.account(ctx, a)
	if err != nil {
		return errResult("%v", err), nil
	}
	name := strings.TrimSpace(a.str("name"))
	if name == "" {
		return errResult("name is required"), nil
	}
	form := url.Values{"name": {name}}
	raw, err := metaObj(a, "objectStorySpec")
	if err != nil {
		return errResult("%v", err), nil
	}
	switch {
	case strings.TrimSpace(a.str("objectStoryId")) != "":
		id, err := metaID("objectStoryId", a.str("objectStoryId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		form.Set("object_story_id", id)
	case strings.TrimSpace(a.str("sourceInstagramMediaId")) != "":
		id, err := metaID("sourceInstagramMediaId", a.str("sourceInstagramMediaId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		form.Set("source_instagram_media_id", id)
		if ig := strings.TrimSpace(a.str("instagramUserId")); ig != "" {
			form.Set("instagram_user_id", ig)
		}
	case raw != nil:
		form.Set("object_story_spec", metaJSON(raw))
	default:
		page, err := metaID("pageId", a.str("pageId"))
		if err != nil {
			return errResult("pageId is required for a new ad (list_pages), or give objectStoryId"), nil
		}
		link := strings.TrimSpace(a.str("link"))
		spec := map[string]any{"page_id": page}
		if ig := strings.TrimSpace(a.str("instagramUserId")); ig != "" {
			spec["instagram_user_id"] = ig
		}
		var cta map[string]any
		if t := strings.TrimSpace(a.str("callToAction")); t != "" {
			cta = map[string]any{"type": strings.ToUpper(t)}
			if link != "" {
				cta["value"] = map[string]any{"link": link}
			}
		}
		if v := strings.TrimSpace(a.str("videoId")); v != "" {
			vd := map[string]any{"video_id": v}
			for key, field := range map[string]string{"message": "message", "headline": "title", "description": "link_description"} {
				if x := a.str(key); x != "" {
					vd[field] = x
				}
			}
			switch {
			case a.str("imageHash") != "":
				vd["image_hash"] = a.str("imageHash")
			case a.str("imageUrl") != "":
				vd["image_url"] = a.str("imageUrl")
			default:
				return errResult("a video ad needs a thumbnail: imageHash or imageUrl"), nil
			}
			if cta != nil {
				vd["call_to_action"] = cta
			}
			spec["video_data"] = vd
		} else {
			if link == "" {
				return errResult("link is required for a link ad"), nil
			}
			ld := map[string]any{"link": link}
			for key, field := range map[string]string{"message": "message", "headline": "name", "description": "description", "imageHash": "image_hash", "imageUrl": "picture"} {
				if x := strings.TrimSpace(a.str(key)); x != "" {
					ld[field] = a.str(key)
				}
			}
			if cta != nil {
				ld["call_to_action"] = cta
			}
			spec["link_data"] = ld
		}
		form.Set("object_story_spec", metaJSON(spec))
	}
	for key, field := range map[string]string{"assetFeedSpec": "asset_feed_spec", "degreesOfFreedomSpec": "degrees_of_freedom_spec"} {
		o, err := metaObj(a, key)
		if err != nil {
			return errResult("%v", err), nil
		}
		if o != nil {
			form.Set(field, metaJSON(o))
		}
	}
	if t := strings.TrimSpace(a.str("urlTags")); t != "" {
		form.Set("url_tags", t)
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + act + "/adcreatives", form: form})
	if err != nil {
		return nil, err
	}
	return &Result{Text: "Creative " + metaCreated(data) + " created in " + act + ". Use it with create_ad (creativeId)."}, nil
}

// adsUpdateRefused names what update_* never changes.
func adsUpdateRefused(fields map[string]any) error {
	for k := range fields {
		lk := strings.ToLower(k)
		switch {
		case metaSpendKey(lk):
			return fmt.Errorf("%s is a budget: use update_budget, when the user asked for it", k)
		case lk == "status" || lk == "effective_status" || lk == "configured_status" || lk == "status_option":
			return fmt.Errorf("%s is the status: use activate_* (when the user asked) or pause_*", k)
		case lk == "bid_amount":
			return errors.New("give bidAmount in the account currency instead of bid_amount")
		case metaReservedParam(lk):
			return fmt.Errorf("the parameter %s is not accepted", k)
		}
	}
	return metaSpendCheck(fields)
}

func (s *metaAdsSession) update(ctx context.Context, name string, a args) (*Result, error) {
	key := map[string]string{"update_campaign": "campaignId", "update_ad_set": "adSetId", "update_ad": "adId"}[name]
	id, err := metaID(key, a.str(key))
	if err != nil {
		return errResult("%v", err), nil
	}
	fields, err := metaObj(a, "fields")
	if err != nil {
		return errResult("%v", err), nil
	}
	if fields == nil {
		fields = map[string]any{}
	}
	if err := adsUpdateRefused(fields); err != nil {
		return errResult("%v", err), nil
	}
	if n := strings.TrimSpace(a.str("name")); n != "" {
		fields["name"] = n
	}
	act, err := s.owner(ctx, id)
	if err != nil {
		return nil, err
	}
	switch name {
	case "update_ad_set":
		t, err := metaObj(a, "targeting")
		if err != nil {
			return errResult("%v", err), nil
		}
		if t != nil {
			fields["targeting"] = t
		}
		if bid, has, err := a.amount("bidAmount"); err != nil {
			return errResult("%v", err), nil
		} else if has {
			cur, err := s.currency(ctx, act)
			if err != nil {
				return nil, err
			}
			minor, err := metaMinor(bid, cur)
			if err != nil {
				return errResult("bidAmount: %v", err), nil
			}
			fields["bid_amount"] = minor
		}
	case "update_ad":
		if c := strings.TrimSpace(a.str("creativeId")); c != "" {
			cid, err := metaID("creativeId", c)
			if err != nil {
				return errResult("%v", err), nil
			}
			fields["creative"] = map[string]string{"creative_id": cid}
		}
	}
	if len(fields) == 0 {
		return errResult("nothing to change: give name or fields"), nil
	}
	form := url.Values{}
	changed := make([]string, 0, len(fields))
	for k, v := range fields {
		form.Set(k, metaValue(v))
		changed = append(changed, k)
	}
	sort.Strings(changed)
	if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: form}); err != nil {
		return nil, err
	}
	return &Result{Text: id + " updated: " + strings.Join(changed, ", ") + "."}, nil
}

// adsBudgetObject is what the budget tools read of a campaign or ad set.
type adsBudgetObject struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	AccountID string `json:"account_id"`
	Status    string `json:"status"`
	Daily     string `json:"daily_budget"`
	Lifetime  string `json:"lifetime_budget"`
	SpendCap  string `json:"spend_cap"`
	Campaign  *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Status   string `json:"status"`
		Daily    string `json:"daily_budget"`
		Lifetime string `json:"lifetime_budget"`
	} `json:"campaign"`
}

func (s *metaAdsSession) budgetObject(ctx context.Context, id string, adSet bool) (*adsBudgetObject, string, error) {
	fields := "id,name,account_id,status,daily_budget,lifetime_budget,spend_cap"
	if adSet {
		fields = "id,name,account_id,status,daily_budget,lifetime_budget,campaign{id,name,status,daily_budget,lifetime_budget}"
	}
	var o adsBudgetObject
	if err := s.g.get(ctx, "/"+id, url.Values{"fields": {fields}}, &o); err != nil {
		return nil, "", err
	}
	act := metaActID(o.AccountID)
	if o.AccountID == "" {
		return nil, "", fmt.Errorf("%s is not a campaign or an ad set of an ad account", id)
	}
	if s.allowed != nil && !s.allowed[act] {
		return nil, "", adsNotAllowed(act)
	}
	cur, err := s.currency(ctx, act)
	if err != nil {
		return nil, "", err
	}
	return &o, cur, nil
}

// adsOne reads exactly one of two id arguments.
func adsOne(a args, k1, k2 string) (id, key string, err error) {
	v1, v2 := strings.TrimSpace(a.str(k1)), strings.TrimSpace(a.str(k2))
	switch {
	case v1 != "" && v2 != "":
		return "", "", fmt.Errorf("give %s or %s, not both", k1, k2)
	case v1 != "":
		id, err = metaID(k1, v1)
		return id, k1, err
	case v2 != "":
		id, err = metaID(k2, v2)
		return id, k2, err
	}
	return "", "", fmt.Errorf("%s or %s is required", k1, k2)
}

func (s *metaAdsSession) updateBudget(ctx context.Context, a args) (*Result, error) {
	id, key, err := adsOne(a, "campaignId", "adSetId")
	if err != nil {
		return errResult("%v", err), nil
	}
	o, cur, err := s.budgetObject(ctx, id, key == "adSetId")
	if err != nil {
		return nil, err
	}
	daily, hasDaily, err := a.amount("dailyBudget")
	if err != nil {
		return errResult("%v", err), nil
	}
	life, hasLife, err := a.amount("lifetimeBudget")
	if err != nil {
		return errResult("%v", err), nil
	}
	capv, hasCap, err := a.amount("spendCap")
	if err != nil {
		return errResult("%v", err), nil
	}
	if hasDaily && hasLife {
		return errResult("give dailyBudget or lifetimeBudget, not both"), nil
	}
	if !hasDaily && !hasLife && !hasCap {
		return errResult("give dailyBudget, lifetimeBudget or spendCap"), nil
	}
	if hasCap && key != "campaignId" {
		return errResult("spendCap is a campaign's: give campaignId"), nil
	}
	if (hasDaily || hasLife) && !metaPositive(o.Daily) && !metaPositive(o.Lifetime) {
		where := "its ad sets carry the budget: change one with adSetId"
		if key == "adSetId" {
			where = "its campaign carries the budget: change it with campaignId"
		}
		return errResult("%s %q has no budget of its own; %s", strings.TrimSuffix(key, "Id"), o.Name, where), nil
	}
	if hasDaily && metaPositive(o.Lifetime) {
		return errResult("%q has a lifetime budget (%s): give lifetimeBudget", o.Name, metaMoney(o.Lifetime, cur)), nil
	}
	if hasLife && metaPositive(o.Daily) {
		return errResult("%q has a daily budget (%s): give dailyBudget", o.Name, metaMoney(o.Daily, cur)), nil
	}
	form := url.Values{}
	var changes []string
	if hasDaily {
		minor, err := metaMinor(daily, cur)
		if err != nil {
			return errResult("dailyBudget: %v", err), nil
		}
		form.Set("daily_budget", strconv.FormatInt(minor, 10))
		changes = append(changes, "daily budget "+metaMoney(o.Daily, cur)+" → "+metaMoney(minor, cur))
	}
	if hasLife {
		minor, err := metaMinor(life, cur)
		if err != nil {
			return errResult("lifetimeBudget: %v", err), nil
		}
		form.Set("lifetime_budget", strconv.FormatInt(minor, 10))
		changes = append(changes, "lifetime budget "+metaMoney(o.Lifetime, cur)+" → "+metaMoney(minor, cur))
	}
	if hasCap {
		before := metaMoney(o.SpendCap, cur)
		if before == "" {
			before = "none"
		}
		if capv == 0 {
			// Meta's value for "no cap".
			form.Set("spend_cap", "922337203685478")
			changes = append(changes, "spending cap "+before+" → none")
		} else {
			minor, err := metaMinor(capv, cur)
			if err != nil {
				return errResult("spendCap: %v", err), nil
			}
			form.Set("spend_cap", strconv.FormatInt(minor, 10))
			changes = append(changes, "spending cap "+before+" → "+metaMoney(minor, cur))
		}
	}
	if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: form}); err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("%s %q (%s): %s.", strings.TrimSuffix(key, "Id"), o.Name, id, strings.Join(changes, "; "))}, nil
}

// adsDailyArg reads the daily budget an activation requires.
func adsDailyArg(a args) (float64, error) {
	v, has, err := a.amount("dailyBudget")
	if err != nil {
		return 0, err
	}
	if !has || v <= 0 {
		return 0, errors.New("dailyBudget is required to activate: the daily budget in the account currency, as the user stated it (no default)")
	}
	return v, nil
}

func (s *metaAdsSession) activateCampaign(ctx context.Context, a args) (*Result, error) {
	id, err := metaID("campaignId", a.str("campaignId"))
	if err != nil {
		return errResult("%v", err), nil
	}
	daily, err := adsDailyArg(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	c, cur, err := s.budgetObject(ctx, id, false)
	if err != nil {
		return nil, err
	}
	minor, err := metaMinor(daily, cur)
	if err != nil {
		return errResult("dailyBudget: %v", err), nil
	}
	if metaPositive(c.Lifetime) {
		return errResult("campaign %q has a lifetime budget (%s); these tools activate with a daily budget only. Change it in Ads Manager, or create the campaign with a daily budget.", c.Name, metaMoney(c.Lifetime, cur)), nil
	}
	budget := strconv.FormatInt(minor, 10)
	var text string
	if metaPositive(c.Daily) {
		// A campaign budget: the budget and the status in one call.
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"daily_budget": {budget}, "status": {"ACTIVE"}}}); err != nil {
			return nil, err
		}
		text = fmt.Sprintf("Campaign %q (%s) is now ACTIVE with a daily budget of %s (was %s).", c.Name, id, metaMoney(minor, cur), metaMoney(c.Daily, cur))
	} else {
		// Ad set budgets: the budget goes on the ad set, before the campaign
		// is turned on.
		var sets struct {
			Data []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Daily    string `json:"daily_budget"`
				Lifetime string `json:"lifetime_budget"`
			} `json:"data"`
		}
		if err := s.g.get(ctx, "/"+id+"/adsets", url.Values{"fields": {"id,name,daily_budget,lifetime_budget"}, "limit": {"100"}}, &sets); err != nil {
			return nil, err
		}
		want := strings.TrimSpace(a.str("adSetId"))
		idx := -1
		switch {
		case want != "":
			for i, as := range sets.Data {
				if as.ID == want {
					idx = i
				}
			}
			if idx < 0 {
				return errResult("the ad set %s is not in campaign %s", want, id), nil
			}
		case len(sets.Data) == 1:
			idx = 0
		case len(sets.Data) == 0:
			return errResult("campaign %q has no ad set yet and no campaign budget: create an ad set first (create_ad_set)", c.Name), nil
		default:
			var names []string
			for _, as := range sets.Data {
				names = append(names, fmt.Sprintf("%s %q (%s)", as.ID, as.Name, metaMoney(as.Daily, cur)))
			}
			return errResult("campaign %q has no campaign budget and %d ad sets, each with its own: pass adSetId for the one this daily budget is for (%s), or activate them with activate_ad_set.", c.Name, len(sets.Data), strings.Join(names, "; ")), nil
		}
		as := sets.Data[idx]
		if metaPositive(as.Lifetime) {
			return errResult("ad set %q has a lifetime budget (%s); these tools activate with a daily budget only", as.Name, metaMoney(as.Lifetime, cur)), nil
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + as.ID, form: url.Values{"daily_budget": {budget}}}); err != nil {
			return nil, err
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"status": {"ACTIVE"}}}); err != nil {
			return nil, fmt.Errorf("the daily budget of ad set %s was set to %s, but the campaign could not be activated: %w", as.ID, metaMoney(minor, cur), err)
		}
		text = fmt.Sprintf("Campaign %q (%s) is now ACTIVE; its ad set %q (%s) has a daily budget of %s (was %s).", c.Name, id, as.Name, as.ID, metaMoney(minor, cur), metaMoney(as.Daily, cur))
	}
	return &Result{Text: text + s.stillPaused(ctx, id)}, nil
}

// stillPaused says what under a campaign does not run yet.
func (s *metaAdsSession) stillPaused(ctx context.Context, campaign string) string {
	count := func(edge string) (int, int) {
		var out struct {
			Data []struct {
				Status string `json:"status"`
			} `json:"data"`
		}
		if s.g.get(ctx, "/"+campaign+"/"+edge, url.Values{"fields": {"status"}, "limit": {"100"}}, &out) != nil {
			return -1, -1
		}
		paused := 0
		for _, d := range out.Data {
			if d.Status != "ACTIVE" {
				paused++
			}
		}
		return len(out.Data), paused
	}
	sets, pausedSets := count("adsets")
	ads, pausedAds := count("ads")
	if sets < 0 || ads < 0 {
		return ""
	}
	if pausedSets == 0 && pausedAds == 0 && ads > 0 {
		return " Its ad sets and ads are active: it can deliver now."
	}
	return fmt.Sprintf(" Still paused under it: %d of %d ad sets, %d of %d ads. Nothing is delivered until an ad set and an ad under it are active too (activate_ad_set, activate_ad, when the user asks).", pausedSets, sets, pausedAds, ads)
}

func (s *metaAdsSession) activateAdSet(ctx context.Context, a args) (*Result, error) {
	id, err := metaID("adSetId", a.str("adSetId"))
	if err != nil {
		return errResult("%v", err), nil
	}
	daily, err := adsDailyArg(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	as, cur, err := s.budgetObject(ctx, id, true)
	if err != nil {
		return nil, err
	}
	minor, err := metaMinor(daily, cur)
	if err != nil {
		return errResult("dailyBudget: %v", err), nil
	}
	budget := strconv.FormatInt(minor, 10)
	var text string
	if c := as.Campaign; c != nil && (metaPositive(c.Daily) || metaPositive(c.Lifetime)) {
		if metaPositive(c.Lifetime) {
			return errResult("its campaign %q has a lifetime budget (%s); these tools activate with a daily budget only", c.Name, metaMoney(c.Lifetime, cur)), nil
		}
		// The campaign carries the budget: set it there, then the ad set on.
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + c.ID, form: url.Values{"daily_budget": {budget}}}); err != nil {
			return nil, err
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"status": {"ACTIVE"}}}); err != nil {
			return nil, fmt.Errorf("the daily budget of campaign %s was set to %s, but the ad set could not be activated: %w", c.ID, metaMoney(minor, cur), err)
		}
		text = fmt.Sprintf("Ad set %q (%s) is now ACTIVE; its campaign %q carries the budget, now %s a day (was %s).", as.Name, id, c.Name, metaMoney(minor, cur), metaMoney(c.Daily, cur))
	} else {
		if metaPositive(as.Lifetime) {
			return errResult("ad set %q has a lifetime budget (%s); these tools activate with a daily budget only", as.Name, metaMoney(as.Lifetime, cur)), nil
		}
		if _, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id, form: url.Values{"daily_budget": {budget}, "status": {"ACTIVE"}}}); err != nil {
			return nil, err
		}
		text = fmt.Sprintf("Ad set %q (%s) is now ACTIVE with a daily budget of %s (was %s).", as.Name, id, metaMoney(minor, cur), metaMoney(as.Daily, cur))
	}
	if as.Campaign != nil && as.Campaign.Status != "ACTIVE" {
		text += fmt.Sprintf(" Its campaign %q is %s: nothing is delivered until it is activated too (activate_campaign, when the user asks).", as.Campaign.Name, as.Campaign.Status)
	}
	return &Result{Text: text}, nil
}

func (s *metaAdsSession) duplicate(ctx context.Context, a args) (*Result, error) {
	typ := strings.TrimSpace(a.str("type"))
	if typ != "campaign" && typ != "ad_set" && typ != "ad" {
		return errResult("type must be campaign, ad_set or ad"), nil
	}
	id, err := metaID("id", a.str("id"))
	if err != nil {
		return errResult("%v", err), nil
	}
	if _, err := s.owner(ctx, id); err != nil {
		return nil, err
	}
	form := url.Values{"status_option": {"PAUSED"}}
	if typ != "ad" && a.boolean("deepCopy") {
		form.Set("deep_copy", "true")
	}
	if suffix := a.str("renameSuffix"); suffix != "" {
		form.Set("rename_options", metaJSON(map[string]string{"rename_strategy": "ONLY_TOP_LEVEL_RENAME", "rename_suffix": suffix}))
	}
	target := map[string][2]string{"ad_set": {"campaignId", "campaign_id"}, "ad": {"adSetId", "adset_id"}}[typ]
	if target[0] != "" {
		if v := strings.TrimSpace(a.str(target[0])); v != "" {
			tid, err := metaID(target[0], v)
			if err != nil {
				return errResult("%v", err), nil
			}
			if _, err := s.owner(ctx, tid); err != nil {
				return nil, err
			}
			form.Set(target[1], tid)
		}
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + id + "/copies", form: form})
	if err != nil {
		return nil, err
	}
	var out struct {
		Campaign string `json:"copied_campaign_id"`
		AdSet    string `json:"copied_adset_id"`
		Ad       string `json:"copied_ad_id"`
		Objects  []struct {
			Type   string `json:"ad_object_type"`
			Copied string `json:"copied_id"`
		} `json:"ad_object_ids"`
	}
	_ = json.Unmarshal(data, &out)
	copied := out.Campaign + out.AdSet + out.Ad
	if copied == "" {
		return &Result{Text: "Copied, PAUSED:\n" + s.g.object(data)}, nil
	}
	text := strings.ReplaceAll(typ, "_", " ") + " " + id + " copied to " + copied + ", PAUSED."
	if n := len(out.Objects); n > 1 {
		text += fmt.Sprintf(" %d objects copied in all, all paused.", n)
	}
	return &Result{Text: text}, nil
}

func (s *metaAdsSession) createAudience(ctx context.Context, a args) (*Result, error) {
	act, err := s.account(ctx, a)
	if err != nil {
		return errResult("%v", err), nil
	}
	name := strings.TrimSpace(a.str("name"))
	if name == "" {
		return errResult("name is required"), nil
	}
	form := url.Values{"name": {name}}
	if d := strings.TrimSpace(a.str("description")); d != "" {
		form.Set("description", d)
	}
	rule, err := metaObj(a, "rule")
	if err != nil {
		return errResult("%v", err), nil
	}
	switch kind := a.str("kind"); kind {
	case "customer_list":
		src := strings.TrimSpace(a.str("customerFileSource"))
		if src == "" {
			src = "USER_PROVIDED_ONLY"
		}
		form.Set("subtype", "CUSTOM")
		form.Set("customer_file_source", src)
	case "website", "engagement":
		if rule == nil {
			return errResult("rule is required for a %s audience (Meta's audience rule)", kind), nil
		}
		form.Set("rule", metaJSON(rule))
		if kind == "website" {
			if _, ok := a["prefill"]; ok {
				form.Set("prefill", strconv.FormatBool(a.boolean("prefill")))
			}
		}
		if _, ok := a["retentionDays"]; ok {
			form.Set("retention_days", strconv.Itoa(a.integer("retentionDays", 30, 1, 365)))
		}
	case "lookalike":
		origin, err := metaID("originAudienceId", a.str("originAudienceId"))
		if err != nil {
			return errResult("%v", err), nil
		}
		if _, err := s.owner(ctx, origin); err != nil {
			return nil, err
		}
		ratio := 0.01
		if r, has, err := a.amount("ratio"); err != nil {
			return errResult("ratio must be a number from 0.01 to 0.20"), nil
		} else if has {
			ratio = r
		}
		if ratio < 0.01 || ratio > 0.20 {
			return errResult("ratio must be from 0.01 to 0.20"), nil
		}
		spec := map[string]any{"ratio": ratio}
		if c := strings.ToUpper(strings.TrimSpace(a.str("country"))); c != "" {
			spec["country"] = c
		}
		form.Set("subtype", "LOOKALIKE")
		form.Set("origin_audience_id", origin)
		form.Set("lookalike_spec", metaJSON(spec))
	default:
		return errResult("kind must be customer_list, website, engagement or lookalike"), nil
	}
	data, err := s.g.do(ctx, metaCall{method: http.MethodPost, path: "/" + act + "/customaudiences", form: form})
	if err != nil {
		return nil, err
	}
	text := "Audience " + metaCreated(data) + " created in " + act + "."
	if a.str("kind") == "customer_list" {
		text += " Add people with api_request POST /" + metaCreated(data) + "/users (SHA-256 hashed identifiers, Meta's payload schema)."
	}
	return &Result{Text: text}, nil
}
