package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// liAdsFake adds an advertiser to the fake LinkedIn: two ad accounts, a
// campaign group in draft, a dynamic-budget group, a paused campaign and
// the active campaigns of a group.
func liAdsFake(t *testing.T) *liFake {
	t.Helper()
	f := newLIFake(t)
	f.reply("GET /v2/userinfo", 200, map[string]any{"sub": "abc", "name": "Ada Lovelace"})
	f.reply("GET /rest/adAccountUsers", 200, map[string]any{"elements": []map[string]any{
		{"account": "urn:li:sponsoredAccount:501", "role": "CAMPAIGN_MANAGER", "user": "urn:li:person:abc"},
		{"account": "urn:li:sponsoredAccount:502", "role": "VIEWER", "user": "urn:li:person:abc"},
	}})
	f.reply("GET /rest/adAccounts", 200, map[string]any{"elements": []map[string]any{
		{"id": 501, "name": "Exorails EU", "currency": "EUR", "status": "ACTIVE", "type": "BUSINESS", "reference": "urn:li:organization:111"},
		{"id": 502, "name": "Other", "currency": "USD", "status": "ACTIVE", "type": "BUSINESS", "test": true},
	}})
	f.reply("GET /rest/adAccounts/501/adCampaigns/9001", 200, map[string]any{"id": 9001, "name": "Launch", "campaignGroup": "urn:li:sponsoredCampaignGroup:800", "status": "PAUSED", "costType": "CPC",
		"dailyBudget": map[string]any{"amount": "20.00", "currencyCode": "EUR"}, "unitCost": map[string]any{"amount": "3.00", "currencyCode": "EUR"}})
	f.reply("GET /rest/adAccounts/501/adCampaignGroups/800", 200, map[string]any{"id": 800, "name": "Q4", "status": "DRAFT"})
	f.reply("GET /rest/adAccounts/501/adCampaignGroups/801", 200, map[string]any{"id": 801, "name": "Always on", "status": "PAUSED", "budgetOptimization": map[string]any{"budgetOptimizationStrategy": "DYNAMIC", "bidStrategy": "MAXIMUM_DELIVERY"}})
	f.on("GET /rest/adAccounts/501/adCampaigns", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "campaignGroup") {
			liJSON(w, 200, map[string]any{"elements": []map[string]any{
				{"id": 1, "name": "A", "status": "ACTIVE", "dailyBudget": map[string]any{"amount": "30.00", "currencyCode": "EUR"}},
				{"id": 2, "name": "B", "status": "ACTIVE", "dailyBudget": map[string]any{"amount": "25.00", "currencyCode": "EUR"}},
			}})
			return
		}
		liJSON(w, 200, map[string]any{"elements": []map[string]any{{"id": 9001, "name": "Launch"}, {"id": 9002, "name": "Retarget"}}, "metadata": map[string]any{"nextPageToken": "tok2"}})
	})
	f.reply("GET /rest/adAccounts/501/creatives/urn%3Ali%3AsponsoredCreative%3A77", 200, map[string]any{"id": "urn:li:sponsoredCreative:77", "intendedStatus": "DRAFT", "campaign": "urn:li:sponsoredCampaign:9001"})
	f.reply("GET /rest/adAccounts/501/creatives", 200, map[string]any{"elements": []map[string]any{{"id": "urn:li:sponsoredCreative:77", "intendedStatus": "DRAFT", "campaign": "urn:li:sponsoredCampaign:9001", "content": map[string]any{"reference": "urn:li:share:1"}}}})
	for _, p := range []string{"/rest/adAccounts/501/adCampaigns/9001", "/rest/adAccounts/501/adCampaignGroups/800", "/rest/adAccounts/501/adCampaignGroups/801", "/rest/adAccounts/501/creatives/urn%3Ali%3AsponsoredCreative%3A77"} {
		f.on("POST "+p, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	}
	return f
}

