package connectors

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// LinkedIn Ads: the Advertising API on the customer's own app and token
// (the client, the token's refresh and the error mapping are in
// linkedin.go). Nothing spends without an explicit request: campaign
// groups, campaigns and creatives are created in draft; activating one is
// its own tool, which takes the daily budget the user stated; budgets and
// bids change through update_budget only; and api_request refuses to
// activate anything or touch a budget.

func init() { register(liAdsConnector{}) }

type liAdsConnector struct {
	// api and oauth are LinkedIn's hosts; tests point them at a fake.
	api, oauth string
}

func (c liAdsConnector) hosts() (string, string) {
	return cmp.Or(c.api, liAPIBase), cmp.Or(c.oauth, liOAuthBase)
}

const liAdsRole = "a user of the ad account with a role that allows it (campaign manager, account manager or billing admin; creative manager for ads; viewers only read). In the Advertising API's Development tier the ad account must also be added to the app (developer portal → your app → Products → Advertising API → View Ad Accounts)"

var (
	liNeedAdsRead   = liNeed{scopes: []string{"r_ads", "rw_ads"}, product: liProductAds, role: "a user of the ad account"}
	liNeedAdsWrite  = liNeed{scopes: []string{"rw_ads"}, product: liProductAds, role: liAdsRole}
	liNeedReporting = liNeed{scopes: []string{"r_ads_reporting"}, product: liProductAds, role: "a user of the ad account"}
	liNeedLeads     = liNeed{scopes: []string{"r_marketing_leadgen_automation"}, product: liProductLeads, role: "a user of the ad account and an administrator, lead gen forms manager, content administrator, curator or analyst of the Page the forms belong to"}
)

func (liAdsConnector) Spec() Spec {
	return Spec{
		Type: "linkedin_ads", Name: "LinkedIn Ads", SecretKind: "credentials",
		Description: "Read your LinkedIn ad accounts, campaign groups, campaigns, ads, analytics, targeting and lead forms; create campaigns and ads in draft. Activating one and changing a budget are separate tools that take the daily budget you state. Runs on your own LinkedIn developer app with the Advertising API.",
		SecretLabel: "LinkedIn access token", SecretHint: "A token from LinkedIn's token generator, for your own app with the Advertising API",
		SecretParts: liSecretParts("r_ads r_ads_reporting rw_ads r_organization_admin r_basicprofile (and r_marketing_leadgen_automation with the Lead Sync API)"),
		Fields: []Field{
			{Key: "adAccountIds", Label: "Allowed ad accounts", Type: "textarea", Placeholder: "512345678\nurn:li:sponsoredAccount:598765432", Hint: "Ad account ids (in Campaign Manager's address, linkedin.com/campaignmanager/accounts/<id>) or URNs, one per line. Empty: every ad account the member can use. When set, the tools refuse any other."},
			{Key: "defaultAdAccountId", Label: "Default ad account", Type: "text", Placeholder: "512345678", Hint: "Used when the agent names none. Empty: the only ad account within reach, if there is one."},
			{Key: "maxDailyBudget", Label: "Daily budget cap", Type: "number", Hint: "Optional, in the ad account's currency. When set, no activation, budget change or new campaign may have a higher daily budget. Empty: no cap; the user's stated budget always applies."},
			liVersionField(),
		},
		Docs: "/docs/connectors/linkedin",
	}
}

// liAccountID reads an ad account given as its id or URN.
func liAccountID(s string) (string, bool) {
	id := strings.TrimPrefix(strings.TrimSpace(s), "urn:li:sponsoredAccount:")
	return id, liDigits.MatchString(id)
}

func (liAdsConnector) Validate(cfg Config) (Config, error) {
	out := Config{}
	if err := liValidateVersion(cfg, out); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, v := range cfg.list("adAccountIds") {
		id, ok := liAccountID(v)
		if !ok {
			return nil, fmt.Errorf("%q is not an ad account id: use the number in Campaign Manager's address or the URN urn:li:sponsoredAccount:<id>", v)
		}
		ids = appendOnce(ids, id)
	}
	out["adAccountIds"] = ids
	if v := cfg.str("defaultAdAccountId", ""); v != "" {
		id, ok := liAccountID(v)
		if !ok {
			return nil, fmt.Errorf("%q is not an ad account id", v)
		}
		if len(ids) > 0 && !slices.Contains(ids, id) {
			return nil, errors.New("the default ad account is not among the allowed ones")
		}
		out["defaultAdAccountId"] = id
	}
	if c, ok, err := liCap(cfg); err != nil {
		return nil, err
	} else if ok {
		out["maxDailyBudget"] = c
	}
	return out, nil
}

// liCap reads the optional daily budget cap.
func liCap(cfg Config) (float64, bool, error) {
	var f float64
	switch v := cfg["maxDailyBudget"].(type) {
	case nil:
		return 0, false, nil
	case float64:
		f = v
	case int:
		f = float64(v)
	case string:
		if strings.TrimSpace(v) == "" {
			return 0, false, nil
		}
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(v), 64); err != nil {
			return 0, false, errors.New("the daily budget cap must be a number")
		}
	default:
		return 0, false, errors.New("the daily budget cap must be a number")
	}
	if f <= 0 {
		return 0, false, nil
	}
	return f, true, nil
}

const (
	liAccProp    = `"adAccount":{"type":"string","description":"Ad account id or URN. Default: the connector's default, or the only ad account within reach."}`
	liCampProp   = `"campaign":{"type":"string","description":"Campaign id or URN (urn:li:sponsoredCampaign:…)"}`
	liGroupProp  = `"campaignGroup":{"type":"string","description":"Campaign group id or URN (urn:li:sponsoredCampaignGroup:…)"}`
	liCreatProp  = `"creative":{"type":"string","description":"Creative id or URN (urn:li:sponsoredCreative:…)"}`
	liPageTokens = `"pageSize":{"type":"integer","description":"default 50, max 1000"},"pageToken":{"type":"string","description":"from the previous page"}`
	liDailyProp  = `"dailyBudget":{"type":"number","description":"The daily budget the user stated, in the ad account's currency (no default). Applied with the activation."}`
	liTargeting  = `"targeting":{"type":"object","description":"Audience. Either LinkedIn's targetingCriteria ({\"include\":{\"and\":[{\"or\":{\"urn:li:adTargetingFacet:locations\":[\"urn:li:geo:103644278\"]}}]},\"exclude\":{\"or\":{…}}}), or the short form {\"locations\":[\"urn:li:geo:…\"],\"seniorities\":[…],\"exclude\":{\"titles\":[…]}} where each facet is ANDed and its values ORed. Entity URNs come from targeting_entities. The audience must be over 300 members."}`
)

