package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// adsRoutes fake the Marketing API: act_1 is in EUR, act_2 in JPY.
// Campaigns: C1 carries a daily budget (Advantage campaign budget), C2 has
// one ad set with its own budget, C3 two, C4 a lifetime budget, CJ is in
// act_2 with a campaign budget.
func adsRoutes(f *metaFake) {
	ok := func(v any) func(metaSeen) metaReply { return func(metaSeen) metaReply { return metaOK(v) } }
	success := ok(map[string]bool{"success": true})
	f.on("GET", "/act_1", ok(map[string]any{"id": "act_1", "account_id": "1", "currency": "EUR", "name": "Acme EU", "amount_spent": "123456", "min_daily_budget": 100}))
	f.on("GET", "/act_2", ok(map[string]any{"id": "act_2", "account_id": "2", "currency": "JPY"}))
	camp := func(id, act, daily, life, status string) map[string]any {
		return map[string]any{"id": id, "name": "Campaign " + id, "account_id": act, "daily_budget": daily, "lifetime_budget": life, "status": status, "spend_cap": ""}
	}
	f.on("GET", "/C1", ok(camp("C1", "1", "1000", "0", "PAUSED")))
	f.on("GET", "/C2", ok(camp("C2", "1", "", "", "PAUSED")))
	f.on("GET", "/C3", ok(camp("C3", "1", "", "", "PAUSED")))
	f.on("GET", "/C4", ok(camp("C4", "1", "0", "50000", "PAUSED")))
	f.on("GET", "/CJ", ok(camp("CJ", "2", "800", "0", "PAUSED")))
	f.on("GET", "/AS1", ok(map[string]any{"id": "AS1", "name": "Ad set AS1", "account_id": "1", "status": "PAUSED", "daily_budget": "", "campaign": map[string]any{"id": "C1", "name": "Campaign C1", "status": "PAUSED", "daily_budget": "1000"}}))
	f.on("GET", "/AS2", ok(map[string]any{"id": "AS2", "name": "Ad set AS2", "account_id": "1", "status": "PAUSED", "daily_budget": "500", "campaign": map[string]any{"id": "C2", "name": "Campaign C2", "status": "ACTIVE"}}))
	f.on("GET", "/AD1", ok(map[string]any{"id": "AD1", "name": "Ad AD1", "account_id": "1", "adset": map[string]string{"name": "Ad set AS1", "status": "PAUSED"}, "campaign": map[string]string{"name": "Campaign C1", "status": "PAUSED"}}))
	f.on("GET", "/C2/adsets", ok(map[string]any{"data": []map[string]any{{"id": "AS2", "name": "Ad set AS2", "daily_budget": "500"}}}))
	f.on("GET", "/C3/adsets", ok(map[string]any{"data": []map[string]any{{"id": "AS3a", "name": "A", "daily_budget": "500"}, {"id": "AS3b", "name": "B", "daily_budget": "700"}}}))
	f.on("GET", "/C1/adsets", ok(map[string]any{"data": []map[string]any{{"id": "AS1", "name": "Ad set AS1", "status": "PAUSED"}}}))
	f.on("GET", "/C1/ads", ok(map[string]any{"data": []map[string]any{{"id": "AD1", "status": "PAUSED"}}}))
	for _, id := range []string{"/C1", "/C2", "/C3", "/CJ", "/AS1", "/AS2", "/AS3b", "/AD1"} {
		f.on("POST", id, success)
	}
	f.on("DELETE", "/C1", success)
	f.on("GET", "/C8", ok(camp("C8", "2", "1000", "0", "PAUSED")))
	f.on("POST", "/act_1/campaigns", ok(map[string]string{"id": "C9"}))
	f.on("POST", "/act_2/campaigns", ok(map[string]string{"id": "CJ9"}))
	f.on("POST", "/act_1/adsets", ok(map[string]string{"id": "AS9"}))
	f.on("POST", "/act_1/ads", ok(map[string]string{"id": "AD9"}))
	f.on("POST", "/act_1/adcreatives", ok(map[string]string{"id": "CR9"}))
	f.on("POST", "/act_1/customaudiences", ok(map[string]string{"id": "AU9"}))
	f.on("POST", "/C1/copies", ok(map[string]any{"copied_campaign_id": "C1copy", "ad_object_ids": []map[string]string{{"ad_object_type": "campaign", "copied_id": "C1copy"}, {"ad_object_type": "ad_set", "copied_id": "AS1copy"}}}))
	f.on("POST", "/act_1/adimages", func(r metaSeen) metaReply {
		raw, _ := base64.StdEncoding.DecodeString(r.Form.Get("bytes"))
		if string(raw) != "\x89PNG fake image" {
			return metaGraphErr(400, 100, 0, "bad bytes")
		}
		return metaOK(map[string]any{"images": map[string]any{r.Form.Get("name"): map[string]any{"hash": "abc123hash", "width": 1080, "height": 1080}}})
	})
	f.on("GET", "/act_1/campaigns", ok(map[string]any{"data": []map[string]any{{"id": "C1", "name": "Summer", "objective": "OUTCOME_SALES", "status": "PAUSED", "effective_status": "PAUSED", "daily_budget": "2550", "budget_remaining": "2550"}}}))
	var mu sync.Mutex
	polls := 0
	f.on("GET", "/act_1/insights", func(r metaSeen) metaReply {
		if strings.Contains(r.Query.Get("breakdowns"), "hourly") {
			return metaGraphErr(400, 100, 1487534, "Please reduce the amount of data you're asking for, then retry your request")
		}
		return metaOK(map[string]any{"data": []map[string]any{{"campaign_id": "C1", "campaign_name": "Summer", "spend": "45.10", "impressions": "12000", "date_start": "2026-09-12", "date_stop": "2026-10-11", "actions": []map[string]string{{"action_type": "link_click", "value": "12"}, {"action_type": "purchase", "value": "3"}}}}})
	})
	f.on("POST", "/act_1/insights", ok(map[string]any{"report_run_id": 6001}))
	f.on("GET", "/6001", func(r metaSeen) metaReply {
		mu.Lock()
		defer mu.Unlock()
		polls++
		if polls == 1 {
			return metaOK(map[string]any{"id": "6001", "account_id": "1", "async_status": "Job Running", "async_percent_completion": 40})
		}
		return metaOK(map[string]any{"id": "6001", "account_id": "1", "async_status": "Job Completed", "async_percent_completion": 100})
	})
	f.on("GET", "/6001/insights", ok(map[string]any{"data": []map[string]any{{"spend": "3.20", "hourly_stats_aggregated_by_advertiser_time_zone": "09:00:00 - 09:59:59", "date_start": "2026-10-11", "date_stop": "2026-10-11"}}}))
	f.on("GET", "/search", func(r metaSeen) metaReply {
		if r.Query.Get("type") != "adgeolocation" || r.Query.Get("q") != "Paris" || r.Query.Get("location_types") != `["city"]` {
			return metaGraphErr(400, 100, 0, "bad search")
		}
		return metaOK(map[string]any{"data": []map[string]any{{"key": "2988507", "name": "Paris", "type": "city", "country_code": "FR"}}})
	})
}