func openAds(t *testing.T, f *liFake, cfg Config) *liAdsSession {
	t.Helper()
	c := liAdsConnector{api: f.srv.URL, oauth: f.srv.URL}
	v, err := c.Validate(cfg)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	s, err := c.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, v, []byte("tok-good"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s.(*liAdsSession)
}

func TestLIAdsSpecAndTools(t *testing.T) {
	c := liAdsConnector{}
	sp := c.Spec()
	if sp.Type != "linkedin_ads" || sp.SecretKind != "credentials" || len(sp.SecretParts) != 4 || sp.Docs != "/docs/connectors/linkedin" {
		t.Fatalf("spec: %+v", sp)
	}
	if _, err := c.Validate(Config{"adAccountIds": "501", "defaultAdAccountId": "502"}); err == nil {
		t.Fatal("default outside the allowed accounts")
	}
	if _, err := c.Validate(Config{"maxDailyBudget": "lots"}); err == nil {
		t.Fatal("cap must be a number")
	}
	cfg, err := c.Validate(Config{"adAccountIds": []any{"urn:li:sponsoredAccount:501"}, "maxDailyBudget": 100.0})
	if err != nil || cfg["maxDailyBudget"] != 100.0 {
		t.Fatalf("validate: %v %v", cfg, err)
	}
	for _, tl := range c.Tools(cfg) {
		var schema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(tl.InputSchema, &schema); err != nil {
			t.Fatalf("%s: %v", tl.Name, err)
		}
		if strings.HasPrefix(tl.Name, "create_") || strings.HasPrefix(tl.Name, "update_") {
			if _, has := schema.Properties["status"]; has {
				t.Errorf("%s exposes a status", tl.Name)
			}
		}
		if tl.Name == "activate_campaign" || tl.Name == "activate_campaign_group" {
			if !strings.Contains(strings.Join(schema.Required, " "), "dailyBudget") || !strings.Contains(tl.Description, "explicitly asked") {
				t.Errorf("%s: dailyBudget must be required and the description must say when to call it", tl.Name)
			}
		}
		var ann map[string]bool
		_ = json.Unmarshal(tl.Annotations, &ann)
		read := strings.HasPrefix(tl.Name, "list_") || strings.HasPrefix(tl.Name, "get_") || tl.Name == "analytics" || strings.HasPrefix(tl.Name, "targeting_") || tl.Name == "audience_count" || tl.Name == "budget_pricing"
		if ann["readOnlyHint"] != read {
			t.Errorf("%s: readOnlyHint %v", tl.Name, ann["readOnlyHint"])
		}
		if strings.HasPrefix(tl.Name, "activate_") && !ann["destructiveHint"] {
			t.Errorf("%s spends: it must be flagged", tl.Name)
		}
	}
}

func TestLIAdsAccountsAndAllowList(t *testing.T) {
	f := liAdsFake(t)
	s := openAds(t, f, Config{})
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s.Facts())
	if !strings.Contains(string(b), `"account":"Ada Lovelace"`) || !strings.Contains(string(b), `"Exorails EU (501, EUR, ACTIVE): CAMPAIGN_MANAGER"`) || !strings.Contains(string(b), `"Other (502, USD, ACTIVE, test): VIEWER"`) {
		t.Fatalf("facts: %s", b)
	}
	res := liCall(t, s, "list_ad_accounts", `{}`)
	if res.IsError || !strings.Contains(res.Text, "| 501 | Exorails EU | EUR | ACTIVE | BUSINESS | false | CAMPAIGN_MANAGER |") {
		t.Fatalf("accounts:\n%s", res.Text)
	}
	if res := liCall(t, s, "get_campaign", `{"campaign":"9001"}`); !res.IsError || !strings.Contains(res.Text, "adAccount is required") {
		t.Fatalf("two accounts, none named: %s", res.Text)
	}

	only := openAds(t, f, Config{"adAccountIds": "501"})
	res = liCall(t, only, "list_ad_accounts", `{}`)
	if strings.Contains(res.Text, "502") {
		t.Fatalf("allow-list: %s", res.Text)
	}
	res = liCall(t, only, "get_campaign", `{"campaign":"urn:li:sponsoredCampaign:9001"}`)
	if res.IsError || !strings.Contains(res.Text, "Campaign 9001: Launch (group 800)") || !strings.Contains(res.Text, "Bid: CPC 3.00 EUR · daily budget: 20.00 EUR") {
		t.Fatalf("campaign:\n%s", res.Text)
	}
	if res := liCall(t, only, "list_campaigns", `{"adAccount":"502"}`); !res.IsError || !strings.Contains(res.Text, "not among this connector's allowed ad accounts") {
		t.Fatalf("other account: %s", res.Text)
	}
	res = liCall(t, only, "list_campaigns", `{"campaignGroup":"800","statuses":["ACTIVE"]}`)
	q := f.last(t, "GET /rest/adAccounts/501/adCampaigns").Query
	if res.IsError || q != "q=search&search=(campaignGroup:(values:List(urn%3Ali%3AsponsoredCampaignGroup%3A800)),status:(values:List(ACTIVE)))&sortOrder=DESCENDING&pageSize=50" {
		t.Fatalf("campaign search: %s", q)
	}
}