func (liAdsConnector) Tools(cfg Config) []model.ToolSnapshot {
	limit := ""
	if ids := cfg.list("adAccountIds"); len(ids) > 0 {
		limit = " Limited to the ad accounts " + strings.Join(ids, ", ") + "."
	}
	activation := " Call it only when the user explicitly asked to activate it, with the daily budget they stated; never on your own initiative."
	return []model.ToolSnapshot{
		tool("list_ad_accounts", "List ad accounts", "The ad accounts the member can use: id, name, currency, status, test flag and the member's role."+limit, `{"type":"object","properties":{}}`, true, false),
		tool("get_ad_account", "Read an ad account", "An ad account's details: name, currency, status, serving statuses, type, the Page it belongs to.", `{"type":"object","properties":{`+liAccProp+`}}`, true, false),
		tool("list_campaign_groups", "List campaign groups", "The campaign groups of an ad account: id, name, status, budgets, schedule, objective. Default statuses: ACTIVE, PAUSED, DRAFT.", `{"type":"object","properties":{`+liAccProp+`,"statuses":{"type":"array","items":{"type":"string","enum":["ACTIVE","PAUSED","DRAFT","ARCHIVED","CANCELED","PENDING_DELETION","REMOVED"]}},`+liPageTokens+`}}`, true, false),
		tool("get_campaign_group", "Read a campaign group", "One campaign group: status, serving statuses, budgets, budget optimization, schedule.", `{"type":"object","properties":{`+liAccProp+`,`+liGroupProp+`},"required":["campaignGroup"]}`, true, false),
		tool("list_campaigns", "List campaigns", "The campaigns of an ad account, optionally of one campaign group: id, name, status, type, objective, bid, daily and total budgets. Default statuses: ACTIVE, PAUSED, DRAFT.", `{"type":"object","properties":{`+liAccProp+`,`+liGroupProp+`,"statuses":{"type":"array","items":{"type":"string","enum":["ACTIVE","PAUSED","DRAFT","ARCHIVED","COMPLETED","CANCELED","PENDING_DELETION","REMOVED"]}},`+liPageTokens+`}}`, true, false),
		tool("get_campaign", "Read a campaign", "One campaign in full: status, serving statuses, budgets, bid, objective, optimization, format, locale, schedule and targeting.", `{"type":"object","properties":{`+liAccProp+`,`+liCampProp+`},"required":["campaign"]}`, true, false),
		tool("list_creatives", "List ads", "The creatives (ads) of an ad account, optionally of some campaigns: id, name, campaign, intended status, serving, review status, the post they promote.", `{"type":"object","properties":{`+liAccProp+`,"campaigns":{"type":"array","items":{"type":"string"}},"statuses":{"type":"array","items":{"type":"string","enum":["ACTIVE","PAUSED","DRAFT","ARCHIVED","CANCELED","PENDING_DELETION","REMOVED"]}},"pageSize":{"type":"integer","description":"default 50, max 100"},"pageToken":{"type":"string"}}}`, true, false),
		tool("analytics", "Ads analytics", "Ad performance from LinkedIn's reporting: impressions, clicks, spend, conversions, leads, video views… over a date range, per day, month or in total, broken down by up to 3 pivots (CAMPAIGN, CAMPAIGN_GROUP, CREATIVE, ACCOUNT, SHARE, COMPANY; the demographic ones MEMBER_COMPANY, MEMBER_JOB_FUNCTION, MEMBER_JOB_TITLE, MEMBER_SENIORITY, MEMBER_INDUSTRY, MEMBER_COMPANY_SIZE, MEMBER_COUNTRY_V2, MEMBER_REGION_V2 alone; PLACEMENT_NAME, IMPRESSION_DEVICE_TYPE, CONVERSION…). Names are resolved. Demographic data is approximate (top values, a few events minimum, 12 to 24 h late)."+limit, liAnalyticsSchema, true, false),
		tool("targeting_facets", "Targeting facets", "The audience facets LinkedIn offers (locations, industries, seniorities, job functions, titles, skills, company sizes, employers…) with their URNs and how to look up their values.", `{"type":"object","properties":{}}`, true, false),
		tool("targeting_entities", "Find targeting values", "Values of a targeting facet: by text (query, e.g. a city, a title, a company) or all of a small facet (seniorities, job functions, company sizes…), or the names of given URNs.", `{"type":"object","properties":{"facet":{"type":"string","description":"facet name or URN, e.g. locations, titles, urn:li:adTargetingFacet:skills"},"query":{"type":"string","description":"text to search"},"urns":{"type":"array","items":{"type":"string"},"description":"URNs to name, instead of a facet"},"locale":{"type":"string","description":"e.g. en_US (default), fr_FR"}}}`, true, false),
		tool("audience_count", "Audience size", "How many members a targeting reaches (LinkedIn rounds it, and gives 0 under 300, the minimum to run).", `{"type":"object","properties":{`+liTargeting+`},"required":["targeting"]}`, true, false),
		tool("budget_pricing", "Bid and budget guidance", "LinkedIn's minimum, maximum and suggested bid and daily budget for an audience and a campaign setup, in the ad account's currency.", `{"type":"object","properties":{`+liAccProp+`,`+liTargeting+`,"campaignType":{"type":"string","enum":["SPONSORED_UPDATES","TEXT_AD","SPONSORED_INMAILS","DYNAMIC"]},"bidType":{"type":"string","enum":["CPM","CPC","CPV"]},"objective":{"type":"string"},"optimizationTarget":{"type":"string"},"dailyBudget":{"type":"number"}},"required":["targeting","campaignType","bidType"]}`, true, false),
		tool("list_lead_forms", "List lead forms", "The lead gen forms of an ad account: id, name, state, version, questions.", `{"type":"object","properties":{`+liAccProp+`,"count":{"type":"integer"},"start":{"type":"integer"}}}`, true, false),
		tool("list_leads", "List leads", "Leads submitted through an ad account's lead gen forms, newest first, with their answers. Needs the Lead Sync API (scope r_marketing_leadgen_automation). Leads are shown, never kept by Exorails.", `{"type":"object","properties":{`+liAccProp+`,"form":{"type":"string","description":"lead form id (list_lead_forms); default: every form"},`+liRange+`,"count":{"type":"integer","description":"default 25, max 100"},"start":{"type":"integer"},"testLeads":{"type":"boolean","description":"only test leads"}}}`, true, false),
		tool("create_campaign_group", "Create a campaign group", "Create a campaign group in DRAFT: nothing runs or spends until activate_campaign_group.", `{"type":"object","properties":{`+liAccProp+`,"name":{"type":"string"},"start":{"type":"string","description":"YYYY-MM-DD or RFC 3339; default now"},"end":{"type":"string","description":"required with totalBudget"},"totalBudget":{"type":"number","description":"lifetime budget, in the account's currency"},"objective":{"type":"string","description":"BRAND_AWARENESS, WEBSITE_VISIT, ENGAGEMENT, VIDEO_VIEW, LEAD_GENERATION, WEBSITE_CONVERSION, JOB_APPLICANT… (its campaigns inherit it)"},"budgetOptimization":{"type":"object","description":"e.g. {\"budgetOptimizationStrategy\":\"DYNAMIC\",\"bidStrategy\":\"MAXIMUM_DELIVERY\"}: LinkedIn spreads one daily budget across the group's campaigns"}},"required":["name"]}`, false, false),
		tool("create_campaign", "Create a campaign", "Create a campaign in DRAFT in a campaign group, with its audience, bid and budget: nothing runs or spends until activate_campaign. LinkedIn finishes validating a draft at activation.", liCreateCampaignSchema, false, false),
		tool("create_creative", "Create an ad", "Create an ad (creative) in DRAFT in a campaign, from an existing post of the Page (post) or a new ad-only post (inline: the Page, text, and a link, image or video by public https URL). Nothing runs until activate_creative and an active campaign.", liCreateCreativeSchema, false, false),
		tool("update_campaign_group", "Edit a campaign group", "Rename a campaign group or change its schedule. Status and budget have their own tools.", `{"type":"object","properties":{`+liAccProp+`,`+liGroupProp+`,"name":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"}},"required":["campaignGroup"]}`, false, false),
		tool("update_campaign", "Edit a campaign", "Change a campaign's name, audience, schedule, locale, LinkedIn Audience Network and audience expansion settings, ad rotation or political intent. Status, budgets and bid have their own tools.", `{"type":"object","properties":{`+liAccProp+`,`+liCampProp+`,"name":{"type":"string"},`+liTargeting+`,"start":{"type":"string"},"end":{"type":"string"},"locale":{"type":"string","description":"e.g. en_US"},"offsiteDeliveryEnabled":{"type":"boolean"},"audienceExpansionEnabled":{"type":"boolean"},"creativeSelection":{"type":"string","enum":["OPTIMIZED","ROUND_ROBIN"]},"politicalIntent":{"type":"string","enum":["NOT_POLITICAL","POLITICAL","NOT_DECLARED"]}},"required":["campaign"]}`, false, false),
		tool("update_creative", "Rename an ad", "Change an ad's name. Its status has its own tools.", `{"type":"object","properties":{`+liAccProp+`,`+liCreatProp+`,"name":{"type":"string"}},"required":["creative","name"]}`, false, false),
		tool("update_budget", "Change a budget or bid", "Change the daily budget, total budget or bid (unitCost) of a campaign, or the budgets of a campaign group, to amounts the user stated, in the ad account's currency. Reports before and after. Call it only when the user asked for this change.", `{"type":"object","properties":{`+liAccProp+`,`+liCampProp+`,`+liGroupProp+`,"dailyBudget":{"type":"number"},"totalBudget":{"type":"number"},"unitCost":{"type":"number","description":"the bid (campaigns)"}}}`, false, true),
		tool("activate_campaign", "Activate a campaign", "Set a campaign ACTIVE with the daily budget the user stated: it starts spending once its group and an ad are active and approved."+activation+" Reports before and after.", `{"type":"object","properties":{`+liAccProp+`,`+liCampProp+`,`+liDailyProp+`},"required":["campaign","dailyBudget"]}`, false, true),
		tool("activate_campaign_group", "Activate a campaign group", "Set a campaign group ACTIVE: its active campaigns start spending. dailyBudget is the most the user agreed the group may spend per day: applied as the group's own daily budget when LinkedIn spreads it across campaigns (dynamic budget), otherwise checked against its active campaigns' daily budgets, and refused if they add up to more."+activation, `{"type":"object","properties":{`+liAccProp+`,`+liGroupProp+`,`+liDailyProp+`},"required":["campaignGroup","dailyBudget"]}`, false, true),
		tool("activate_creative", "Activate an ad", "Set an ad ACTIVE (it goes to LinkedIn's review, then serves within its campaign's daily budget)."+activation, `{"type":"object","properties":{`+liAccProp+`,`+liCreatProp+`},"required":["creative"]}`, false, true),
		tool("pause_campaign", "Pause a campaign", "Set a campaign PAUSED: it stops spending.", `{"type":"object","properties":{`+liAccProp+`,`+liCampProp+`},"required":["campaign"]}`, false, false),
		tool("pause_campaign_group", "Pause a campaign group", "Set a campaign group PAUSED: its campaigns stop spending.", `{"type":"object","properties":{`+liAccProp+`,`+liGroupProp+`},"required":["campaignGroup"]}`, false, false),
		tool("pause_creative", "Pause an ad", "Set an ad PAUSED (not possible while LinkedIn reviews it).", `{"type":"object","properties":{`+liAccProp+`,`+liCreatProp+`},"required":["creative"]}`, false, false),
		tool("archive_campaign", "Archive a campaign", "Set a campaign ARCHIVED: it stops for good and leaves the default lists.", `{"type":"object","properties":{`+liAccProp+`,`+liCampProp+`},"required":["campaign"]}`, false, true),
		tool("archive_campaign_group", "Archive a campaign group", "Set a campaign group ARCHIVED.", `{"type":"object","properties":{`+liAccProp+`,`+liGroupProp+`},"required":["campaignGroup"]}`, false, true),
		tool("archive_creative", "Archive an ad", "Set an ad ARCHIVED.", `{"type":"object","properties":{`+liAccProp+`,`+liCreatProp+`},"required":["creative"]}`, false, true),
		tool("api_request", "Call the LinkedIn API", "Any other call to LinkedIn's Advertising API with this token (GET, POST or DELETE on /rest/… with the versioned headers): what the other tools do not cover. It refuses to set a status to ACTIVE or to touch dailyBudget, totalBudget or unitCost: those go through activate_* and update_budget. The host is fixed; the answer is cut at 200 KB."+limit, liAPIRequestSchema, false, true),
	}
}

const liAnalyticsSchema = `{"type":"object","properties":{` + liAccProp + `,
"campaigns":{"type":"array","items":{"type":"string"},"description":"only these campaigns"},
"campaignGroups":{"type":"array","items":{"type":"string"}},
"creatives":{"type":"array","items":{"type":"string"}},
"pivots":{"type":"array","items":{"type":"string"},"description":"1 to 3 breakdowns; default CAMPAIGN. A MEMBER_ pivot goes alone."},
"from":{"type":"string","description":"YYYY-MM-DD; default 30 days ago"},"to":{"type":"string","description":"YYYY-MM-DD; default today"},
"granularity":{"type":"string","enum":["ALL","DAILY","MONTHLY","YEARLY"],"description":"default ALL (one row per pivot value)"},
"metrics":{"type":"array","items":{"type":"string"},"description":"up to 18 of impressions, clicks, costInLocalCurrency, costInUsd, landingPageClicks, externalWebsiteConversions, conversionValueInLocalCurrency, oneClickLeads, oneClickLeadFormOpens, qualifiedLeads, videoViews, videoCompletions, totalEngagements, reactions, comments, shares, follows, approximateMemberReach, sends, opens…; default impressions, clicks, costInLocalCurrency, landingPageClicks, externalWebsiteConversions, oneClickLeads, videoViews, totalEngagements"}}}`

const liCreateCampaignSchema = `{"type":"object","properties":{` + liAccProp + `,` + liGroupProp + `,
"name":{"type":"string"},
"type":{"type":"string","enum":["SPONSORED_UPDATES","TEXT_AD","SPONSORED_INMAILS","DYNAMIC"],"description":"default SPONSORED_UPDATES (sponsored content)"},
"objective":{"type":"string","description":"BRAND_AWARENESS, WEBSITE_VISIT, ENGAGEMENT, VIDEO_VIEW, LEAD_GENERATION, WEBSITE_CONVERSION, JOB_APPLICANT…"},
"costType":{"type":"string","enum":["CPM","CPC","CPV"]},
"unitCost":{"type":"number","description":"the bid, in the account's currency (0 with an automated bid)"},
"dailyBudget":{"type":"number","description":"in the account's currency; dailyBudget or totalBudget is required"},
"totalBudget":{"type":"number"},
"optimizationTarget":{"type":"string","description":"optimizationTargetType: MAX_CLICK, MAX_IMPRESSION, MAX_CONVERSION, MAX_LEAD, MAX_VIDEO_VIEW, MAX_REACH, TARGET_COST_PER_CLICK, NONE…"},
"format":{"type":"string","description":"STANDARD_UPDATE, SINGLE_VIDEO, CAROUSEL, TEXT, SPOTLIGHT, SPONSORED_UPDATE_NATIVE_DOCUMENT… (needed at creation for video, carousel and dynamic)"},
` + liTargeting + `,
"locale":{"type":"string","description":"the ads' language and country, e.g. en_US (default), fr_FR"},
"start":{"type":"string","description":"YYYY-MM-DD or RFC 3339; default now"},"end":{"type":"string"},
"offsiteDeliveryEnabled":{"type":"boolean","description":"LinkedIn Audience Network; default false (must be false for lead gen)"},
"audienceExpansionEnabled":{"type":"boolean","description":"default false"},
"associatedEntity":{"type":"string","description":"the Page (urn:li:organization:…) the ads come from; defaults to the ad account's Page"},
"politicalIntent":{"type":"string","enum":["NOT_POLITICAL","POLITICAL","NOT_DECLARED"],"description":"the advertiser's declaration, required by LinkedIn for ads in the EU: ask the user; default NOT_DECLARED"}},
"required":["campaignGroup","name","costType","targeting"]}`

const liCreateCreativeSchema = `{"type":"object","properties":{` + liAccProp + `,` + liCampProp + `,
"name":{"type":"string"},
"post":{"type":"string","description":"URN of an existing post of the Page to promote (urn:li:share:…, urn:li:ugcPost:…)"},
"inline":{"type":"object","description":"a new ad-only post, instead of post","properties":{"page":{"type":"string","description":"the Page's id or URN"},"text":{"type":"string"},"link":{"type":"object","properties":{"url":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"thumbnailUrl":{"type":"string"}},"required":["url"]},"image":{"type":"object","properties":{"url":{"type":"string"},"altText":{"type":"string"}},"required":["url"]},"video":{"type":"object","properties":{"url":{"type":"string"},"title":{"type":"string"}},"required":["url"]},"landingPage":{"type":"string"},"callToAction":{"type":"string","description":"APPLY, DOWNLOAD, VIEW_QUOTE, LEARN_MORE, SIGN_UP, SUBSCRIBE, REGISTER, JOIN, ATTEND, REQUEST_DEMO, SEE_MORE, BUY_NOW, SHOP_NOW"}},"required":["page","text"]}},
"required":["campaign"]}`

// liAdAccount is an ad account within reach.
type liAdAccount struct {
	ID        string
	Name      string
	Currency  string
	Status    string
	Type      string
	Reference string
	Test      bool
	Role      string
}

type liAdsSession struct {
	c     *liClient
	cfg   Config
	allow map[string]bool

	mu       sync.Mutex
	member   string
	name     string
	accounts []liAdAccount
	accErr   error
	accAt    time.Time
}

var _ Session = (*liAdsSession)(nil)

func (c liAdsConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	sec, err := liParseSecret(secret)
	if err != nil {
		return nil, err
	}
	api, oauth := c.hosts()
	cl, err := newLIClient(g, api, oauth, cfg.str("apiVersion", ""), sec)
	if err != nil {
		return nil, err
	}
	cl.throttle = "LinkedIn's call limit for this app or member is reached (the Advertising API's limits are shown in the developer portal, on your app's Analytics tab)"
	allow := map[string]bool{}
	for _, v := range cfg.list("adAccountIds") {
		if id, ok := liAccountID(v); ok {
			allow[id] = true
		}
	}
	s := &liAdsSession{c: cl, cfg: cfg, allow: allow}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := s.listAccounts(pctx, true); err != nil {
		return nil, err
	}
	return s, nil
}

// Ping checks the token and learns what it reaches: the ad accounts and
// the member's role in each, the member, the token's scopes and expiry.
func (s *liAdsSession) Ping(ctx context.Context) error {
	s.mu.Lock()
	stale := time.Since(s.accAt) > time.Minute
	s.mu.Unlock()
	if stale {
		if _, err := s.listAccounts(ctx, true); err != nil {
			return err
		}
	}
	s.c.introspect(ctx)
	urn, name, err := s.c.whoIs(ctx)
	if IsKind(err, ErrKindAuth) {
		return err
	}
	if urn != "" {
		s.mu.Lock()
		s.member, s.name = urn, name
		s.mu.Unlock()
	}
	return nil
}