func openMetaAds(t *testing.T, cfg Config) (*metaFake, Session) {
	t.Helper()
	f, srv := newMetaFake(t, metaTestSecret)
	metaBasics(f)
	adsRoutes(f)
	c, _ := Get("meta_ads")
	cfg, err := c.Validate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := metaAdsConnector{base: srv.URL}.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, cfg, metaSecretJSON(true))
	if err != nil {
		t.Fatal(err)
	}
	return f, s
}

func TestMetaAdsMoney(t *testing.T) {
	for _, c := range []struct {
		amount float64
		cur    string
		want   int64
	}{{25.5, "EUR", 2550}, {0.01, "USD", 1}, {19.999, "EUR", 2000}, {1000, "JPY", 1000}, {1500.4, "KRW", 1500}, {7, "HUF", 7}, {12.34, "GBP", 1234}} {
		if got, err := metaMinor(c.amount, c.cur); err != nil || got != c.want {
			t.Errorf("%v %s: %d %v, want %d", c.amount, c.cur, got, err, c.want)
		}
	}
	for _, bad := range []float64{0, -5, 0.004} {
		if _, err := metaMinor(bad, "EUR"); err == nil {
			t.Errorf("%v must be refused", bad)
		}
	}
	if got := metaMoney("2550", "EUR"); got != "25.50 EUR" {
		t.Errorf("money: %s", got)
	}
	if got := metaMoney(json.Number("1000"), "JPY"); got != "1000 JPY" {
		t.Errorf("money JPY: %s", got)
	}
	if got := metaMoney("0", "EUR"); got != "" {
		t.Errorf("zero: %q", got)
	}
	c, _ := Get("meta_ads")
	cfg, err := c.Validate(Config{"adAccountIds": "123\nact_456", "defaultAdAccountId": "456"})
	if err != nil || strings.Join(cfg["adAccountIds"].([]string), ",") != "act_123,act_456" || cfg["defaultAdAccountId"] != "act_456" {
		t.Fatalf("validate: %v %v", cfg, err)
	}
}