func TestLIAdsCreatesAreDrafts(t *testing.T) {
	f := liAdsFake(t)
	f.created("POST /rest/adAccounts/501/adCampaignGroups", "123")
	f.created("POST /rest/adAccounts/501/adCampaigns", "456")
	f.created("POST /rest/adAccounts/501/creatives", "urn:li:sponsoredCreative:789")
	f.on("GET /page.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>Fallback</title><meta property="og:title" content="Exorails &amp; MCP"><meta name="description" content="One gateway."><meta property="og:image" content="/media/cat.png"></head></html>`))
	})
	f.on("GET /media/cat.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png"))
	})
	f.reply("POST /rest/images", 200, map[string]any{"value": map[string]any{"uploadUrl": f.srv.URL + "/upload/i", "image": "urn:li:image:T1"}})
	f.on("PUT /upload/i", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) })
	s := openAds(t, f, Config{"defaultAdAccountId": "501"})

	res := liCall(t, s, "create_campaign_group", `{"name":"Q1","start":"2027-01-01","end":"2027-03-31","totalBudget":3000}`)
	var g map[string]any
	_ = json.Unmarshal([]byte(f.last(t, "POST /rest/adAccounts/501/adCampaignGroups").Body), &g)
	if res.IsError || g["status"] != "DRAFT" || g["account"] != "urn:li:sponsoredAccount:501" || f.json(g["totalBudget"]) != `{"amount":"3000.00","currencyCode":"EUR"}` || !strings.Contains(res.Text, "123") {
		t.Fatalf("group: %s %v", res.Text, g)
	}

	res = liCall(t, s, "create_campaign", `{"campaignGroup":"123","name":"Launch","costType":"CPC","unitCost":4.5,"dailyBudget":50,"objective":"website_visit","targeting":{"locations":["urn:li:geo:105015875"],"seniorities":["urn:li:seniority:6"]},"locale":"fr_FR"}`)
	var c map[string]any
	_ = json.Unmarshal([]byte(f.last(t, "POST /rest/adAccounts/501/adCampaigns").Body), &c)
	if res.IsError || c["status"] != "DRAFT" || f.json(c["dailyBudget"]) != `{"amount":"50.00","currencyCode":"EUR"}` || f.json(c["unitCost"]) != `{"amount":"4.50","currencyCode":"EUR"}` ||
		c["campaignGroup"] != "urn:li:sponsoredCampaignGroup:123" || c["objectiveType"] != "WEBSITE_VISIT" || c["politicalIntent"] != "NOT_DECLARED" || c["associatedEntity"] != "urn:li:organization:111" ||
		f.json(c["locale"]) != `{"country":"FR","language":"fr"}` || c["offsiteDeliveryEnabled"] != false ||
		f.json(c["targetingCriteria"]) != `{"include":{"and":[{"or":{"urn:li:adTargetingFacet:locations":["urn:li:geo:105015875"]}},{"or":{"urn:li:adTargetingFacet:seniorities":["urn:li:seniority:6"]}}]}}` {
		t.Fatalf("campaign: %s %v", res.Text, c)
	}
	if !strings.Contains(res.Text, "DRAFT") || !strings.Contains(res.Text, "activate_campaign") {
		t.Fatalf("campaign result: %s", res.Text)
	}

	res = liCall(t, s, "create_creative", `{"campaign":"456","post":"urn:li:share:42"}`)
	if body := f.last(t, "POST /rest/adAccounts/501/creatives").Body; res.IsError || body != `{"campaign":"urn:li:sponsoredCampaign:456","content":{"reference":"urn:li:share:42"},"intendedStatus":"DRAFT"}` {
		t.Fatalf("creative from post: %s %s", res.Text, body)
	}
	res = liCall(t, s, "create_creative", `{"campaign":"456","name":"Inline","inline":{"page":"111","text":"Try it (free)","link":{"url":"`+f.srv.URL+`/page.html"},"callToAction":"learn_more","landingPage":"https://exorails.net"}}`)
	inl := f.last(t, "POST /rest/adAccounts/501/creatives")
	var cr struct {
		Creative struct {
			Inline struct {
				Post map[string]any `json:"post"`
			} `json:"inlineContent"`
			IntendedStatus string `json:"intendedStatus"`
			Name           string `json:"name"`
		} `json:"creative"`
	}
	_ = json.Unmarshal([]byte(inl.Body), &cr)
	p := cr.Creative.Inline.Post
	if res.IsError || inl.Query != "action=createInline" || cr.Creative.IntendedStatus != "DRAFT" || p["author"] != "urn:li:organization:111" || p["commentary"] != `Try it \(free\)` || p["contentCallToActionLabel"] != "LEARN_MORE" ||
		f.json(p["adContext"]) != `{"dscAdAccount":"urn:li:sponsoredAccount:501","dscStatus":"ACTIVE"}` ||
		f.json(p["content"]) != `{"article":{"description":"One gateway.","source":"`+f.srv.URL+`/page.html","thumbnail":"urn:li:image:T1","title":"Exorails \u0026 MCP"}}` {
		t.Fatalf("inline: %s\n%s", res.Text, inl.Body)
	}
}