func (s *liAdsSession) Facts() map[string]any {
	f := map[string]any{}
	s.mu.Lock()
	if s.member != "" {
		f["account"] = cmp.Or(s.name, s.member)
		f["member"] = s.member
	}
	if s.accErr == nil && !s.accAt.IsZero() {
		list := make([]string, 0, len(s.accounts))
		for _, a := range s.accounts {
			test := ""
			if a.Test {
				test = ", test"
			}
			list = append(list, fmt.Sprintf("%s (%s, %s, %s%s): %s", cmp.Or(a.Name, "?"), a.ID, a.Currency, a.Status, test, cmp.Or(a.Role, "?")))
		}
		f["adAccounts"] = list
	}
	s.mu.Unlock()
	s.c.facts(f)
	return f
}

func (s *liAdsSession) Close() error { return nil }

// listAccounts lists the ad accounts the member can use with their role
// (adAccountUsers) and details (the account search, which with no
// criteria returns every account within reach), kept five minutes.
func (s *liAdsSession) listAccounts(ctx context.Context, fresh bool) ([]liAdAccount, error) {
	s.mu.Lock()
	if !fresh && !s.accAt.IsZero() && time.Since(s.accAt) < 5*time.Minute {
		defer s.mu.Unlock()
		return s.accounts, s.accErr
	}
	s.mu.Unlock()
	accounts, member, err := s.fetchAccounts(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil || s.accAt.IsZero() {
		s.accounts, s.accErr, s.accAt = accounts, err, time.Now()
	}
	if member != "" && s.member == "" {
		s.member = member
	}
	return accounts, err
}

func (s *liAdsSession) fetchAccounts(ctx context.Context) ([]liAdAccount, string, error) {
	if r := s.c.lacks(liNeedAdsRead); r != nil {
		return nil, "", errors.New(r.Text)
	}
	byID := map[string]*liAdAccount{}
	var order []string
	member := ""
	for start := 0; start < 1000; start += 100 {
		var users struct {
			Elements []struct {
				Account string `json:"account"`
				Role    string `json:"role"`
				User    string `json:"user"`
			} `json:"elements"`
		}
		if err := s.c.get(ctx, "/rest/adAccountUsers"+liQuery("q", "authenticatedUser", "start", strconv.Itoa(start), "count", "100"), liNeedAdsRead, &users); err != nil {
			return nil, "", err
		}
		for _, u := range users.Elements {
			id, ok := liAccountID(u.Account)
			if !ok {
				continue
			}
			member = cmp.Or(member, u.User)
			if byID[id] == nil {
				byID[id] = &liAdAccount{ID: id}
				order = append(order, id)
			}
			byID[id].Role = u.Role
		}
		if len(users.Elements) < 100 {
			break
		}
	}
	var search struct {
		Elements []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			Currency  string `json:"currency"`
			Status    string `json:"status"`
			Type      string `json:"type"`
			Reference string `json:"reference"`
			Test      bool   `json:"test"`
		} `json:"elements"`
	}
	if err := s.c.get(ctx, "/rest/adAccounts"+liQuery("q", "search", "pageSize", "1000"), liNeedAdsRead, &search); err == nil {
		for _, e := range search.Elements {
			id := strconv.FormatInt(e.ID, 10)
			a := byID[id]
			if a == nil {
				a = &liAdAccount{ID: id}
				byID[id] = a
				order = append(order, id)
			}
			a.Name, a.Currency, a.Status, a.Type, a.Reference, a.Test = e.Name, e.Currency, e.Status, e.Type, e.Reference, e.Test
		}
	} else if !IsKind(err, ErrKindDenied) && !IsKind(err, ErrKindInvalid) {
		return nil, "", err
	}
	out := make([]liAdAccount, 0, len(order))
	for _, id := range order {
		if len(s.allow) > 0 && !s.allow[id] {
			continue
		}
		out = append(out, *byID[id])
	}
	return out, member, nil
}

// account resolves the ad account a tool works in: given, else the
// default, else the only one within reach; it must be allowed. Its
// currency is known (read when the list does not have it).
func (s *liAdsSession) account(ctx context.Context, raw string) (*liAdAccount, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = s.cfg.str("defaultAdAccountId", "")
	}
	if raw == "" && len(s.allow) == 1 {
		for id := range s.allow {
			raw = id
		}
	}
	list, lerr := s.listAccounts(ctx, false)
	if raw == "" {
		if lerr != nil {
			return nil, lerr
		}
		if len(list) != 1 {
			ids := make([]string, 0, len(list))
			for _, a := range list {
				ids = append(ids, fmt.Sprintf("%s (%s)", a.ID, a.Name))
			}
			if len(ids) == 0 {
				return nil, errors.New("no ad account within reach of this token")
			}
			return nil, errors.New("adAccount is required: one of " + strings.Join(ids, ", "))
		}
		raw = list[0].ID
	}
	id, ok := liAccountID(raw)
	if !ok {
		return nil, fmt.Errorf("%q is not an ad account id", raw)
	}
	if len(s.allow) > 0 && !s.allow[id] {
		return nil, fmt.Errorf("the ad account %s is not among this connector's allowed ad accounts (%s)", id, strings.Join(slices.Sorted(maps.Keys(s.allow)), ", "))
	}
	for _, a := range list {
		if a.ID == id && a.Currency != "" {
			return &a, nil
		}
	}
	var e struct {
		Name      string `json:"name"`
		Currency  string `json:"currency"`
		Status    string `json:"status"`
		Type      string `json:"type"`
		Reference string `json:"reference"`
		Test      bool   `json:"test"`
	}
	if err := s.c.get(ctx, "/rest/adAccounts/"+id, liNeedAdsRead, &e); err != nil {
		return nil, err
	}
	return &liAdAccount{ID: id, Name: e.Name, Currency: e.Currency, Status: e.Status, Type: e.Type, Reference: e.Reference, Test: e.Test}, nil
}

func (a *liAdAccount) urn() string { return "urn:li:sponsoredAccount:" + a.ID }

// liEntityID reads a campaign or campaign group id given as a number or a
// URN of its kind.
func liEntityID(raw, kind, what string) (string, error) {
	id := strings.TrimPrefix(strings.TrimSpace(raw), "urn:li:"+kind+":")
	if !liDigits.MatchString(id) {
		return "", fmt.Errorf("%s: give its id or URN (urn:li:%s:…)", what, kind)
	}
	return id, nil
}

// liCreativeURN reads a creative id or URN.
func liCreativeURN(raw string) (string, error) {
	id := strings.TrimPrefix(strings.TrimSpace(raw), "urn:li:sponsoredCreative:")
	if !liDigits.MatchString(id) {
		return "", errors.New("creative: give its id or URN (urn:li:sponsoredCreative:…)")
	}
	return "urn:li:sponsoredCreative:" + id, nil
}

// liAmount is a LinkedIn money amount.
type liAmount struct {
	Amount       string `json:"amount"`
	CurrencyCode string `json:"currencyCode"`
}

func (m *liAmount) String() string {
	if m == nil || m.Amount == "" {
		return "none"
	}
	return m.Amount + " " + m.CurrencyCode
}

func (m *liAmount) value() float64 {
	if m == nil {
		return 0
	}
	f, _ := strconv.ParseFloat(m.Amount, 64)
	return f
}

// money reads an amount argument in the account's currency: ok is false
// when it is absent.
func liMoney(a args, key, currency string) (map[string]any, float64, bool, error) {
	raw, ok := a[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil, 0, false, nil
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		s := strings.TrimSpace(strings.Trim(string(raw), `"`))
		var err error
		if f, err = strconv.ParseFloat(strings.Fields(s + " x")[0], 64); err != nil {
			return nil, 0, false, fmt.Errorf("%s must be a number in the ad account's currency (%s)", key, currency)
		}
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil, 0, false, fmt.Errorf("%s must be a positive amount", key)
	}
	return map[string]any{"amount": strconv.FormatFloat(f, 'f', 2, 64), "currencyCode": currency}, f, true, nil
}

// capped refuses a daily budget above the connector's cap.
func (s *liAdsSession) capped(daily float64, currency string) error {
	if c, ok, _ := liCap(s.cfg); ok && daily > c {
		return fmt.Errorf("the daily budget %.2f %s is above this connector's cap of %.2f %s: an administrator can raise it in the connector's options", daily, currency, c, currency)
	}
	return nil
}

type liCampaignGroup struct {
	ID                 int64     `json:"id"`
	Name               string    `json:"name"`
	Status             string    `json:"status"`
	ServingStatuses    []string  `json:"servingStatuses"`
	TotalBudget        *liAmount `json:"totalBudget"`
	DailyBudget        *liAmount `json:"dailyBudget"`
	ObjectiveType      string    `json:"objectiveType"`
	Test               bool      `json:"test"`
	BudgetOptimization *struct {
		BidStrategy string `json:"bidStrategy"`
		Strategy    string `json:"budgetOptimizationStrategy"`
	} `json:"budgetOptimization"`
	RunSchedule *liSchedule `json:"runSchedule"`
}

type liSchedule struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

func (r *liSchedule) String() string {
	if r == nil {
		return ""
	}
	day := func(ms int64) string {
		if ms <= 0 {
			return "…"
		}
		return time.UnixMilli(ms).UTC().Format("2006-01-02")
	}
	return day(r.Start) + " → " + day(r.End)
}

type liCampaign struct {
	ID                     int64           `json:"id"`
	Name                   string          `json:"name"`
	CampaignGroup          string          `json:"campaignGroup"`
	Status                 string          `json:"status"`
	ServingStatuses        []string        `json:"servingStatuses"`
	Type                   string          `json:"type"`
	CostType               string          `json:"costType"`
	ObjectiveType          string          `json:"objectiveType"`
	OptimizationTargetType string          `json:"optimizationTargetType"`
	Format                 string          `json:"format"`
	UnitCost               *liAmount       `json:"unitCost"`
	DailyBudget            *liAmount       `json:"dailyBudget"`
	TotalBudget            *liAmount       `json:"totalBudget"`
	RunSchedule            *liSchedule     `json:"runSchedule"`
	TargetingCriteria      json.RawMessage `json:"targetingCriteria"`
	Locale                 *struct {
		Country  string `json:"country"`
		Language string `json:"language"`
	} `json:"locale"`
	OffsiteDeliveryEnabled   bool   `json:"offsiteDeliveryEnabled"`
	AudienceExpansionEnabled bool   `json:"audienceExpansionEnabled"`
	PoliticalIntent          string `json:"politicalIntent"`
	AssociatedEntity         string `json:"associatedEntity"`
	Test                     bool   `json:"test"`
}

type liCreative struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Campaign       string `json:"campaign"`
	IntendedStatus string `json:"intendedStatus"`
	IsServing      bool   `json:"isServing"`
	Review         *struct {
		Status           string   `json:"status"`
		RejectionReasons []string `json:"rejectionReasons"`
	} `json:"review"`
	ServingHoldReasons []string       `json:"servingHoldReasons"`
	Content            map[string]any `json:"content"`
}

// what says what a creative shows.
func (c *liCreative) what() string {
	if ref, ok := c.Content["reference"].(string); ok {
		return ref
	}
	for k := range c.Content {
		return k
	}
	return ""
}