func TestMetaAdsCreatesPaused(t *testing.T) {
	f, s := openMetaAds(t, Config{"defaultAdAccountId": "act_1"})
	last := func() metaSeen {
		w := f.writes()
		if len(w) == 0 {
			t.Fatal("no write")
		}
		return w[len(w)-1]
	}
	// The agent cannot ask for anything but paused.
	r := callMeta(t, s, "create_campaign", `{"name":"Summer","objective":"OUTCOME_SALES","dailyBudget":25.5,"status":"ACTIVE"}`)
	if r.IsError || !strings.Contains(r.Text, "PAUSED") || !strings.Contains(r.Text, "25.50 EUR") {
		t.Fatalf("create_campaign: %s", r.Text)
	}
	if w := last(); w.Path != "/act_1/campaigns" || w.Form.Get("status") != "PAUSED" || w.Form.Get("daily_budget") != "2550" || w.Form.Get("special_ad_categories") != "[]" || w.Form.Get("is_adset_budget_sharing_enabled") != "" {
		t.Fatalf("create_campaign request: %v", w.Form)
	}
	if r = callMeta(t, s, "create_campaign", `{"name":"Ad set budgets","objective":"OUTCOME_TRAFFIC"}`); r.IsError {
		t.Fatal(r.Text)
	}
	if w := last(); w.Form.Get("status") != "PAUSED" || w.Form.Get("daily_budget") != "" || w.Form.Get("is_adset_budget_sharing_enabled") != "false" {
		t.Fatalf("campaign without a budget: %v", w.Form)
	}
	if r = callMeta(t, s, "create_campaign", `{"adAccountId":"act_2","name":"Tokyo","objective":"OUTCOME_AWARENESS","dailyBudget":1500}`); r.IsError {
		t.Fatal(r.Text)
	}
	if w := last(); w.Path != "/act_2/campaigns" || w.Form.Get("daily_budget") != "1500" {
		t.Fatalf("JPY budget: %v", w.Form)
	}

	// Ad sets: the budget goes where the campaign says.
	f.reset()
	if r = callMeta(t, s, "create_ad_set", `{"campaignId":"C1","name":"x","optimizationGoal":"LINK_CLICKS","targeting":{"geo_locations":{"countries":["FR"]}},"dailyBudget":10}`); !r.IsError || !strings.Contains(r.Text, "carries the budget") {
		t.Fatalf("ad set budget in a campaign budget: %s", r.Text)
	}
	if r = callMeta(t, s, "create_ad_set", `{"campaignId":"C2","name":"x","optimizationGoal":"LINK_CLICKS","targeting":{"geo_locations":{"countries":["FR"]}}}`); !r.IsError || !strings.Contains(r.Text, "dailyBudget is required") {
		t.Fatalf("ad set without its budget: %s", r.Text)
	}
	if len(f.writes()) != 0 {
		t.Fatalf("refused ad sets reached Meta: %+v", f.writes())
	}
	if r = callMeta(t, s, "create_ad_set", `{"campaignId":"C2","name":"France 25-45","optimizationGoal":"LINK_CLICKS","targeting":{"geo_locations":{"countries":["FR"]},"age_min":25},"dailyBudget":"10,50","bidAmount":0.8,"status":"ACTIVE"}`); r.IsError || !strings.Contains(r.Text, "PAUSED") {
		t.Fatalf("create_ad_set: %s", r.Text)
	}
	if w := last(); w.Path != "/act_1/adsets" || w.Form.Get("status") != "PAUSED" || w.Form.Get("daily_budget") != "1050" || w.Form.Get("bid_amount") != "80" || w.Form.Get("billing_event") != "IMPRESSIONS" || w.Form.Get("targeting") != `{"age_min":25,"geo_locations":{"countries":["FR"]}}` {
		t.Fatalf("create_ad_set request: %v", w.Form)
	}

	if r = callMeta(t, s, "create_creative", `{"name":"Bread ad","pageId":"111","link":"https://acme.example","message":"Fresh every morning","headline":"Acme","imageHash":"abc123hash","callToAction":"shop_now"}`); r.IsError {
		t.Fatalf("create_creative: %s", r.Text)
	}
	var spec map[string]any
	if err := json.Unmarshal([]byte(last().Form.Get("object_story_spec")), &spec); err != nil || spec["page_id"] != "111" {
		t.Fatalf("object_story_spec: %v %v", spec, err)
	}
	ld, _ := spec["link_data"].(map[string]any)
	if ld["link"] != "https://acme.example" || ld["image_hash"] != "abc123hash" || ld["name"] != "Acme" || ld["call_to_action"].(map[string]any)["type"] != "SHOP_NOW" {
		t.Fatalf("link_data: %v", ld)
	}
	if r = callMeta(t, s, "create_ad", `{"adSetId":"AS2","name":"Ad 1","creativeId":"CR9","status":"ACTIVE"}`); r.IsError || !strings.Contains(r.Text, "PAUSED") {
		t.Fatalf("create_ad: %s", r.Text)
	}
	if w := last(); w.Path != "/act_1/ads" || w.Form.Get("status") != "PAUSED" || w.Form.Get("creative") != `{"creative_id":"CR9"}` {
		t.Fatalf("create_ad request: %v", w.Form)
	}
	if r = callMeta(t, s, "duplicate", `{"type":"campaign","id":"C1","deepCopy":true,"renameSuffix":" - copy"}`); r.IsError || !strings.Contains(r.Text, "C1copy, PAUSED") {
		t.Fatalf("duplicate: %s", r.Text)
	}
	if w := last(); w.Form.Get("status_option") != "PAUSED" || w.Form.Get("deep_copy") != "true" {
		t.Fatalf("duplicate request: %v", w.Form)
	}
	if r = callMeta(t, s, "create_custom_audience", `{"kind":"lookalike","name":"LAL 1%","originAudienceId":"C2","ratio":0.01,"country":"fr"}`); r.IsError {
		t.Fatalf("lookalike: %s", r.Text)
	}
	if w := last(); w.Form.Get("subtype") != "LOOKALIKE" || w.Form.Get("lookalike_spec") != `{"country":"FR","ratio":0.01}` {
		t.Fatalf("lookalike request: %v", w.Form)
	}

	// No create tool takes a status.
	c, _ := Get("meta_ads")
	for _, tl := range c.Tools(Config{}) {
		if strings.HasPrefix(tl.Name, "create_") && strings.Contains(string(tl.InputSchema), `"status"`) {
			t.Fatalf("%s exposes a status", tl.Name)
		}
	}
}