// json renders a value compactly for comparisons.
func (*liFake) json(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestLIAdsActivationNeedsTheDailyBudget(t *testing.T) {
	f := liAdsFake(t)
	s := openAds(t, f, Config{"defaultAdAccountId": "501"})

	res := liCall(t, s, "activate_campaign", `{"campaign":"9001"}`)
	if !res.IsError || !strings.Contains(res.Text, "dailyBudget is required") || f.count("POST /rest/adAccounts/501/adCampaigns/9001") != 0 {
		t.Fatalf("no budget: %s", res.Text)
	}
	if res := liCall(t, s, "activate_campaign", `{"campaign":"9001","dailyBudget":0}`); !res.IsError {
		t.Fatal("a zero budget activated")
	}
	res = liCall(t, s, "activate_campaign", `{"campaign":"9001","dailyBudget":40}`)
	p := f.last(t, "POST /rest/adAccounts/501/adCampaigns/9001")
	if res.IsError || p.Header.Get("X-RestLi-Method") != "PARTIAL_UPDATE" || p.Body != `{"patch":{"$set":{"dailyBudget":{"amount":"40.00","currencyCode":"EUR"},"status":"ACTIVE"}}}` {
		t.Fatalf("activate: %s\n%s", res.Text, p.Body)
	}
	if !strings.Contains(res.Text, "status PAUSED → ACTIVE, daily budget 20.00 EUR → 40.00 EUR") || !strings.Contains(res.Text, "campaign group 800 (Q4) is DRAFT") || !strings.Contains(res.Text, "None of its 1 ads is active") {
		t.Fatalf("activate report: %s", res.Text)
	}

	capped := openAds(t, f, Config{"defaultAdAccountId": "501", "maxDailyBudget": 30})
	n := f.count("POST /rest/adAccounts/501/adCampaigns/9001")
	if res := liCall(t, capped, "activate_campaign", `{"campaign":"9001","dailyBudget":40}`); !res.IsError || !strings.Contains(res.Text, "cap of 30.00 EUR") || f.count("POST /rest/adAccounts/501/adCampaigns/9001") != n {
		t.Fatalf("cap: %s", res.Text)
	}

	// A group without its own budget: its active campaigns (30 + 25 a day)
	// must fit the stated amount.
	res = liCall(t, s, "activate_campaign_group", `{"campaignGroup":"800","dailyBudget":50}`)
	if !res.IsError || !strings.Contains(res.Text, "55.00 EUR a day") || f.count("POST /rest/adAccounts/501/adCampaignGroups/800") != 0 {
		t.Fatalf("over budget: %s", res.Text)
	}
	res = liCall(t, s, "activate_campaign_group", `{"campaignGroup":"800","dailyBudget":60}`)
	if g := f.last(t, "POST /rest/adAccounts/501/adCampaignGroups/800"); res.IsError || g.Body != `{"patch":{"$set":{"status":"ACTIVE"}}}` || !strings.Contains(res.Text, "DRAFT → ACTIVE") {
		t.Fatalf("group: %s %s", res.Text, g.Body)
	}
	// A dynamic-budget group takes the stated amount as its own.
	res = liCall(t, s, "activate_campaign_group", `{"campaignGroup":"801","dailyBudget":75}`)
	if g := f.last(t, "POST /rest/adAccounts/501/adCampaignGroups/801"); res.IsError || g.Body != `{"patch":{"$set":{"dailyBudget":{"amount":"75.00","currencyCode":"EUR"},"status":"ACTIVE"}}}` {
		t.Fatalf("dynamic group: %s %s", res.Text, g.Body)
	}

	// Budgets change only through update_budget, before and after reported.
	res = liCall(t, s, "update_budget", `{"campaign":"9001","dailyBudget":35,"unitCost":2.5}`)
	if p := f.last(t, "POST /rest/adAccounts/501/adCampaigns/9001"); res.IsError || p.Body != `{"patch":{"$set":{"dailyBudget":{"amount":"35.00","currencyCode":"EUR"},"unitCost":{"amount":"2.50","currencyCode":"EUR"}}}}` ||
		!strings.Contains(res.Text, "daily budget 20.00 EUR → 35.00 EUR; bid (CPC) 3.00 EUR → 2.50 EUR") {
		t.Fatalf("update budget: %s", res.Text)
	}
	if res := liCall(t, s, "update_budget", `{"campaignGroup":"800","dailyBudget":35}`); !res.IsError || !strings.Contains(res.Text, "dynamic budget") {
		t.Fatalf("group daily budget: %s", res.Text)
	}
	res = liCall(t, s, "pause_campaign", `{"campaign":"9001"}`)
	if p := f.last(t, "POST /rest/adAccounts/501/adCampaigns/9001"); res.IsError || p.Body != `{"patch":{"$set":{"status":"PAUSED"}}}` {
		t.Fatalf("pause: %s %s", res.Text, p.Body)
	}
	res = liCall(t, s, "activate_creative", `{"creative":"77"}`)
	if p := f.last(t, "POST /rest/adAccounts/501/creatives/"); res.IsError || p.Body != `{"patch":{"$set":{"intendedStatus":"ACTIVE"}}}` {
		t.Fatalf("activate creative: %s %s", res.Text, p.Body)
	}
}

func TestLIAdsAPIRequestGuard(t *testing.T) {
	f := liAdsFake(t)
	f.reply("GET /rest/adTargetingFacets", 200, map[string]any{"elements": []any{}})
	s := openAds(t, f, Config{"adAccountIds": "501"})
	n := len(f.reqs)
	for _, bad := range []string{
		`{"method":"POST","path":"/rest/adAccounts/501/adCampaigns/9001","body":{"patch":{"$set":{"status":"ACTIVE"}}}}`,
		`{"method":"POST","path":"/rest/adAccounts/501/adCampaigns","restliMethod":"BATCH_PARTIAL_UPDATE","body":{"entities":{"9001":{"patch":{"$set":{"status":"active"}}}}}}`,
		`{"method":"POST","path":"/rest/adAccounts/501/adCampaigns/9001","body":{"patch":{"$set":{"dailyBudget":{"amount":"999","currencyCode":"EUR"}}}}}`,
		`{"method":"POST","path":"/rest/adAccounts/501/adCampaigns/9001","body":"{\"patch\":{\"$set\":{\"unitCost\":{\"amount\":\"9\"}}}}"}`,
		`{"method":"POST","path":"/rest/adAccounts/501/adCampaignGroups/800","body":{"patch":{"$delete":["totalBudget"]}}}`,
		`{"method":"POST","path":"/rest/adAccounts/501/creatives/urn:li:sponsoredCreative:77","body":{"patch":{"$set":{"intendedStatus":"ACTIVE"}}}}`,
		`{"method":"POST","path":"/rest/adAccounts/501/adCampaigns","body":{"name":"x","status":"ACTIVE","dailyBudget":{"amount":"10"}}}`,
		`{"path":"https://api.linkedin.com/rest/adAccounts/501"}`,
		`{"path":"/rest/adAccounts/502/adCampaigns","query":{"q":"search"}}`,
		`{"path":"/rest/adCampaigns/9001"}`,
		`{"path":"/rest/adAnalytics","query":"q=analytics&pivot=CAMPAIGN&accounts=List(urn:li:sponsoredAccount:502)"}`,
	} {
		if res := liCall(t, s, "api_request", bad); !res.IsError {
			t.Errorf("accepted %s: %s", bad, res.Text)
		}
	}
	if len(f.reqs) != n {
		t.Fatalf("a refused request reached LinkedIn: %v", f.reqs[n:])
	}
	res := liCall(t, s, "api_request", `{"method":"POST","path":"/rest/adAccounts/501/adCampaigns/9001","body":{"patch":{"$set":{"status":"PAUSED","name":"Renamed"}}}}`)
	if p := f.last(t, "POST /rest/adAccounts/501/adCampaigns/9001"); res.IsError || p.Header.Get("X-RestLi-Method") != "PARTIAL_UPDATE" {
		t.Fatalf("pause through api_request: %s", res.Text)
	}
	if res := liCall(t, s, "api_request", `{"path":"/rest/adTargetingFacets"}`); res.IsError {
		t.Fatalf("facets: %s", res.Text)
	}
}

func TestLIAdsAnalyticsAndTargeting(t *testing.T) {
	f := liAdsFake(t)
	f.reply("GET /rest/adAnalytics", 200, map[string]any{"elements": []map[string]any{
		{"pivotValues": []string{"urn:li:sponsoredCampaign:9001"}, "impressions": 1000, "clicks": 50, "costInLocalCurrency": "123.45"},
		{"pivotValues": []string{"urn:li:sponsoredCampaign:9002"}, "impressions": 3000, "clicks": 20, "costInLocalCurrency": "10"},
	}})
	s := openAds(t, f, Config{"defaultAdAccountId": "501"})
	res := liCall(t, s, "analytics", `{"metrics":["impressions","clicks","costInLocalCurrency"],"from":"2026-09-01","to":"2026-09-30"}`)
	q := f.last(t, "GET /rest/adAnalytics").Query
	if q != "q=analytics&pivot=CAMPAIGN&dateRange=(start:(year:2026,month:9,day:1),end:(year:2026,month:9,day:30))&timeGranularity=ALL&accounts=List(urn%3Ali%3AsponsoredAccount%3A501)&fields=dateRange,pivotValues,impressions,clicks,costInLocalCurrency" {
		t.Fatalf("analytics query: %s", q)
	}
	if res.IsError || !strings.Contains(res.Text, "| Retarget (9002) | 3,000 | 20 | 10 |\n| Launch (9001) | 1,000 | 50 | 123.45 |") || !strings.Contains(res.Text, "Totals: impressions 4,000 · clicks 70 · costInLocalCurrency 133.45") {
		t.Fatalf("analytics:\n%s", res.Text)
	}
	liCall(t, s, "analytics", `{"pivots":["CAMPAIGN","CREATIVE"],"campaigns":["9001"],"granularity":"DAILY","from":"2026-09-01"}`)
	if q := f.last(t, "GET /rest/adAnalytics").Query; !strings.HasPrefix(q, "q=statistics&pivots=List(CAMPAIGN,CREATIVE)&") || !strings.Contains(q, "&campaigns=List(urn%3Ali%3AsponsoredCampaign%3A9001)") || strings.Contains(q, "accounts=") {
		t.Fatalf("statistics query: %s", q)
	}
	if res := liCall(t, s, "analytics", `{"pivots":["MEMBER_COMPANY","CAMPAIGN"]}`); !res.IsError {
		t.Fatal("a demographic pivot goes alone")
	}

	f.reply("GET /rest/audienceCounts", 200, map[string]any{"elements": []map[string]any{{"total": 25312600, "active": 0}}})
	res = liCall(t, s, "audience_count", `{"targeting":{"locations":["urn:li:geo:102221843"]}}`)
	if q := f.last(t, "GET /rest/audienceCounts").Query; res.IsError || q != "q=targetingCriteriaV2&targetingCriteria=(include:(and:List((or:(urn%3Ali%3AadTargetingFacet%3Alocations:List(urn%3Ali%3Ageo%3A102221843))))))" || !strings.Contains(res.Text, "25,312,600") {
		t.Fatalf("audience: %s %s", q, res.Text)
	}
	f.reply("GET /rest/adTargetingEntities", 200, map[string]any{"elements": []map[string]any{{"urn": "urn:li:geo:105015875", "name": "France", "facetUrn": "urn:li:adTargetingFacet:locations"}}})
	res = liCall(t, s, "targeting_entities", `{"facet":"locations","query":"fran","locale":"fr_FR"}`)
	if q := f.last(t, "GET /rest/adTargetingEntities").Query; res.IsError || q != "q=typeahead&queryVersion=QUERY_USES_URNS&facet=urn%3Ali%3AadTargetingFacet%3Alocations&query=fran&locale=(language:fr,country:FR)" || !strings.Contains(res.Text, "| France | urn:li:geo:105015875 |") {
		t.Fatalf("entities: %s %s", q, res.Text)
	}
}