func (s *liAdsSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	var res *Result
	switch name {
	case "list_ad_accounts":
		res, err = s.listAccountsTool(ctx)
	case "get_ad_account":
		res, err = s.getAccount(ctx, a)
	case "list_campaign_groups":
		res, err = s.listGroups(ctx, a)
	case "get_campaign_group":
		res, err = s.getGroupTool(ctx, a)
	case "list_campaigns":
		res, err = s.listCampaigns(ctx, a)
	case "get_campaign":
		res, err = s.getCampaignTool(ctx, a)
	case "list_creatives":
		res, err = s.listCreatives(ctx, a)
	case "analytics":
		res, err = s.analytics(ctx, a)
	case "targeting_facets":
		res, err = s.facets(ctx)
	case "targeting_entities":
		res, err = s.entities(ctx, a)
	case "audience_count":
		res, err = s.audienceCount(ctx, a)
	case "budget_pricing":
		res, err = s.budgetPricing(ctx, a)
	case "list_lead_forms":
		res, err = s.listLeadForms(ctx, a)
	case "list_leads":
		res, err = s.listLeads(ctx, a)
	case "create_campaign_group":
		res, err = s.createGroup(ctx, a)
	case "create_campaign":
		res, err = s.createCampaign(ctx, a)
	case "create_creative":
		res, err = s.createCreative(ctx, a)
	case "update_campaign_group":
		res, err = s.updateGroup(ctx, a)
	case "update_campaign":
		res, err = s.updateCampaign(ctx, a)
	case "update_creative":
		res, err = s.updateCreative(ctx, a)
	case "update_budget":
		res, err = s.updateBudget(ctx, a)
	case "activate_campaign":
		res, err = s.activateCampaign(ctx, a)
	case "activate_campaign_group":
		res, err = s.activateGroup(ctx, a)
	case "activate_creative":
		res, err = s.activateCreative(ctx, a)
	case "pause_campaign":
		res, err = s.setCampaignStatus(ctx, a, "PAUSED")
	case "archive_campaign":
		res, err = s.setCampaignStatus(ctx, a, "ARCHIVED")
	case "pause_campaign_group":
		res, err = s.setGroupStatus(ctx, a, "PAUSED")
	case "archive_campaign_group":
		res, err = s.setGroupStatus(ctx, a, "ARCHIVED")
	case "pause_creative":
		res, err = s.setCreativeStatus(ctx, a, "PAUSED")
	case "archive_creative":
		res, err = s.setCreativeStatus(ctx, a, "ARCHIVED")
	case "api_request":
		res, err = s.apiRequest(ctx, a)
	default:
		return nil, ErrUnknownTool
	}
	if err != nil {
		return errResult("%s", s.c.scrub(err.Error())), nil
	}
	return res, nil
}

func (s *liAdsSession) listAccountsTool(ctx context.Context) (*Result, error) {
	list, err := s.listAccounts(ctx, true)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return &Result{Text: "No ad account within reach of this token."}, nil
	}
	rows := make([][]any, 0, len(list))
	for _, a := range list {
		rows = append(rows, []any{a.ID, a.Name, a.Currency, a.Status, a.Type, a.Test, a.Role})
	}
	return &Result{Text: table([]string{"id", "name", "currency", "status", "type", "test", "role"}, rows, false)}, nil
}