func TestMetaAdsActivation(t *testing.T) {
	f, s := openMetaAds(t, Config{})
	// No budget, no activation.
	for _, args := range []string{`{"campaignId":"C1"}`, `{"campaignId":"C1","dailyBudget":0}`, `{"campaignId":"C1","dailyBudget":"lots"}`} {
		if r := callMeta(t, s, "activate_campaign", args); !r.IsError {
			t.Fatalf("%s must be refused: %s", args, r.Text)
		}
	}
	if r := callMeta(t, s, "activate_ad_set", `{"adSetId":"AS2"}`); !r.IsError || !strings.Contains(r.Text, "dailyBudget is required") {
		t.Fatalf("activate_ad_set without a budget: %s", r.Text)
	}
	if len(f.writes()) != 0 {
		t.Fatalf("an activation without a budget reached Meta: %+v", f.writes())
	}
	c, _ := Get("meta_ads")
	for _, tl := range c.Tools(Config{}) {
		if (tl.Name == "activate_campaign" || tl.Name == "activate_ad_set") && !strings.Contains(string(tl.InputSchema), `"required":["`+map[string]string{"activate_campaign": "campaignId", "activate_ad_set": "adSetId"}[tl.Name]+`","dailyBudget"]`) {
			t.Fatalf("%s must require dailyBudget: %s", tl.Name, tl.InputSchema)
		}
	}

	// A campaign budget: budget and status in one call on the campaign.
	r := callMeta(t, s, "activate_campaign", `{"campaignId":"C1","dailyBudget":30}`)
	w := f.writes()
	if r.IsError || len(w) != 1 || w[0].Path != "/C1" || w[0].Form.Get("daily_budget") != "3000" || w[0].Form.Get("status") != "ACTIVE" || !strings.Contains(r.Text, "30.00 EUR (was 10.00 EUR)") || !strings.Contains(r.Text, "Still paused under it: 1 of 1 ad sets, 1 of 1 ads") {
		t.Fatalf("campaign budget: %s / %+v", r.Text, w)
	}

	// Ad set budgets, one ad set: its budget first, then the campaign on.
	f.reset()
	r = callMeta(t, s, "activate_campaign", `{"campaignId":"C2","dailyBudget":12}`)
	w = f.writes()
	if r.IsError || len(w) != 2 || w[0].Path != "/AS2" || w[0].Form.Get("daily_budget") != "1200" || w[0].Form.Get("status") != "" || w[1].Path != "/C2" || w[1].Form.Get("status") != "ACTIVE" || w[1].Form.Get("daily_budget") != "" {
		t.Fatalf("ad set budget: %s / %+v", r.Text, w)
	}

	// Several ad sets: which one must be said.
	f.reset()
	if r = callMeta(t, s, "activate_campaign", `{"campaignId":"C3","dailyBudget":12}`); !r.IsError || !strings.Contains(r.Text, "AS3a") || len(f.writes()) != 0 {
		t.Fatalf("several ad sets: %s", r.Text)
	}
	if r = callMeta(t, s, "activate_campaign", `{"campaignId":"C3","dailyBudget":12,"adSetId":"AS3b"}`); r.IsError {
		t.Fatal(r.Text)
	}
	if w = f.writes(); len(w) != 2 || w[0].Path != "/AS3b" || w[0].Form.Get("daily_budget") != "1200" || w[1].Path != "/C3" {
		t.Fatalf("named ad set: %+v", w)
	}

	// A lifetime budget is not activated with a daily one.
	f.reset()
	if r = callMeta(t, s, "activate_campaign", `{"campaignId":"C4","dailyBudget":12}`); !r.IsError || !strings.Contains(r.Text, "lifetime budget (500.00 EUR)") || len(f.writes()) != 0 {
		t.Fatalf("lifetime budget: %s", r.Text)
	}

	// In yen, no hundredths.
	f.reset()
	if r = callMeta(t, s, "activate_campaign", `{"campaignId":"CJ","dailyBudget":1500}`); r.IsError || f.writes()[0].Form.Get("daily_budget") != "1500" || !strings.Contains(r.Text, "1500 JPY (was 800 JPY)") {
		t.Fatalf("JPY: %s / %+v", r.Text, f.writes())
	}

	// An ad set in a campaign budget: the campaign's budget, then the ad set on.
	f.reset()
	r = callMeta(t, s, "activate_ad_set", `{"adSetId":"AS1","dailyBudget":40}`)
	w = f.writes()
	if r.IsError || len(w) != 2 || w[0].Path != "/C1" || w[0].Form.Get("daily_budget") != "4000" || w[0].Form.Get("status") != "" || w[1].Path != "/AS1" || w[1].Form.Get("status") != "ACTIVE" || !strings.Contains(r.Text, "campaign \"Campaign C1\" is PAUSED") {
		t.Fatalf("ad set in a campaign budget: %s / %+v", r.Text, w)
	}
	// An ad set with its own budget: both in one call.
	f.reset()
	r = callMeta(t, s, "activate_ad_set", `{"adSetId":"AS2","dailyBudget":8.5}`)
	w = f.writes()
	if r.IsError || len(w) != 1 || w[0].Path != "/AS2" || w[0].Form.Get("daily_budget") != "850" || w[0].Form.Get("status") != "ACTIVE" || !strings.Contains(r.Text, "8.50 EUR (was 5.00 EUR)") {
		t.Fatalf("ad set budget: %s / %+v", r.Text, w)
	}
	f.reset()
	if r = callMeta(t, s, "activate_ad", `{"adId":"AD1"}`); r.IsError || f.writes()[0].Form.Get("status") != "ACTIVE" || !strings.Contains(r.Text, "activate_ad_set") {
		t.Fatalf("activate_ad: %s", r.Text)
	}
}

func TestMetaAdsUpdatesAndReads(t *testing.T) {
	f, s := openMetaAds(t, Config{"defaultAdAccountId": "act_1"})
	r := callMeta(t, s, "update_budget", `{"campaignId":"C1","dailyBudget":12.5}`)
	if r.IsError || !strings.Contains(r.Text, "daily budget 10.00 EUR → 12.50 EUR") || f.writes()[0].Form.Get("daily_budget") != "1250" {
		t.Fatalf("update_budget: %s", r.Text)
	}
	f.reset()
	if r = callMeta(t, s, "update_budget", `{"adSetId":"AS1","dailyBudget":5}`); !r.IsError || !strings.Contains(r.Text, "campaign carries the budget") {
		t.Fatalf("budget on an ad set of a campaign budget: %s", r.Text)
	}
	if r = callMeta(t, s, "update_budget", `{"campaignId":"C4","dailyBudget":5}`); !r.IsError || !strings.Contains(r.Text, "give lifetimeBudget") {
		t.Fatalf("daily on a lifetime budget: %s", r.Text)
	}
	if r = callMeta(t, s, "update_budget", `{"campaignId":"C1","spendCap":0}`); r.IsError || f.writes()[0].Form.Get("spend_cap") != "922337203685478" {
		t.Fatalf("remove the spending cap: %s", r.Text)
	}
	f.reset()
	for _, args := range []string{`{"campaignId":"C1","fields":{"daily_budget":100}}`, `{"campaignId":"C1","fields":{"status":"ACTIVE"}}`, `{"campaignId":"C1","fields":{"status":"PAUSED"}}`, `{"campaignId":"C1","fields":{"spend_cap":1}}`, `{"campaignId":"C1","fields":{"promoted_object":"{\"status\":\"ACTIVE\"}"}}`} {
		if r = callMeta(t, s, "update_campaign", args); !r.IsError {
			t.Fatalf("%s must be refused: %s", args, r.Text)
		}
	}
	if len(f.writes()) != 0 {
		t.Fatalf("a refused update reached Meta: %+v", f.writes())
	}
	if r = callMeta(t, s, "update_campaign", `{"campaignId":"C1","name":"Summer 2","fields":{"bid_strategy":"COST_CAP"}}`); r.IsError || f.writes()[0].Form.Get("name") != "Summer 2" || f.writes()[0].Form.Get("bid_strategy") != "COST_CAP" {
		t.Fatalf("update_campaign: %s", r.Text)
	}
	f.reset()
	if r = callMeta(t, s, "update_ad_set", `{"adSetId":"AS2","bidAmount":1.5,"targeting":{"geo_locations":{"countries":["BE"]}}}`); r.IsError || f.writes()[0].Form.Get("bid_amount") != "150" {
		t.Fatalf("update_ad_set: %s / %v", r.Text, f.writes())
	}
	f.reset()
	if r = callMeta(t, s, "pause_campaign", `{"campaignId":"C1"}`); r.IsError || f.writes()[0].Form.Get("status") != "PAUSED" {
		t.Fatalf("pause: %s", r.Text)
	}
	f.reset()
	if r = callMeta(t, s, "delete_campaign", `{"campaignId":"C1","archive":true}`); r.IsError || f.writes()[0].Form.Get("status") != "ARCHIVED" {
		t.Fatalf("archive: %s", r.Text)
	}
	f.reset()
	if r = callMeta(t, s, "delete_campaign", `{"campaignId":"C1"}`); r.IsError || f.writes()[0].Method != "DELETE" {
		t.Fatalf("delete: %s", r.Text)
	}

	// Reads: amounts in the account currency.
	if r = callMeta(t, s, "list_campaigns", `{"statuses":["active","paused"]}`); r.IsError || !strings.Contains(r.Text, "25.50 EUR") || !strings.Contains(r.Text, "Amounts are in EUR") {
		t.Fatalf("list_campaigns: %s", r.Text)
	}
	if r = callMeta(t, s, "list_ad_accounts", `{}`); r.IsError || !strings.Contains(r.Text, "1234.56 EUR") || !strings.Contains(r.Text, "DISABLED") || !strings.Contains(r.Text, "5000 JPY") {
		t.Fatalf("list_ad_accounts: %s", r.Text)
	}
	if r = callMeta(t, s, "get_campaign", `{"campaignId":"C1"}`); r.IsError || !strings.Contains(r.Text, `"daily_budget": "10.00 EUR"`) {
		t.Fatalf("get_campaign: %s", r.Text)
	}
	if r = callMeta(t, s, "targeting_search", `{"type":"location","q":"Paris","locationTypes":["city"]}`); r.IsError || !strings.Contains(r.Text, "2988507") {
		t.Fatalf("targeting_search: %s", r.Text)
	}
}