func (s *liAdsSession) getAccount(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := s.c.get(ctx, "/rest/adAccounts/"+acc.ID, liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	delete(out, "version")
	delete(out, "changeAuditStamps")
	b, _ := json.Marshal(out)
	return &Result{Text: pretty(b)}, nil
}

// statusSearch is the search criteria of a status list (default the ones
// that matter day to day).
func liStatusSearch(statuses []string, def ...string) string {
	if len(statuses) == 0 {
		statuses = def
	}
	enc := make([]string, 0, len(statuses))
	for _, st := range statuses {
		st = strings.ToUpper(strings.TrimSpace(st))
		if liUpperRe.MatchString(st) {
			enc = append(enc, st)
		}
	}
	return "status:(values:" + liList(enc...) + ")"
}

// liPage reads pageSize and pageToken.
func liPageArgs(a args, def, max int) string {
	q := "&pageSize=" + strconv.Itoa(a.integer("pageSize", def, 1, max))
	if t := strings.TrimSpace(a.str("pageToken")); t != "" {
		q += "&pageToken=" + liEsc(t)
	}
	return q
}

func liNextPage(meta map[string]any) string {
	if t, _ := meta["nextPageToken"].(string); t != "" {
		return "\nNext page: pageToken=" + t
	}
	return ""
}

func (s *liAdsSession) listGroups(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	var out struct {
		Elements []liCampaignGroup `json:"elements"`
		Metadata map[string]any    `json:"metadata"`
	}
	path := "/rest/adAccounts/" + acc.ID + "/adCampaignGroups?q=search&search=(" + liStatusSearch(a.strings("statuses"), "ACTIVE", "PAUSED", "DRAFT") + ")&sortOrder=DESCENDING" + liPageArgs(a, 50, 1000)
	if err := s.c.get(ctx, path, liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No campaign group with these statuses."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, g := range out.Elements {
		rows = append(rows, []any{g.ID, g.Name, g.Status, strings.Join(g.ServingStatuses, " "), g.TotalBudget.String(), g.DailyBudget.String(), g.RunSchedule.String(), g.ObjectiveType})
	}
	return &Result{Text: clipOutput(table([]string{"id", "name", "status", "serving", "total budget", "daily budget", "schedule", "objective"}, rows, false) + liNextPage(out.Metadata))}, nil
}

func (s *liAdsSession) getGroup(ctx context.Context, acc *liAdAccount, id string) (*liCampaignGroup, error) {
	var g liCampaignGroup
	if err := s.c.get(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups/"+id, liNeedAdsRead, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

func (s *liAdsSession) getGroupTool(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaignGroup"), "sponsoredCampaignGroup", "campaignGroup")
	if err != nil {
		return nil, err
	}
	g, err := s.getGroup(ctx, acc, id)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Campaign group %d: %s\n", g.ID, g.Name)
	fmt.Fprintf(&b, "Status: %s (serving: %s)\n", g.Status, cmp.Or(strings.Join(g.ServingStatuses, ", "), "?"))
	fmt.Fprintf(&b, "Total budget: %s · daily budget: %s\n", g.TotalBudget, g.DailyBudget)
	if g.BudgetOptimization != nil {
		fmt.Fprintf(&b, "Budget optimization: %s, bid strategy %s\n", g.BudgetOptimization.Strategy, g.BudgetOptimization.BidStrategy)
	}
	fmt.Fprintf(&b, "Schedule: %s\nObjective: %s\nTest: %v", g.RunSchedule, cmp.Or(g.ObjectiveType, "none"), g.Test)
	return &Result{Text: b.String()}, nil
}

func (s *liAdsSession) listCampaigns(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	search := liStatusSearch(a.strings("statuses"), "ACTIVE", "PAUSED", "DRAFT")
	if g := strings.TrimSpace(a.str("campaignGroup")); g != "" {
		id, err := liEntityID(g, "sponsoredCampaignGroup", "campaignGroup")
		if err != nil {
			return nil, err
		}
		search = "campaignGroup:(values:" + liList(liEsc("urn:li:sponsoredCampaignGroup:"+id)) + ")," + search
	}
	var out struct {
		Elements []liCampaign   `json:"elements"`
		Metadata map[string]any `json:"metadata"`
	}
	if err := s.c.get(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns?q=search&search=("+search+")&sortOrder=DESCENDING"+liPageArgs(a, 50, 1000), liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No campaign with these criteria."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, c := range out.Elements {
		rows = append(rows, []any{c.ID, c.Name, liLastID(c.CampaignGroup), c.Status, c.Type, c.ObjectiveType, c.CostType + " " + c.UnitCost.String(), c.DailyBudget.String(), c.TotalBudget.String()})
	}
	return &Result{Text: clipOutput(table([]string{"id", "name", "group", "status", "type", "objective", "bid", "daily budget", "total budget"}, rows, false) + liNextPage(out.Metadata))}, nil
}

func (s *liAdsSession) getCampaign(ctx context.Context, acc *liAdAccount, id string) (*liCampaign, error) {
	var c liCampaign
	if err := s.c.get(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns/"+id, liNeedAdsRead, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *liAdsSession) getCampaignTool(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaign"), "sponsoredCampaign", "campaign")
	if err != nil {
		return nil, err
	}
	c, err := s.getCampaign(ctx, acc, id)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Campaign %d: %s (group %s)\n", c.ID, c.Name, liLastID(c.CampaignGroup))
	fmt.Fprintf(&b, "Status: %s (serving: %s)\n", c.Status, cmp.Or(strings.Join(c.ServingStatuses, ", "), "?"))
	fmt.Fprintf(&b, "Type: %s · format: %s · objective: %s · optimization: %s\n", c.Type, cmp.Or(c.Format, "?"), cmp.Or(c.ObjectiveType, "?"), cmp.Or(c.OptimizationTargetType, "?"))
	fmt.Fprintf(&b, "Bid: %s %s · daily budget: %s · total budget: %s\n", c.CostType, c.UnitCost, c.DailyBudget, c.TotalBudget)
	fmt.Fprintf(&b, "Schedule: %s\n", c.RunSchedule)
	if c.Locale != nil {
		fmt.Fprintf(&b, "Locale: %s_%s\n", c.Locale.Language, c.Locale.Country)
	}
	fmt.Fprintf(&b, "Audience Network: %v · audience expansion: %v · political intent: %s · test: %v\n", c.OffsiteDeliveryEnabled, c.AudienceExpansionEnabled, cmp.Or(c.PoliticalIntent, "?"), c.Test)
	if c.AssociatedEntity != "" {
		b.WriteString("Associated with: " + c.AssociatedEntity + "\n")
	}
	if len(c.TargetingCriteria) > 0 {
		b.WriteString("Targeting: " + string(c.TargetingCriteria))
	}
	return &Result{Text: clipOutput(strings.TrimSpace(b.String()))}, nil
}

func (s *liAdsSession) listCreatives(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	q := "?q=criteria&sortOrder=DESCENDING" + liPageArgs(a, 50, 100)
	if cs := a.strings("campaigns"); len(cs) > 0 {
		urns := make([]string, 0, len(cs))
		for _, c := range cs {
			id, err := liEntityID(c, "sponsoredCampaign", "campaigns")
			if err != nil {
				return nil, err
			}
			urns = append(urns, "urn:li:sponsoredCampaign:"+id)
		}
		q += "&campaigns=" + liURNList(urns)
	}
	if st := a.strings("statuses"); len(st) > 0 {
		enc := []string{}
		for _, x := range st {
			if x = strings.ToUpper(strings.TrimSpace(x)); liUpperRe.MatchString(x) {
				enc = append(enc, x)
			}
		}
		q += "&intendedStatuses=" + liList(enc...)
	}
	r, err := s.c.send(ctx, http.MethodGet, "/rest/adAccounts/"+acc.ID+"/creatives"+q, nil, "FINDER")
	if err != nil {
		return nil, err
	}
	if r.status >= 300 {
		return nil, s.c.fail(r, liNeedAdsRead)
	}
	var out struct {
		Elements []liCreative   `json:"elements"`
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.Unmarshal(r.data, &out); err != nil {
		return nil, errors.New("LinkedIn's answer could not be read")
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No ads with these criteria."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, c := range out.Elements {
		review := ""
		if c.Review != nil {
			review = strings.TrimSpace(c.Review.Status + " " + strings.Join(c.Review.RejectionReasons, ", "))
		}
		rows = append(rows, []any{liLastID(c.ID), c.Name, liLastID(c.Campaign), c.IntendedStatus, c.IsServing, review, c.what()})
	}
	return &Result{Text: clipOutput(table([]string{"id", "name", "campaign", "status", "serving", "review", "content"}, rows, false) + liNextPage(out.Metadata))}, nil
}

// ---- analytics ----

var liDefaultMetrics = []string{"impressions", "clicks", "costInLocalCurrency", "landingPageClicks", "externalWebsiteConversions", "oneClickLeads", "videoViews", "totalEngagements"}

var liMetricRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*$`)

func (s *liAdsSession) analytics(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedReporting); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	pivots := a.strings("pivots")
	if len(pivots) == 0 {
		pivots = []string{"CAMPAIGN"}
	}
	if len(pivots) > 3 {
		return nil, errors.New("at most 3 pivots")
	}
	for i, p := range pivots {
		pivots[i] = strings.ToUpper(strings.TrimSpace(p))
		if !liUpperRe.MatchString(pivots[i]) {
			return nil, fmt.Errorf("unknown pivot %q", p)
		}
		if strings.HasPrefix(pivots[i], "MEMBER_") && len(pivots) > 1 {
			return nil, errors.New("a MEMBER_ (demographic) pivot goes alone")
		}
	}
	gran := strings.ToUpper(cmp.Or(strings.TrimSpace(a.str("granularity")), "ALL"))
	if !slices.Contains([]string{"ALL", "DAILY", "MONTHLY", "YEARLY"}, gran) {
		return nil, errors.New("granularity is ALL, DAILY, MONTHLY or YEARLY")
	}
	to := time.Now().UTC()
	from := to.AddDate(0, 0, -30)
	if v := strings.TrimSpace(a.str("from")); v != "" {
		if from, err = liParseDay(v); err != nil {
			return nil, err
		}
	}
	if v := strings.TrimSpace(a.str("to")); v != "" {
		if to, err = liParseDay(v); err != nil {
			return nil, err
		}
	}
	if to.Before(from) {
		return nil, errors.New("to must not be before from")
	}
	metrics := a.strings("metrics")
	if len(metrics) == 0 {
		metrics = liDefaultMetrics
	}
	if len(metrics) > 18 {
		return nil, errors.New("at most 18 metrics")
	}
	for _, m := range metrics {
		if !liMetricRe.MatchString(m) {
			return nil, fmt.Errorf("unknown metric %q", m)
		}
	}
	// Facets: the account, or the campaigns, groups and ads given, which
	// must belong to it.
	facets := map[string][]string{}
	for _, f := range []struct{ arg, kind, param string }{{"campaigns", "sponsoredCampaign", "campaigns"}, {"campaignGroups", "sponsoredCampaignGroup", "campaignGroups"}, {"creatives", "sponsoredCreative", "creatives"}} {
		for _, v := range a.strings(f.arg) {
			id, err := liEntityID(v, f.kind, f.arg)
			if err != nil {
				return nil, err
			}
			facets[f.param] = append(facets[f.param], "urn:li:"+f.kind+":"+id)
		}
	}
	if err := s.ownedBy(ctx, acc, facets); err != nil {
		return nil, err
	}
	// One pivot is the analytics finder (the only one that takes the
	// demographic pivots), several the statistics finder.
	q := "?q=analytics&pivot=" + pivots[0]
	if len(pivots) > 1 {
		q = "?q=statistics&pivots=" + liList(pivots...)
	}
	q += "&dateRange=(start:" + liDate(from) + ",end:" + liDate(to) + ")&timeGranularity=" + gran
	if len(facets) == 0 {
		q += "&accounts=" + liURNList([]string{acc.urn()})
	}
	for _, k := range slices.Sorted(maps.Keys(facets)) {
		q += "&" + k + "=" + liURNList(facets[k])
	}
	q += "&fields=" + strings.Join(append([]string{"dateRange", "pivotValues"}, metrics...), ",")
	var out struct {
		Elements []map[string]any `json:"elements"`
	}
	if err := s.c.get(ctx, "/rest/adAnalytics"+q, liNeedReporting, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: fmt.Sprintf("No activity in %s from %s to %s (or no access to its reporting).", acc.Name, from.Format("2006-01-02"), to.Format("2006-01-02"))}, nil
	}
	names := s.pivotNames(ctx, acc, out.Elements)
	if gran == "ALL" {
		sort.SliceStable(out.Elements, func(i, j int) bool {
			return liFloat(out.Elements[i][metrics[0]]) > liFloat(out.Elements[j][metrics[0]])
		})
	}
	cols := append([]string{}, pivots...)
	for i := range cols {
		cols[i] = strings.ToLower(cols[i])
	}
	if gran != "ALL" {
		cols = append(cols, "period")
	}
	cols = append(cols, metrics...)
	totals := make([]float64, len(metrics))
	rows := make([][]any, 0, len(out.Elements))
	for i, e := range out.Elements {
		var row []any
		pv, _ := e["pivotValues"].([]any)
		for j := range pivots {
			v := ""
			if j < len(pv) {
				v, _ = pv[j].(string)
			}
			if n := names[v]; n != "" {
				v = n + " (" + liLastID(v) + ")"
			}
			row = append(row, v)
		}
		if gran != "ALL" {
			row = append(row, liRangeStart(e["dateRange"]))
		}
		for k, m := range metrics {
			f := liFloat(e[m])
			totals[k] += f
			row = append(row, liFmt(f))
		}
		if i < 500 {
			rows = append(rows, row)
		}
	}
	text := fmt.Sprintf("%s (%s), %s to %s, in %s:\n\n", acc.Name, acc.ID, from.Format("2006-01-02"), to.Format("2006-01-02"), acc.Currency)
	text += table(cols, rows, len(out.Elements) > 500)
	var t []string
	for k, m := range metrics {
		if m != "approximateMemberReach" {
			t = append(t, m+" "+liFmt(totals[k]))
		}
	}
	text += "\nTotals: " + strings.Join(t, " · ")
	return &Result{Text: clipOutput(text)}, nil
}

func liFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func liFmt(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return thousands(int(f))
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

func liRangeStart(v any) string {
	m, _ := v.(map[string]any)
	st, _ := m["start"].(map[string]any)
	if st == nil {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", int(liFloat(st["year"])), int(liFloat(st["month"])), int(liFloat(st["day"])))
}

// ownedBy checks, when the connector is limited to some ad accounts, that
// the campaigns, groups and ads given belong to the account.
func (s *liAdsSession) ownedBy(ctx context.Context, acc *liAdAccount, facets map[string][]string) error {
	if len(s.allow) == 0 {
		return nil
	}
	for param, urns := range facets {
		var path string
		switch param {
		case "campaigns":
			path = "/rest/adAccounts/" + acc.ID + "/adCampaigns?q=search&search=(id:(values:" + liURNList(urns) + "))&pageSize=1000"
		case "campaignGroups":
			path = "/rest/adAccounts/" + acc.ID + "/adCampaignGroups?q=search&search=(id:(values:" + liURNList(urns) + "))&pageSize=1000"
		case "creatives":
			path = "/rest/adAccounts/" + acc.ID + "/creatives?q=criteria&creatives=" + liURNList(urns) + "&pageSize=100"
		}
		var out struct {
			Elements []struct {
				ID any `json:"id"`
			} `json:"elements"`
		}
		if err := s.c.get(ctx, path, liNeedAdsRead, &out); err != nil {
			return err
		}
		found := map[string]bool{}
		for _, e := range out.Elements {
			found[liLastID(fmt.Sprint(e.ID))] = true
		}
		for _, u := range urns {
			if !found[liLastID(u)] {
				return fmt.Errorf("%s is not in the ad account %s", u, acc.ID)
			}
		}
	}
	return nil
}

// pivotNames names the pivot values of a report: campaigns and groups
// from the account, member demographics from the targeting entities, all
// in at most three calls.
func (s *liAdsSession) pivotNames(ctx context.Context, acc *liAdAccount, rows []map[string]any) map[string]string {
	names := map[string]string{}
	seen := map[string]bool{}
	var campaigns, groups bool
	var others []string
	for _, e := range rows {
		pv, _ := e["pivotValues"].([]any)
		for _, x := range pv {
			v, _ := x.(string)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			switch {
			case strings.HasPrefix(v, "urn:li:sponsoredCampaign:"):
				campaigns = true
			case strings.HasPrefix(v, "urn:li:sponsoredCampaignGroup:"):
				groups = true
			case strings.HasPrefix(v, "urn:li:organization:"), strings.HasPrefix(v, "urn:li:title:"), strings.HasPrefix(v, "urn:li:function:"),
				strings.HasPrefix(v, "urn:li:seniority:"), strings.HasPrefix(v, "urn:li:industry:"), strings.HasPrefix(v, "urn:li:geo:"),
				strings.HasPrefix(v, "urn:li:staffCountRange:"):
				if len(others) < 60 {
					others = append(others, v)
				}
			}
		}
	}
	list := func(kind string) {
		var out struct {
			Elements []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"elements"`
		}
		if s.c.get(ctx, "/rest/adAccounts/"+acc.ID+"/"+kind+"?q=search&search=("+liStatusSearch(nil, "ACTIVE", "PAUSED", "DRAFT", "ARCHIVED", "COMPLETED", "CANCELED")+")&pageSize=1000", liNeed{}, &out) == nil {
			prefix := "urn:li:sponsoredCampaign:"
			if kind == "adCampaignGroups" {
				prefix = "urn:li:sponsoredCampaignGroup:"
			}
			for _, e := range out.Elements {
				names[prefix+strconv.FormatInt(e.ID, 10)] = e.Name
			}
		}
	}
	if campaigns {
		list("adCampaigns")
	}
	if groups {
		list("adCampaignGroups")
	}
	if len(others) > 0 {
		var out struct {
			Elements []struct {
				URN  string `json:"urn"`
				Name string `json:"name"`
			} `json:"elements"`
		}
		if s.c.get(ctx, "/rest/adTargetingEntities?q=urns&urns="+liURNList(others)+"&locale=(language:en,country:US)", liNeed{}, &out) == nil {
			for _, e := range out.Elements {
				names[e.URN] = e.Name
			}
		}
	}
	return names
}

// ---- targeting ----

func (s *liAdsSession) facets(ctx context.Context) (*Result, error) {
	var out struct {
		Elements []struct {
			Name    string   `json:"facetName"`
			URN     string   `json:"adTargetingFacetUrn"`
			Finders []string `json:"availableEntityFinders"`
		} `json:"elements"`
	}
	if err := s.c.get(ctx, "/rest/adTargetingFacets", liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, f := range out.Elements {
		rows = append(rows, []any{f.Name, f.URN, strings.Join(f.Finders, ", ")})
	}
	return &Result{Text: clipOutput(table([]string{"facet", "urn", "lookup"}, rows, false) + "\nTYPEAHEAD: search it with targeting_entities query; AD_TARGETING_FACET: list all its values with targeting_entities.")}, nil
}

// liLocale reads en_US as a Rest.li locale record.
func liLocale(s string) (string, string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(cmp.Or(s, "en_US"), "-", "_"))
	lang, country, ok := strings.Cut(s, "_")
	if !ok || len(lang) != 2 || len(country) != 2 {
		return "", "", fmt.Errorf("locale %q: give language_COUNTRY, like en_US or fr_FR", s)
	}
	return strings.ToLower(lang), strings.ToUpper(country), nil
}

func (s *liAdsSession) entities(ctx context.Context, a args) (*Result, error) {
	lang, country, err := liLocale(a.str("locale"))
	if err != nil {
		return nil, err
	}
	locale := "(language:" + lang + ",country:" + country + ")"
	var path string
	if urns := a.strings("urns"); len(urns) > 0 {
		if len(urns) > 60 {
			return nil, errors.New("at most 60 URNs at once")
		}
		path = "/rest/adTargetingEntities?q=urns&urns=" + liURNList(urns) + "&locale=" + locale
	} else {
		facet := strings.TrimSpace(a.str("facet"))
		if facet == "" {
			return nil, errors.New("facet is required (targeting_facets lists them), or urns")
		}
		if !strings.HasPrefix(facet, "urn:") {
			facet = "urn:li:adTargetingFacet:" + facet
		}
		if query := strings.TrimSpace(a.str("query")); query != "" {
			path = "/rest/adTargetingEntities?q=typeahead&queryVersion=QUERY_USES_URNS&facet=" + liEsc(facet) + "&query=" + liEsc(query) + "&locale=" + locale
		} else {
			path = "/rest/adTargetingEntities?q=adTargetingFacet&queryVersion=QUERY_USES_URNS&facet=" + liEsc(facet) + "&locale=" + locale
		}
	}
	var out struct {
		Elements []struct {
			URN   string `json:"urn"`
			Name  string `json:"name"`
			Facet string `json:"facetUrn"`
		} `json:"elements"`
	}
	if err := s.c.get(ctx, path, liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No match."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for i, e := range out.Elements {
		if i == 300 {
			break
		}
		rows = append(rows, []any{e.Name, e.URN, e.Facet})
	}
	return &Result{Text: clipOutput(table([]string{"name", "urn", "facet"}, rows, len(out.Elements) > 300))}, nil
}

// liTargetingCriteria reads a targeting argument: LinkedIn's
// targetingCriteria as is, or the short form of facets to values.
func liTargetingCriteria(raw json.RawMessage) (map[string]any, error) {
	var in map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil || len(in) == 0 {
		return nil, errors.New("targeting must be an object: {\"locations\":[\"urn:li:geo:…\"],…} or LinkedIn's targetingCriteria")
	}
	if _, ok := in["include"]; ok {
		return in, nil
	}
	facetURN := func(k string) string {
		if strings.HasPrefix(k, "urn:") {
			return k
		}
		return "urn:li:adTargetingFacet:" + k
	}
	values := func(v any) ([]any, error) {
		switch x := v.(type) {
		case []any:
			return x, nil
		case string:
			return []any{x}, nil
		}
		return nil, errors.New("targeting: each facet takes a list of URNs")
	}
	var and []any
	for _, k := range slices.Sorted(maps.Keys(in)) {
		if k == "exclude" {
			continue
		}
		vs, err := values(in[k])
		if err != nil {
			return nil, err
		}
		and = append(and, map[string]any{"or": map[string]any{facetURN(k): vs}})
	}
	if len(and) == 0 {
		return nil, errors.New("targeting: include at least one facet (locations, for one)")
	}
	out := map[string]any{"include": map[string]any{"and": and}}
	if ex, ok := in["exclude"].(map[string]any); ok && len(ex) > 0 {
		or := map[string]any{}
		for k, v := range ex {
			vs, err := values(v)
			if err != nil {
				return nil, err
			}
			or[facetURN(k)] = vs
		}
		out["exclude"] = map[string]any{"or": or}
	}
	return out, nil
}

// liRestli writes a JSON value as a Rest.li 2.0 query value: objects as
// (key:value,…), arrays as List(…), strings and keys encoded.
func liRestli(v any) string {
	switch x := v.(type) {
	case map[string]any:
		parts := make([]string, 0, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			parts = append(parts, liEsc(k)+":"+liRestli(x[k]))
		}
		return "(" + strings.Join(parts, ",") + ")"
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, liRestli(e))
		}
		return liList(parts...)
	case string:
		return liEsc(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func (s *liAdsSession) audienceCount(ctx context.Context, a args) (*Result, error) {
	tc, err := liTargetingCriteria(a["targeting"])
	if err != nil {
		return nil, err
	}
	var out struct {
		Elements []struct {
			Total  int64 `json:"total"`
			Active int64 `json:"active"`
		} `json:"elements"`
	}
	if err := s.c.get(ctx, "/rest/audienceCounts?q=targetingCriteriaV2&targetingCriteria="+liRestli(tc), liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 || out.Elements[0].Total == 0 {
		return &Result{Text: "The audience is under 300 members (LinkedIn's minimum to run a campaign): widen the targeting."}, nil
	}
	return &Result{Text: fmt.Sprintf("About %s members (LinkedIn's rounded estimate).", thousands(int(out.Elements[0].Total)))}, nil
}

func (s *liAdsSession) budgetPricing(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	tc, err := liTargetingCriteria(a["targeting"])
	if err != nil {
		return nil, err
	}
	ct := strings.ToUpper(strings.TrimSpace(a.str("campaignType")))
	bt := strings.ToUpper(strings.TrimSpace(a.str("bidType")))
	if !liUpperRe.MatchString(ct) || !liUpperRe.MatchString(bt) {
		return nil, errors.New("campaignType and bidType are required")
	}
	q := "?q=criteriaV2&account=" + liEsc(acc.urn()) + "&campaignType=" + ct + "&bidType=" + bt + "&matchType=EXACT&targetingCriteria=" + liRestli(tc)
	if v := strings.ToUpper(strings.TrimSpace(a.str("objective"))); liUpperRe.MatchString(v) {
		q += "&objectiveType=" + v
	}
	if v := strings.ToUpper(strings.TrimSpace(a.str("optimizationTarget"))); liUpperRe.MatchString(v) {
		q += "&optimizationTargetType=" + v
	}
	if m, _, ok, err := liMoney(a, "dailyBudget", acc.Currency); err != nil {
		return nil, err
	} else if ok {
		q += "&dailyBudget=" + liRestli(m)
	}
	var out struct {
		Elements []map[string]any `json:"elements"`
	}
	if err := s.c.get(ctx, "/rest/adBudgetPricing"+q, liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "LinkedIn gave no guidance for this setup."}, nil
	}
	b, _ := json.Marshal(out.Elements[0])
	return &Result{Text: "In " + acc.Currency + ":\n" + pretty(b)}, nil
}

// ---- lead gen ----

type liLeadForm struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	VersionID int64  `json:"versionId"`
	Created   int64  `json:"created"`
	Content   struct {
		Questions []struct {
			QuestionID int64          `json:"questionId"`
			Name       string         `json:"name"`
			Question   map[string]any `json:"question"`
		} `json:"questions"`
	} `json:"content"`
}

func (f *liLeadForm) question(id int64) string {
	for _, q := range f.Content.Questions {
		if q.QuestionID == id {
			return cmp.Or(liLocalized(q.Question), q.Name)
		}
	}
	return strconv.FormatInt(id, 10)
}

func (s *liAdsSession) listLeadForms(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	var out struct {
		Elements []liLeadForm `json:"elements"`
	}
	path := "/rest/leadForms" + liQuery("q", "owner", "owner", "(sponsoredAccount:"+liEsc(acc.urn())+")", "count", strconv.Itoa(a.integer("count", 25, 1, 100)), "start", strconv.Itoa(a.integer("start", 0, 0, 100000)))
	if err := s.c.get(ctx, path, liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No lead form in this ad account."}, nil
	}
	rows := make([][]any, 0, len(out.Elements))
	for _, f := range out.Elements {
		var qs []string
		for _, q := range f.Content.Questions {
			qs = append(qs, cmp.Or(liLocalized(q.Question), q.Name))
		}
		rows = append(rows, []any{f.ID, f.Name, f.State, f.VersionID, strings.Join(qs, "; ")})
	}
	return &Result{Text: clipOutput(table([]string{"id", "name", "state", "version", "questions"}, rows, false))}, nil
}

func (s *liAdsSession) listLeads(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedLeads); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	count, start := a.integer("count", 25, 1, 100), a.integer("start", 0, 0, 100000)
	q := "?q=owner&owner=(sponsoredAccount:" + liEsc(acc.urn()) + ")&leadType=(leadType:SPONSORED)&limitedToTestLeads=" + strconv.FormatBool(a.boolean("testLeads")) + "&count=" + strconv.Itoa(count) + "&start=" + strconv.Itoa(start)
	var form *liLeadForm
	if f := strings.TrimSpace(a.str("form")); f != "" {
		id := strings.TrimPrefix(f, "urn:li:leadGenForm:")
		if !liDigits.MatchString(id) {
			return nil, errors.New("form: give the lead form's id (list_lead_forms)")
		}
		form = &liLeadForm{}
		if err := s.c.get(ctx, "/rest/leadForms/"+id, liNeedLeads, form); err != nil {
			return nil, err
		}
		q += "&versionedLeadGenFormUrn=" + liEsc(fmt.Sprintf("urn:li:versionedLeadGenForm:(urn:li:leadGenForm:%s,%d)", id, form.VersionID))
	}
	if strings.TrimSpace(a.str("from")) != "" {
		from, to, err := liSpan(a)
		if err != nil {
			return nil, err
		}
		q += fmt.Sprintf("&submittedAtTimeRange=(start:%d,end:%d)", from.UnixMilli(), to.UnixMilli())
	}
	var out struct {
		Elements []struct {
			ID          string `json:"id"`
			SubmittedAt int64  `json:"submittedAt"`
			TestLead    bool   `json:"testLead"`
			Form        string `json:"versionedLeadGenFormUrn"`
			Metadata    struct {
				Sponsored struct {
					Campaign string `json:"campaign"`
				} `json:"sponsoredLeadMetadata"`
			} `json:"leadMetadata"`
			Response struct {
				Answers []struct {
					QuestionID int64          `json:"questionId"`
					Details    map[string]any `json:"answerDetails"`
				} `json:"answers"`
			} `json:"formResponse"`
		} `json:"elements"`
		Paging struct {
			Total int `json:"total"`
		} `json:"paging"`
	}
	if err := s.c.get(ctx, "/rest/leadFormResponses"+q, liNeedLeads, &out); err != nil {
		return nil, err
	}
	if len(out.Elements) == 0 {
		return &Result{Text: "No leads."}, nil
	}
	var b strings.Builder
	for _, l := range out.Elements {
		fmt.Fprintf(&b, "Lead %s — %s, campaign %s, form %s", l.ID, liTime(l.SubmittedAt), liLastID(l.Metadata.Sponsored.Campaign), l.Form)
		if l.TestLead {
			b.WriteString(" (test)")
		}
		b.WriteByte('\n')
		for _, ans := range l.Response.Answers {
			q := strconv.FormatInt(ans.QuestionID, 10)
			if form != nil {
				q = form.question(ans.QuestionID)
			}
			fmt.Fprintf(&b, "- %s: %s\n", q, liAnswer(ans.Details))
		}
	}
	if out.Paging.Total > start+len(out.Elements) {
		fmt.Fprintf(&b, "\n%d leads in all; next page: start=%d", out.Paging.Total, start+count)
	}
	return &Result{Text: clipOutput(strings.TrimSpace(b.String()))}, nil
}