func TestMetaAdsInsights(t *testing.T) {
	fastMetaPolling(t, time.Second)
	f, s := openMetaAds(t, Config{"defaultAdAccountId": "act_1"})
	r := callMeta(t, s, "insights", `{"level":"campaign","since":"2026-09-12","until":"2026-10-11"}`)
	if r.IsError || !strings.Contains(r.Text, "link_click: 12; purchase: 3") || !strings.Contains(r.Text, "45.10") {
		t.Fatalf("insights: %s", r.Text)
	}
	q := f.all()[len(f.all())-1].Query
	if q.Get("level") != "campaign" || !strings.HasPrefix(q.Get("fields"), "campaign_id,campaign_name,spend,") || q.Get("time_range") != `{"since":"2026-09-12","until":"2026-10-11"}` {
		t.Fatalf("insights query: %v", q)
	}
	if !strings.HasPrefix(r.Text, "| date_start | date_stop | campaign_id | campaign_name |") {
		t.Fatalf("identifying columns first: %s", r.Text)
	}
	// Too much data for one call: the same report as a job, polled.
	f.reset()
	r = callMeta(t, s, "insights", `{"breakdowns":["hourly_stats_aggregated_by_advertiser_time_zone"],"datePreset":"yesterday"}`)
	if r.IsError || !strings.Contains(r.Text, "Report 6001") || !strings.Contains(r.Text, "09:00:00 - 09:59:59") {
		t.Fatalf("async insights: %s", r.Text)
	}
	var posted bool
	for _, w := range f.writes() {
		posted = posted || (w.Path == "/act_1/insights" && w.Form.Get("date_preset") == "yesterday")
	}
	if !posted {
		t.Fatalf("the report job: %+v", f.writes())
	}
	if r = callMeta(t, s, "insights", `{"since":"2026-10-01"}`); !r.IsError {
		t.Fatalf("since without until must be refused: %s", r.Text)
	}
}

func TestMetaAdsAllowList(t *testing.T) {
	f, s := openMetaAds(t, Config{"adAccountIds": "1"})
	if r := callMeta(t, s, "list_ad_accounts", `{}`); r.IsError || strings.Contains(r.Text, "act_2") {
		t.Fatalf("list_ad_accounts: %s", r.Text)
	}
	// The only allowed account is the default.
	if r := callMeta(t, s, "create_campaign", `{"name":"x","objective":"OUTCOME_TRAFFIC"}`); r.IsError || f.writes()[0].Path != "/act_1/campaigns" {
		t.Fatalf("default account: %s", r.Text)
	}
	f.reset()
	for _, c := range []struct{ tool, args string }{
		{"create_campaign", `{"adAccountId":"act_2","name":"x","objective":"OUTCOME_TRAFFIC"}`},
		{"get_campaign", `{"campaignId":"C8"}`},
		{"activate_campaign", `{"campaignId":"C8","dailyBudget":10}`},
		{"update_budget", `{"campaignId":"C8","dailyBudget":10}`},
		{"pause_campaign", `{"campaignId":"C8"}`},
		{"insights", `{"objectId":"C8"}`},
		{"insights", `{"objectId":"act_2"}`},
		{"api_request", `{"path":"/act_2/campaigns"}`},
		{"api_request", `{"path":"/C8/insights"}`},
	} {
		if r := callMeta(t, s, c.tool, c.args); !r.IsError || !strings.Contains(r.Text, "act_2") {
			t.Fatalf("%s %s must be refused: %s", c.tool, c.args, r.Text)
		}
	}
	if len(f.writes()) != 0 {
		t.Fatalf("a refused account was written to: %+v", f.writes())
	}
}