// liAnswer reads a lead's answer, text or choices.
func liAnswer(d map[string]any) string {
	if t, ok := d["textQuestionAnswer"].(map[string]any); ok {
		s, _ := t["answer"].(string)
		return s
	}
	if m, ok := d["multipleChoiceAnswer"].(map[string]any); ok {
		if opts, ok := m["options"].([]any); ok {
			var out []string
			for _, o := range opts {
				out = append(out, fmt.Sprint(o))
			}
			return "choice " + strings.Join(out, ", ")
		}
	}
	b, _ := json.Marshal(d)
	return string(b)
}

// ---- writes ----

// liWhen reads a start or end date as epoch milliseconds.
func liWhen(raw string) (int64, error) {
	t, _, err := when(raw)
	if err != nil {
		return 0, err
	}
	return t.UnixMilli(), nil
}

func (s *liAdsSession) createGroup(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedAdsWrite); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(a.str("name"))
	if name == "" {
		return nil, errors.New("name is required")
	}
	sched := map[string]any{"start": time.Now().UnixMilli()}
	if v := a.str("start"); v != "" {
		ms, err := liWhen(v)
		if err != nil {
			return nil, err
		}
		sched["start"] = ms
	}
	if v := a.str("end"); v != "" {
		ms, err := liWhen(v)
		if err != nil {
			return nil, err
		}
		sched["end"] = ms
	}
	body := map[string]any{"account": acc.urn(), "name": name, "status": "DRAFT", "runSchedule": sched}
	if m, _, ok, err := liMoney(a, "totalBudget", acc.Currency); err != nil {
		return nil, err
	} else if ok {
		if _, has := sched["end"]; !has {
			return nil, errors.New("a total budget needs an end date")
		}
		body["totalBudget"] = m
	}
	if v := strings.ToUpper(strings.TrimSpace(a.str("objective"))); v != "" {
		body["objectiveType"] = v
	}
	if raw, ok := a["budgetOptimization"]; ok && len(raw) > 0 && string(raw) != "null" {
		var bo map[string]any
		if json.Unmarshal(raw, &bo) != nil {
			return nil, errors.New("budgetOptimization must be an object")
		}
		if err := liAdsSpendGuard(bo); err != nil {
			return nil, err
		}
		body["budgetOptimization"] = bo
	}
	r, err := s.c.write(ctx, http.MethodPost, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups", body, "", liNeedAdsWrite)
	if err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Campaign group created in DRAFT: %s (%s). Nothing runs until activate_campaign_group.", liLastID(r.id()), name)}, nil
}

func (s *liAdsSession) createCampaign(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedAdsWrite); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	gid, err := liEntityID(a.str("campaignGroup"), "sponsoredCampaignGroup", "campaignGroup")
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(a.str("name"))
	if name == "" {
		return nil, errors.New("name is required")
	}
	tc, err := liTargetingCriteria(a["targeting"])
	if err != nil {
		return nil, err
	}
	lang, country, err := liLocale(a.str("locale"))
	if err != nil {
		return nil, err
	}
	costType := strings.ToUpper(strings.TrimSpace(a.str("costType")))
	if !slices.Contains([]string{"CPM", "CPC", "CPV"}, costType) {
		return nil, errors.New("costType must be CPM, CPC or CPV")
	}
	typ := strings.ToUpper(cmp.Or(strings.TrimSpace(a.str("type")), "SPONSORED_UPDATES"))
	political := strings.ToUpper(cmp.Or(strings.TrimSpace(a.str("politicalIntent")), "NOT_DECLARED"))
	if !slices.Contains([]string{"NOT_POLITICAL", "POLITICAL", "NOT_DECLARED"}, political) {
		return nil, errors.New("politicalIntent must be NOT_POLITICAL, POLITICAL or NOT_DECLARED")
	}
	sched := map[string]any{"start": time.Now().UnixMilli()}
	for _, k := range []string{"start", "end"} {
		if v := a.str(k); v != "" {
			ms, err := liWhen(v)
			if err != nil {
				return nil, err
			}
			sched[k] = ms
		}
	}
	body := map[string]any{
		"account": acc.urn(), "campaignGroup": "urn:li:sponsoredCampaignGroup:" + gid, "name": name, "type": typ,
		"costType": costType, "targetingCriteria": tc, "locale": map[string]any{"language": lang, "country": country},
		"offsiteDeliveryEnabled": a.boolean("offsiteDeliveryEnabled"), "audienceExpansionEnabled": a.boolean("audienceExpansionEnabled"),
		"politicalIntent": political, "runSchedule": sched, "status": "DRAFT",
	}
	unit, _, ok, err := liMoney(a, "unitCost", acc.Currency)
	if err != nil {
		return nil, err
	}
	if !ok {
		unit = map[string]any{"amount": "0.00", "currencyCode": acc.Currency}
	}
	body["unitCost"] = unit
	daily, dv, hasDaily, err := liMoney(a, "dailyBudget", acc.Currency)
	if err != nil {
		return nil, err
	}
	total, _, hasTotal, err := liMoney(a, "totalBudget", acc.Currency)
	if err != nil {
		return nil, err
	}
	if !hasDaily && !hasTotal {
		return nil, errors.New("dailyBudget or totalBudget is required")
	}
	if hasDaily {
		if err := s.capped(dv, acc.Currency); err != nil {
			return nil, err
		}
		body["dailyBudget"] = daily
	}
	if hasTotal {
		body["totalBudget"] = total
	}
	for arg, field := range map[string]string{"objective": "objectiveType", "optimizationTarget": "optimizationTargetType", "format": "format"} {
		if v := strings.ToUpper(strings.TrimSpace(a.str(arg))); v != "" {
			body[field] = v
		}
	}
	entity := strings.TrimSpace(a.str("associatedEntity"))
	if entity == "" && strings.HasPrefix(acc.Reference, "urn:li:organization:") {
		entity = acc.Reference
	}
	if entity != "" {
		if id, ok := liOrgID(entity); ok {
			entity = "urn:li:organization:" + id
		}
		body["associatedEntity"] = entity
	}
	r, err := s.c.write(ctx, http.MethodPost, "/rest/adAccounts/"+acc.ID+"/adCampaigns", body, "", liNeedAdsWrite)
	if err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Campaign created in DRAFT: %s (%s), budget %s. Nothing runs or spends until activate_campaign, which takes the daily budget the user states.", liLastID(r.id()), name, liBudgets(daily, total))}, nil
}