func TestMetaAdsUploadImage(t *testing.T) {
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/page.html" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>"))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG fake image"))
	}))
	defer img.Close()
	_, s := openMetaAds(t, Config{"defaultAdAccountId": "act_1"})
	// The image must be at an https URL.
	if r := callMeta(t, s, "upload_image", `{"url":"`+img.URL+`/bread.png"}`); !r.IsError {
		t.Fatalf("an http image must be refused: %s", r.Text)
	}
	// The image is fetched through the session's dialer: give it one that
	// trusts the TLS test server.
	tls := httptest.NewTLSServer(img.Config.Handler)
	defer tls.Close()
	s.(*metaAdsSession).g.h.g = tlsDialer{Guard: &netguard.Guard{AllowPrivate: true}, tr: tls.Client().Transport.(*http.Transport)}
	r := callMeta(t, s, "upload_image", `{"url":"`+tls.URL+`/bread.png"}`)
	if r.IsError || !strings.Contains(r.Text, "abc123hash") || !strings.Contains(r.Text, `"bread.png"`) {
		t.Fatalf("upload_image: %s", r.Text)
	}
	if r = callMeta(t, s, "upload_image", `{"url":"`+tls.URL+`/page.html"}`); !r.IsError || !strings.Contains(r.Text, "does not serve an image") {
		t.Fatalf("not an image: %s", r.Text)
	}
}

// tlsDialer is the guard with the transport of a TLS test server.
type tlsDialer struct {
	*netguard.Guard
	tr *http.Transport
}

func (d tlsDialer) Transport() *http.Transport { return d.tr }