func liBudgets(daily, total map[string]any) string {
	var parts []string
	if daily != nil {
		parts = append(parts, fmt.Sprintf("%s %s a day", daily["amount"], daily["currencyCode"]))
	}
	if total != nil {
		parts = append(parts, fmt.Sprintf("%s %s in total", total["amount"], total["currencyCode"]))
	}
	return strings.Join(parts, ", ")
}

func (s *liAdsSession) createCreative(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedAdsWrite); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	cid, err := liEntityID(a.str("campaign"), "sponsoredCampaign", "campaign")
	if err != nil {
		return nil, err
	}
	campaign := "urn:li:sponsoredCampaign:" + cid
	name := strings.TrimSpace(a.str("name"))
	_, hasInline := a["inline"]
	post := strings.TrimSpace(a.str("post"))
	switch {
	case post != "" && hasInline:
		return nil, errors.New("give post or inline, not both")
	case post != "":
		urn, err := liPostURN(post)
		if err != nil {
			return nil, err
		}
		body := map[string]any{"content": map[string]any{"reference": urn}, "campaign": campaign, "intendedStatus": "DRAFT"}
		if name != "" {
			body["name"] = name
		}
		r, err := s.c.write(ctx, http.MethodPost, "/rest/adAccounts/"+acc.ID+"/creatives", body, "", liNeedAdsWrite)
		if err != nil {
			return nil, err
		}
		return &Result{Text: fmt.Sprintf("Ad created in DRAFT from %s: %s. It runs only after activate_creative, in an active campaign.", urn, cmp.Or(r.id(), "(LinkedIn gave no id)"))}, nil
	case !hasInline:
		return nil, errors.New("give post (an existing post of the Page) or inline (a new ad-only post)")
	}
	var in struct {
		Page         string `json:"page"`
		Text         string `json:"text"`
		LandingPage  string `json:"landingPage"`
		CallToAction string `json:"callToAction"`
		Link         *struct {
			URL          string `json:"url"`
			Title        string `json:"title"`
			Description  string `json:"description"`
			ThumbnailURL string `json:"thumbnailUrl"`
		} `json:"link"`
		Image *struct {
			URL     string `json:"url"`
			AltText string `json:"altText"`
		} `json:"image"`
		Video *struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"video"`
	}
	if json.Unmarshal(a["inline"], &in) != nil {
		return nil, errors.New("inline must be an object with page and text")
	}
	org, ok := liOrgID(in.Page)
	if !ok {
		return nil, errors.New("inline.page: give the Page's id or URN")
	}
	author := "urn:li:organization:" + org
	if strings.TrimSpace(in.Text) == "" {
		return nil, errors.New("inline.text is required")
	}
	n := 0
	for _, x := range []bool{in.Link != nil, in.Image != nil, in.Video != nil} {
		if x {
			n++
		}
	}
	if n > 1 {
		return nil, errors.New("inline: one of link, image or video")
	}
	p := map[string]any{
		"adContext": map[string]any{"dscAdAccount": acc.urn(), "dscStatus": "ACTIVE"},
		"author":    author, "commentary": liLittle(in.Text), "visibility": "PUBLIC", "lifecycleState": "PUBLISHED", "isReshareDisabledByAuthor": false,
	}
	if in.LandingPage != "" {
		p["contentLandingPage"] = in.LandingPage
	}
	if in.CallToAction != "" {
		p["contentCallToActionLabel"] = strings.ToUpper(in.CallToAction)
	}
	switch {
	case in.Link != nil:
		l := in.Link
		if l.Title == "" || l.ThumbnailURL == "" || l.Description == "" {
			t, d, img := s.c.preview(ctx, l.URL)
			l.Title, l.Description, l.ThumbnailURL = cmp.Or(l.Title, t), cmp.Or(l.Description, d), cmp.Or(l.ThumbnailURL, img)
		}
		article := map[string]any{"source": l.URL, "title": cutBytes(cmp.Or(l.Title, l.URL), 390)}
		if l.Description != "" {
			article["description"] = cutBytes(l.Description, 4000)
		}
		if l.ThumbnailURL != "" {
			if urn, err := s.c.uploadFile(ctx, "images", author, l.ThumbnailURL, liMaxImage); err == nil {
				article["thumbnail"] = urn
			}
		}
		p["content"] = map[string]any{"article": article}
	case in.Image != nil:
		urn, err := s.c.uploadFile(ctx, "images", author, in.Image.URL, liMaxImage)
		if err != nil {
			return nil, fmt.Errorf("image: %w", err)
		}
		media := map[string]any{"id": urn}
		if in.Image.AltText != "" {
			media["altText"] = in.Image.AltText
		}
		p["content"] = map[string]any{"media": media}
	case in.Video != nil:
		urn, err := s.c.uploadVideo(ctx, author, in.Video.URL)
		if err != nil {
			return nil, fmt.Errorf("video: %w", err)
		}
		if st := s.c.mediaStatus(ctx, urn, liMediaWait); st == "PROCESSING" || st == "WAITING_UPLOAD" {
			return &Result{Text: fmt.Sprintf("The video is uploaded (%s) and LinkedIn is still processing it; no ad was created. In a minute, use api_request or create the ad from a post that uses this video.", urn)}, nil
		}
		p["content"] = map[string]any{"media": map[string]any{"id": urn, "title": cmp.Or(in.Video.Title, name)}}
	}
	creative := map[string]any{"inlineContent": map[string]any{"post": p}, "campaign": campaign, "intendedStatus": "DRAFT"}
	if name != "" {
		creative["name"] = name
	}
	r, err := s.c.write(ctx, http.MethodPost, "/rest/adAccounts/"+acc.ID+"/creatives?action=createInline", map[string]any{"creative": creative}, "", liNeedAdsWrite)
	if err != nil {
		return nil, err
	}
	id := r.id()
	if id == "" {
		var out struct {
			Value struct {
				Creative string `json:"creative"`
			} `json:"value"`
		}
		_ = json.Unmarshal(r.data, &out)
		id = out.Value.Creative
	}
	return &Result{Text: fmt.Sprintf("Ad created in DRAFT with a new ad-only post of %s: %s. It runs only after activate_creative, in an active campaign.", author, cmp.Or(id, "(LinkedIn gave no id)"))}, nil
}

// patch sends a partial update.
func (s *liAdsSession) patch(ctx context.Context, path string, set map[string]any) error {
	_, err := s.c.write(ctx, http.MethodPost, path, map[string]any{"patch": map[string]any{"$set": set}}, "PARTIAL_UPDATE", liNeedAdsWrite)
	return err
}

func (s *liAdsSession) updateGroup(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaignGroup"), "sponsoredCampaignGroup", "campaignGroup")
	if err != nil {
		return nil, err
	}
	set := map[string]any{}
	if v := strings.TrimSpace(a.str("name")); v != "" {
		set["name"] = v
	}
	if a.str("start") != "" || a.str("end") != "" {
		g, err := s.getGroup(ctx, acc, id)
		if err != nil {
			return nil, err
		}
		sched := map[string]any{}
		if g.RunSchedule != nil {
			sched["start"] = g.RunSchedule.Start
			if g.RunSchedule.End > 0 {
				sched["end"] = g.RunSchedule.End
			}
		}
		for _, k := range []string{"start", "end"} {
			if v := a.str(k); v != "" {
				ms, err := liWhen(v)
				if err != nil {
					return nil, err
				}
				sched[k] = ms
			}
		}
		set["runSchedule"] = sched
	}
	if len(set) == 0 {
		return nil, errors.New("nothing to change: give name, start or end")
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups/"+id, set); err != nil {
		return nil, err
	}
	return &Result{Text: "Campaign group " + id + " updated: " + strings.Join(slices.Sorted(maps.Keys(set)), ", ") + "."}, nil
}

func (s *liAdsSession) updateCampaign(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaign"), "sponsoredCampaign", "campaign")
	if err != nil {
		return nil, err
	}
	set := map[string]any{}
	if v := strings.TrimSpace(a.str("name")); v != "" {
		set["name"] = v
	}
	if raw, ok := a["targeting"]; ok && len(raw) > 0 && string(raw) != "null" {
		tc, err := liTargetingCriteria(raw)
		if err != nil {
			return nil, err
		}
		set["targetingCriteria"] = tc
	}
	if v := a.str("locale"); v != "" {
		lang, country, err := liLocale(v)
		if err != nil {
			return nil, err
		}
		set["locale"] = map[string]any{"language": lang, "country": country}
	}
	for _, k := range []string{"offsiteDeliveryEnabled", "audienceExpansionEnabled"} {
		if _, ok := a[k]; ok {
			set[k] = a.boolean(k)
		}
	}
	if v := strings.ToUpper(strings.TrimSpace(a.str("creativeSelection"))); v != "" {
		set["creativeSelection"] = v
	}
	if v := strings.ToUpper(strings.TrimSpace(a.str("politicalIntent"))); v != "" {
		set["politicalIntent"] = v
	}
	if a.str("start") != "" || a.str("end") != "" {
		c, err := s.getCampaign(ctx, acc, id)
		if err != nil {
			return nil, err
		}
		sched := map[string]any{}
		if c.RunSchedule != nil {
			sched["start"] = c.RunSchedule.Start
			if c.RunSchedule.End > 0 {
				sched["end"] = c.RunSchedule.End
			}
		}
		for _, k := range []string{"start", "end"} {
			if v := a.str(k); v != "" {
				ms, err := liWhen(v)
				if err != nil {
					return nil, err
				}
				sched[k] = ms
			}
		}
		set["runSchedule"] = sched
	}
	if len(set) == 0 {
		return nil, errors.New("nothing to change")
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns/"+id, set); err != nil {
		return nil, err
	}
	return &Result{Text: "Campaign " + id + " updated: " + strings.Join(slices.Sorted(maps.Keys(set)), ", ") + "."}, nil
}

func (s *liAdsSession) updateCreative(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	urn, err := liCreativeURN(a.str("creative"))
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(a.str("name"))
	if name == "" {
		return nil, errors.New("name is required")
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/creatives/"+liEsc(urn), map[string]any{"name": name}); err != nil {
		return nil, err
	}
	return &Result{Text: "Ad " + urn + " renamed."}, nil
}

func (s *liAdsSession) updateBudget(ctx context.Context, a args) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	daily, dv, hasDaily, err := liMoney(a, "dailyBudget", acc.Currency)
	if err != nil {
		return nil, err
	}
	total, _, hasTotal, err := liMoney(a, "totalBudget", acc.Currency)
	if err != nil {
		return nil, err
	}
	unit, _, hasUnit, err := liMoney(a, "unitCost", acc.Currency)
	if err != nil {
		return nil, err
	}
	if !hasDaily && !hasTotal && !hasUnit {
		return nil, errors.New("give dailyBudget, totalBudget or unitCost: the amounts the user stated")
	}
	if hasDaily {
		if dv == 0 {
			return nil, errors.New("dailyBudget must be above 0")
		}
		if err := s.capped(dv, acc.Currency); err != nil {
			return nil, err
		}
	}
	set := map[string]any{}
	camp, group := strings.TrimSpace(a.str("campaign")), strings.TrimSpace(a.str("campaignGroup"))
	switch {
	case camp != "" && group != "":
		return nil, errors.New("give campaign or campaignGroup, not both")
	case camp != "":
		id, err := liEntityID(camp, "sponsoredCampaign", "campaign")
		if err != nil {
			return nil, err
		}
		c, err := s.getCampaign(ctx, acc, id)
		if err != nil {
			return nil, err
		}
		var changes []string
		if hasDaily {
			set["dailyBudget"] = daily
			changes = append(changes, fmt.Sprintf("daily budget %s → %s", c.DailyBudget, liAmountOf(daily)))
		}
		if hasTotal {
			set["totalBudget"] = total
			changes = append(changes, fmt.Sprintf("total budget %s → %s", c.TotalBudget, liAmountOf(total)))
		}
		if hasUnit {
			set["unitCost"] = unit
			changes = append(changes, fmt.Sprintf("bid (%s) %s → %s", c.CostType, c.UnitCost, liAmountOf(unit)))
		}
		if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns/"+id, set); err != nil {
			return nil, err
		}
		return &Result{Text: fmt.Sprintf("Campaign %s (%s, %s): %s.", id, c.Name, c.Status, strings.Join(changes, "; "))}, nil
	case group != "":
		id, err := liEntityID(group, "sponsoredCampaignGroup", "campaignGroup")
		if err != nil {
			return nil, err
		}
		if hasUnit {
			return nil, errors.New("a bid (unitCost) belongs to a campaign, not a campaign group")
		}
		g, err := s.getGroup(ctx, acc, id)
		if err != nil {
			return nil, err
		}
		var changes []string
		if hasDaily {
			if g.BudgetOptimization == nil || g.BudgetOptimization.Strategy != "DYNAMIC" {
				return nil, errors.New("this campaign group has no daily budget of its own (LinkedIn allows one only with dynamic budget optimization): change its campaigns' daily budgets instead")
			}
			set["dailyBudget"] = daily
			changes = append(changes, fmt.Sprintf("daily budget %s → %s", g.DailyBudget, liAmountOf(daily)))
		}
		if hasTotal {
			if g.RunSchedule == nil || g.RunSchedule.End == 0 {
				return nil, errors.New("a total budget needs an end date on the campaign group (update_campaign_group)")
			}
			set["totalBudget"] = total
			changes = append(changes, fmt.Sprintf("total budget %s → %s", g.TotalBudget, liAmountOf(total)))
		}
		if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups/"+id, set); err != nil {
			return nil, err
		}
		return &Result{Text: fmt.Sprintf("Campaign group %s (%s, %s): %s.", id, g.Name, g.Status, strings.Join(changes, "; "))}, nil
	}
	return nil, errors.New("campaign or campaignGroup is required")
}

func liAmountOf(m map[string]any) string {
	return fmt.Sprintf("%s %s", m["amount"], m["currencyCode"])
}

// stated reads the daily budget an activation must carry: required, above
// zero, within the cap.
func (s *liAdsSession) stated(a args, acc *liAdAccount) (map[string]any, float64, error) {
	m, v, ok, err := liMoney(a, "dailyBudget", acc.Currency)
	if err != nil {
		return nil, 0, err
	}
	if !ok || v <= 0 {
		return nil, 0, fmt.Errorf("dailyBudget is required: the daily budget the user stated for it, in %s. Nothing was activated", acc.Currency)
	}
	if err := s.capped(v, acc.Currency); err != nil {
		return nil, 0, err
	}
	return m, v, nil
}

func (s *liAdsSession) activateCampaign(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedAdsWrite); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaign"), "sponsoredCampaign", "campaign")
	if err != nil {
		return nil, err
	}
	daily, _, err := s.stated(a, acc)
	if err != nil {
		return nil, err
	}
	c, err := s.getCampaign(ctx, acc, id)
	if err != nil {
		return nil, err
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns/"+id, map[string]any{"status": "ACTIVE", "dailyBudget": daily}); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Campaign %s (%s) activated: status %s → ACTIVE, daily budget %s → %s.", id, c.Name, c.Status, c.DailyBudget, liAmountOf(daily))
	if c.TotalBudget != nil && c.TotalBudget.Amount != "" {
		fmt.Fprintf(&b, " Its total budget stays %s.", c.TotalBudget)
	}
	if gid := liLastID(c.CampaignGroup); gid != "" {
		if g, err := s.getGroup(ctx, acc, gid); err == nil && g.Status != "ACTIVE" {
			fmt.Fprintf(&b, "\nIts campaign group %s (%s) is %s: the campaign serves only once the group is active (activate_campaign_group, when the user asks).", gid, g.Name, g.Status)
		}
	}
	var ads struct {
		Elements []liCreative `json:"elements"`
	}
	r, err := s.c.send(ctx, http.MethodGet, "/rest/adAccounts/"+acc.ID+"/creatives?q=criteria&campaigns="+liURNList([]string{"urn:li:sponsoredCampaign:" + id})+"&pageSize=100", nil, "FINDER")
	if err == nil && r.status < 300 && json.Unmarshal(r.data, &ads) == nil {
		active := 0
		for _, ad := range ads.Elements {
			if ad.IntendedStatus == "ACTIVE" {
				active++
			}
		}
		switch {
		case len(ads.Elements) == 0:
			b.WriteString("\nThe campaign has no ad yet: create one with create_creative.")
		case active == 0:
			fmt.Fprintf(&b, "\nNone of its %d ads is active: the campaign serves once one is (activate_creative, when the user asks).", len(ads.Elements))
		}
	}
	return &Result{Text: b.String()}, nil
}

func (s *liAdsSession) activateGroup(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedAdsWrite); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaignGroup"), "sponsoredCampaignGroup", "campaignGroup")
	if err != nil {
		return nil, err
	}
	daily, dv, err := s.stated(a, acc)
	if err != nil {
		return nil, err
	}
	g, err := s.getGroup(ctx, acc, id)
	if err != nil {
		return nil, err
	}
	if g.BudgetOptimization != nil && g.BudgetOptimization.Strategy == "DYNAMIC" {
		if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups/"+id, map[string]any{"status": "ACTIVE", "dailyBudget": daily}); err != nil {
			return nil, err
		}
		return &Result{Text: fmt.Sprintf("Campaign group %s (%s) activated: status %s → ACTIVE, daily budget %s → %s (LinkedIn spreads it across the group's active campaigns).", id, g.Name, g.Status, g.DailyBudget, liAmountOf(daily))}, nil
	}
	// Without a group budget, what the group may spend a day is the sum of
	// its active campaigns' daily budgets: it must fit the stated amount.
	var out struct {
		Elements []liCampaign `json:"elements"`
	}
	search := "campaignGroup:(values:" + liList(liEsc("urn:li:sponsoredCampaignGroup:"+id)) + ")," + liStatusSearch(nil, "ACTIVE")
	if err := s.c.get(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns?q=search&search=("+search+")&pageSize=1000", liNeedAdsRead, &out); err != nil {
		return nil, err
	}
	sum := 0.0
	var parts, unbounded []string
	for _, c := range out.Elements {
		if c.DailyBudget == nil || c.DailyBudget.Amount == "" {
			unbounded = append(unbounded, fmt.Sprintf("%d (%s)", c.ID, c.Name))
			continue
		}
		sum += c.DailyBudget.value()
		parts = append(parts, fmt.Sprintf("%d (%s) %s", c.ID, c.Name, c.DailyBudget))
	}
	if len(unbounded) > 0 {
		return nil, fmt.Errorf("nothing was activated: the active campaigns %s have no daily budget, so the group's daily spend would not be bounded by %s; give them one with update_budget first, or pause them", strings.Join(unbounded, ", "), liAmountOf(daily))
	}
	if sum > dv+0.005 {
		return nil, fmt.Errorf("nothing was activated: the group's active campaigns may spend %.2f %s a day (%s), above the %s stated; lower their daily budgets with update_budget or pause some, or confirm a higher amount with the user", sum, acc.Currency, strings.Join(parts, ", "), liAmountOf(daily))
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups/"+id, map[string]any{"status": "ACTIVE"}); err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("Campaign group %s (%s) activated: status %s → ACTIVE. Its active campaigns may spend %.2f %s a day in all, within the %s stated", id, g.Name, g.Status, sum, acc.Currency, liAmountOf(daily))
	if len(parts) > 0 {
		msg += ": " + strings.Join(parts, ", ")
	}
	if len(out.Elements) == 0 {
		msg += "; none of its campaigns is active yet (activate_campaign, when the user asks)"
	}
	return &Result{Text: msg + "."}, nil
}

func (s *liAdsSession) activateCreative(ctx context.Context, a args) (*Result, error) {
	if r := s.c.lacks(liNeedAdsWrite); r != nil {
		return r, nil
	}
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	urn, err := liCreativeURN(a.str("creative"))
	if err != nil {
		return nil, err
	}
	var cr liCreative
	if err := s.c.get(ctx, "/rest/adAccounts/"+acc.ID+"/creatives/"+liEsc(urn), liNeedAdsRead, &cr); err != nil {
		return nil, err
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/creatives/"+liEsc(urn), map[string]any{"intendedStatus": "ACTIVE"}); err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("Ad %s activated: %s → ACTIVE (LinkedIn reviews it before it serves).", urn, cr.IntendedStatus)
	if cid := liLastID(cr.Campaign); cid != "" {
		if c, err := s.getCampaign(ctx, acc, cid); err == nil {
			msg += fmt.Sprintf(" Its campaign %s (%s) is %s with a daily budget of %s.", cid, c.Name, c.Status, c.DailyBudget)
		}
	}
	return &Result{Text: msg}, nil
}

func (s *liAdsSession) setCampaignStatus(ctx context.Context, a args, status string) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaign"), "sponsoredCampaign", "campaign")
	if err != nil {
		return nil, err
	}
	c, err := s.getCampaign(ctx, acc, id)
	if err != nil {
		return nil, err
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaigns/"+id, map[string]any{"status": status}); err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Campaign %s (%s): %s → %s.", id, c.Name, c.Status, status)}, nil
}

func (s *liAdsSession) setGroupStatus(ctx context.Context, a args, status string) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	id, err := liEntityID(a.str("campaignGroup"), "sponsoredCampaignGroup", "campaignGroup")
	if err != nil {
		return nil, err
	}
	g, err := s.getGroup(ctx, acc, id)
	if err != nil {
		return nil, err
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/adCampaignGroups/"+id, map[string]any{"status": status}); err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Campaign group %s (%s): %s → %s.", id, g.Name, g.Status, status)}, nil
}

func (s *liAdsSession) setCreativeStatus(ctx context.Context, a args, status string) (*Result, error) {
	acc, err := s.account(ctx, a.str("adAccount"))
	if err != nil {
		return nil, err
	}
	urn, err := liCreativeURN(a.str("creative"))
	if err != nil {
		return nil, err
	}
	if err := s.patch(ctx, "/rest/adAccounts/"+acc.ID+"/creatives/"+liEsc(urn), map[string]any{"intendedStatus": status}); err != nil {
		return nil, err
	}
	return &Result{Text: fmt.Sprintf("Ad %s: → %s.", urn, status)}, nil
}

// ---- api_request ----

// liAdsSpendGuard refuses a body that would start spending or change what
// may be spent: a status set to ACTIVE, or a daily budget, total budget or
// bid, anywhere in it (a $delete of one included).
func liAdsSpendGuard(body any) error {
	return liWalk(body, func(k string, v any) error {
		switch k {
		case "status", "intendedStatus":
			if s, ok := v.(string); ok && strings.EqualFold(strings.TrimSpace(s), "ACTIVE") {
				return errors.New("api_request does not activate anything: use activate_campaign or activate_campaign_group, with the daily budget the user stated, or activate_creative, and only when the user asked")
			}
		case "dailyBudget", "totalBudget", "unitCost":
			return errors.New("api_request does not change budgets or bids: use update_budget, or activate_campaign / activate_campaign_group with the daily budget the user stated")
		case "$delete":
			if list, ok := v.([]any); ok {
				for _, x := range list {
					if s, ok := x.(string); ok && slices.Contains([]string{"dailyBudget", "totalBudget", "unitCost"}, s) {
						return errors.New("api_request does not remove budgets: use update_budget")
					}
				}
			}
		}
		return nil
	})
}

var (
	liAccountPathRe = regexp.MustCompile(`/adAccounts/([0-9]+)`)
	liScopedPathRe  = regexp.MustCompile(`/(adCampaigns|adCampaignGroups|creatives|adAnalytics|leadForms|leadFormResponses|adAccountUsers|conversions|dmpSegments|adSegments)\b`)
)

func (s *liAdsSession) apiRequest(ctx context.Context, a args) (*Result, error) {
	pr, err := liPrepare(a)
	if err != nil {
		return nil, err
	}
	if len(pr.body) > 0 {
		var v any
		if json.Unmarshal(pr.body, &v) == nil {
			if err := liAdsSpendGuard(v); err != nil {
				return nil, err
			}
		}
	}
	if len(s.allow) > 0 {
		ids := liMentioned("sponsoredAccount", pr.path, string(pr.body))
		if m := liAccountPathRe.FindStringSubmatch(pr.path); m != nil {
			ids = append(ids, m[1])
		}
		for _, id := range ids {
			if !s.allow[id] {
				return nil, fmt.Errorf("the ad account %s is not among this connector's allowed ad accounts", id)
			}
		}
		if len(ids) == 0 && liScopedPathRe.MatchString(strings.Split(pr.path, "?")[0]) {
			return nil, errors.New("this connector is limited to some ad accounts: name the account in the path (/rest/adAccounts/{id}/…) or the query (accounts=List(urn:li:sponsoredAccount:…))")
		}
	}
	return s.c.do(ctx, pr, liNeedAdsRead), nil
}
