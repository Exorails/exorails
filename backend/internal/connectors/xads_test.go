package connectors

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

func openXAds(t *testing.T, f *xFake, cfg Config) *xadsSession {
	t.Helper()
	c := xadsConnector{ads: f.srv.URL, api: f.srv.URL}
	cfg, err := c.Validate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := c.Open(context.Background(), &netguard.Guard{AllowPrivate: true}, cfg, xTestSecret())
	if err != nil {
		t.Fatal(err)
	}
	s := sess.(*xadsSession)
	s.sleep = func(context.Context, time.Duration) error { return nil }
	s.poll, s.wait = time.Millisecond, time.Second
	return s
}

// xadsFake serves an ad account with one campaign and one line item whose
// state follows the PUTs it gets.
func xadsFake(t *testing.T) (*xFake, map[string]map[string]any) {
	f := newXFake(t)
	entities := map[string]map[string]any{
		"campaigns/c1":  {"id": "c1", "name": "Launch", "entity_status": "PAUSED", "daily_budget_amount_local_micro": 20000000.0, "total_budget_amount_local_micro": nil, "currency": "EUR", "funding_instrument_id": "fi1"},
		"line_items/l1": {"id": "l1", "name": "Launch FR", "campaign_id": "c1", "entity_status": "PAUSED", "objective": "ENGAGEMENTS", "currency": "EUR", "daily_budget_amount_local_micro": nil},
	}
	f.handle("GET /12/accounts", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id": "acc1", "name": "Acme", "timezone": "Europe/Paris", "approval_status": "ACCEPTED"}, {"id": "acc2", "name": "Other"}}, "next_cursor": nil})
	})
	f.handle("GET /2/users/me", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "1234567890", "username": "exorails"}})
	})
	for key := range entities {
		key := key
		f.handle("GET /12/accounts/acc1/"+key, func(w http.ResponseWriter, r *http.Request) {
			f.json(w, 200, map[string]any{"data": entities[key]})
		})
		f.handle("PUT /12/accounts/acc1/"+key, func(w http.ResponseWriter, r *http.Request) {
			for k, v := range r.URL.Query() {
				if n, err := strconv.ParseFloat(v[0], 64); err == nil && strings.HasSuffix(k, "_micro") {
					entities[key][k] = n
				} else {
					entities[key][k] = v[0]
				}
			}
			f.json(w, 200, map[string]any{"data": entities[key]})
		})
	}
	f.handle("POST /12/accounts/acc1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		d, _ := strconv.ParseFloat(q.Get("daily_budget_amount_local_micro"), 64)
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "c2", "name": q.Get("name"), "entity_status": q.Get("entity_status"), "daily_budget_amount_local_micro": d, "currency": "EUR"}})
	})
	f.handle("POST /12/accounts/acc1/line_items", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "l2", "entity_status": r.URL.Query().Get("entity_status")}})
	})
	f.handle("POST /12/batch/accounts/acc1/targeting_criteria", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data_type": "targeting_criterion", "data": []map[string]any{{"id": "tc1", "line_item_id": "l1", "targeting_type": "LOCATION", "targeting_value": "f3bfc7dc", "name": "France", "operator_type": "EQ"}}})
	})
	f.handle("POST /12/accounts/acc1/promoted_tweets", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id": "pt1", "line_item_id": "l1", "tweet_id": "11", "entity_status": "ACTIVE", "approval_status": "ACCEPTED"}}})
	})
	f.handle("GET /12/accounts/acc1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []map[string]any{entities["campaigns/c1"]}, "next_cursor": "cur2"})
	})
	return f, entities
}

func TestXAdsSpec(t *testing.T) {
	c, ok := Get("x_ads")
	if !ok {
		t.Fatal("x_ads is not registered")
	}
	sp := c.Spec()
	if sp.SecretKind != "credentials" || len(sp.SecretParts) != 4 || sp.Docs != "/docs/connectors/x" || !strings.Contains(sp.SecretParts[2].Hint, "Ads API") {
		t.Fatalf("spec: %+v", sp)
	}
	if _, err := c.Validate(Config{"defaultAccountId": "acc2", "allowedAccountIds": "acc1"}); err == nil {
		t.Fatal("a default outside the allowed accounts was accepted")
	}
	if _, err := c.Validate(Config{"allowedAccountIds": "acc1\n../x"}); err == nil {
		t.Fatal("a bad account id was accepted")
	}
	cfg, err := c.Validate(Config{"defaultAccountId": "acc1", "allowedAccountIds": "acc1, acc3", "readOnly": true})
	if err != nil || cfg["readOnly"] != nil || len(cfg["allowedAccountIds"].([]string)) != 2 {
		t.Fatalf("validate: %v %v", cfg, err)
	}
	for _, tl := range c.Tools(cfg) {
		var schema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(tl.InputSchema, &schema); err != nil {
			t.Fatalf("%s schema: %v", tl.Name, err)
		}
		// No tool takes a status: creating is paused, activating has its tools.
		if _, ok := schema.Properties["entity_status"]; ok {
			t.Errorf("%s exposes entity_status", tl.Name)
		}
		var ann map[string]any
		_ = json.Unmarshal(tl.Annotations, &ann)
		switch tl.Name {
		case "activate_campaign", "activate_line_item":
			if !xContains(schema.Required, "daily_budget") || ann["destructiveHint"] != true || !strings.Contains(tl.Description, "only when the user explicitly asked") {
				t.Errorf("%s: required %v, annotations %v", tl.Name, schema.Required, ann)
			}
		case "update_budget", "delete_campaign", "remove_targeting", "api_request":
			if ann["destructiveHint"] != true {
				t.Errorf("%s should be destructive", tl.Name)
			}
		case "list_campaigns", "stats", "audience_estimate", "targeting_options":
			if ann["readOnlyHint"] != true {
				t.Errorf("%s should be read-only", tl.Name)
			}
		}
	}
}

func TestXAdsCampaignFlow(t *testing.T) {
	f, entities := xadsFake(t)
	s := openXAds(t, f, Config{"allowedAccountIds": "acc1"})
	ctx := context.Background()

	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	facts := s.Facts()
	if facts["account"] != "@exorails" || len(facts["adAccounts"].([]string)) != 1 || facts["adAccounts"].([]string)[0] != "acc1 Acme" {
		t.Fatalf("facts: %v", facts)
	}
	res := xCall(t, s, "list_ad_accounts", `{}`)
	if res.IsError || !strings.Contains(res.Text, "| acc1 | Acme |") || strings.Contains(res.Text, "acc2") {
		t.Fatalf("accounts:\n%s", res.Text)
	}
	// The only allowed account is the default; another one is refused
	// before anything is sent.
	calls := len(f.calls)
	if res := xCall(t, s, "list_campaigns", `{"account_id":"acc2"}`); !res.IsError || !strings.Contains(res.Text, "not one of the ad accounts this connector may use") || len(f.calls) != calls {
		t.Fatalf("other account: %+v", res)
	}
	res = xCall(t, s, "list_campaigns", `{"q":"Laun"}`)
	if res.IsError || !strings.Contains(res.Text, "| c1 | Launch | PAUSED |") || !strings.Contains(res.Text, "20.00") || !strings.Contains(res.Text, `cursor="cur2"`) {
		t.Fatalf("campaigns:\n%s", res.Text)
	}

	// Created paused, whatever the call says, with the budget in micros.
	res = xCall(t, s, "create_campaign", `{"funding_instrument_id":"fi1","name":"Autumn","daily_budget":25.5,"entity_status":"ACTIVE"}`)
	if res.IsError || !strings.Contains(res.Text, `Created campaign "Autumn" (id c2), PAUSED`) || !strings.Contains(res.Text, "daily 25.50 EUR") {
		t.Fatalf("create campaign: %+v", res)
	}
	q, _ := url.ParseQuery(strings.SplitN(f.last(), "?", 2)[1])
	if q.Get("entity_status") != "PAUSED" || q.Get("daily_budget_amount_local_micro") != "25500000" || q.Get("funding_instrument_id") != "fi1" {
		t.Fatalf("create campaign query: %v", q)
	}
	res = xCall(t, s, "create_line_item", `{"campaign_id":"c2","objective":"engagements","placements":["TWITTER_TIMELINE","TWITTER_SEARCH"],"bid_strategy":"MAX","bid_amount":1.5,"end_time":"2026-11-01T00:00:00Z"}`)
	if res.IsError || !strings.Contains(res.Text, "Created line item l2 in campaign c2") || !strings.Contains(res.Text, "PAUSED") {
		t.Fatalf("create line item: %+v", res)
	}
	q, _ = url.ParseQuery(strings.SplitN(f.last(), "?", 2)[1])
	if q.Get("entity_status") != "PAUSED" || q.Get("objective") != "ENGAGEMENTS" || q.Get("placements") != "TWITTER_TIMELINE,TWITTER_SEARCH" || q.Get("bid_amount_local_micro") != "1500000" || q.Get("product_type") != "PROMOTED_TWEETS" || q.Get("start_time") == "" {
		t.Fatalf("create line item query: %v", q)
	}
	calls = len(f.calls)
	for _, bad := range []string{
		`{"campaign_id":"c2","objective":"REACH","extra":{"daily_budget_amount_local_micro":1}}`,
		`{"campaign_id":"c2","objective":"REACH","extra":{"entity_status":"ACTIVE"}}`,
		`{"campaign_id":"c2","objective":"REACH","daily_budget":50000000}`,
	} {
		if res := xCall(t, s, "create_line_item", bad); !res.IsError {
			t.Errorf("accepted: %s", bad)
		}
	}
	if len(f.calls) != calls {
		t.Fatalf("a refused create went out")
	}

	// Activation needs the daily budget; it goes with the status, in one PUT.
	if res := xCall(t, s, "activate_campaign", `{"campaign_id":"c1"}`); !res.IsError || !strings.Contains(res.Text, "daily_budget is required") {
		t.Fatalf("activate without budget: %+v", res)
	}
	if res := xCall(t, s, "activate_campaign", `{"campaign_id":"c1","daily_budget":50000000}`); !res.IsError || !strings.Contains(res.Text, "not micros") {
		t.Fatalf("activate with micros: %+v", res)
	}
	if res := xCall(t, s, "activate_campaign", `{"campaign_id":"c1","daily_budget":0}`); !res.IsError {
		t.Fatalf("activate with 0: %+v", res)
	}
	if n := f.count("PUT "); n != 0 {
		t.Fatalf("%d PUTs before a valid activation", n)
	}
	res = xCall(t, s, "activate_line_item", `{"line_item_id":"l1","daily_budget":"30"}`)
	if res.IsError || !strings.Contains(res.Text, "Activated line item l1 (Launch FR): status ACTIVE (was PAUSED)") || !strings.Contains(res.Text, "daily 30.00 EUR") || !strings.Contains(res.Text, "Its campaign c1 is PAUSED") {
		t.Fatalf("activate line item:\n%s", res.Text)
	}
	res = xCall(t, s, "activate_campaign", `{"campaign_id":"c1","daily_budget":50}`)
	if res.IsError || !strings.Contains(res.Text, "status ACTIVE (was PAUSED). Budget now daily 50.00 EUR, total none (was daily 20.00 EUR, total none)") || !strings.Contains(res.Text, "up to 50.00 EUR a day") {
		t.Fatalf("activate campaign:\n%s", res.Text)
	}
	if c := f.last(); c != "PUT /12/accounts/acc1/campaigns/c1?daily_budget_amount_local_micro=50000000&entity_status=ACTIVE" {
		t.Fatalf("activation request: %s", c)
	}

	res = xCall(t, s, "update_budget", `{"entity":"campaign","id":"c1","daily_budget":80,"total_budget":1000}`)
	if res.IsError || !strings.Contains(res.Text, "daily 80.00 EUR, total 1000.00 EUR (was daily 50.00 EUR, total none)") || !strings.Contains(res.Text, "applies now") {
		t.Fatalf("budget:\n%s", res.Text)
	}
	if c := f.last(); strings.Contains(c, "entity_status") || !strings.Contains(c, "daily_budget_amount_local_micro=80000000") || !strings.Contains(c, "total_budget_amount_local_micro=1000000000") {
		t.Fatalf("budget request: %s", c)
	}
	res = xCall(t, s, "update_line_item", `{"line_item_id":"l1","name":"Launch FR 2","bid_amount":2}`)
	if res.IsError || !strings.Contains(res.Text, "Updated line item l1: bid_amount_local_micro, name") {
		t.Fatalf("update line item: %+v", res)
	}
	if c := f.last(); strings.Contains(c, "budget") || strings.Contains(c, "entity_status") {
		t.Fatalf("update touched status or budget: %s", c)
	}
	res = xCall(t, s, "pause_campaign", `{"campaign_id":"c1"}`)
	if res.IsError || entities["campaigns/c1"]["entity_status"] != "PAUSED" || !strings.Contains(res.Text, "Paused campaign c1 (Launch): status PAUSED") {
		t.Fatalf("pause: %+v", res)
	}

	res = xCall(t, s, "add_targeting", `{"line_item_id":"l1","criteria":[{"targeting_type":"location","targeting_value":"f3bfc7dc"},{"targeting_type":"BROAD_KEYWORD","targeting_value":"mcp","operator_type":"NE"}]}`)
	if res.IsError || !strings.Contains(res.Text, "Added 2 targeting criteria") || !strings.Contains(res.Text, "| tc1 | l1 | LOCATION | f3bfc7dc | France |") {
		t.Fatalf("targeting:\n%s", res.Text)
	}
	var ops []map[string]any
	_ = json.Unmarshal([]byte(f.body("POST /12/batch/accounts/acc1/targeting_criteria")), &ops)
	if len(ops) != 2 || ops[0]["operation_type"] != "Create" || ops[1]["params"].(map[string]any)["operator_type"] != "NE" || ops[0]["params"].(map[string]any)["line_item_id"] != "l1" || ops[0]["params"].(map[string]any)["targeting_type"] != "LOCATION" {
		t.Fatalf("targeting body: %v", ops)
	}
	res = xCall(t, s, "promote_post", `{"line_item_id":"l1","post_ids":["https://x.com/exorails/status/11"]}`)
	if res.IsError || !strings.Contains(res.Text, "| pt1 | l1 | 11 |") || !strings.Contains(f.last(), "tweet_ids=11") {
		t.Fatalf("promote: %+v %s", res, f.last())
	}
}

func TestXAdsAPIRequestGuard(t *testing.T) {
	f, _ := xadsFake(t)
	f.handle("POST /12/accounts/acc1/line_items", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id": "l9"}})
	})
	f.handle("POST /12/batch/accounts/acc1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []any{}})
	})
	f.handle("GET /12/accounts/acc1/features", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []string{"AGE_TARGETING"}})
	})
	s := openXAds(t, f, Config{"allowedAccountIds": "acc1"})

	calls := len(f.calls)
	for _, bad := range []string{
		`{"method":"PUT","path":"/12/accounts/acc1/campaigns/c1","query":{"entity_status":"ACTIVE"}}`,
		`{"method":"PUT","path":"/12/accounts/acc1/line_items/l1","query":{"entity_status":"active"}}`,
		`{"method":"PUT","path":"/12/accounts/acc1/campaigns/c1","query":{"daily_budget_amount_local_micro":1000000}}`,
		`{"method":"PUT","path":"/12/accounts/acc1/campaigns/c1","query":{"name":"x","total_budget_amount_local_micro":5}}`,
		`{"method":"POST","path":"/12/batch/accounts/acc1/line_items","body":[{"operation_type":"Update","params":{"line_item_id":"l1","entity_status":"ACTIVE"}}]}`,
		`{"method":"POST","path":"/12/batch/accounts/acc1/campaigns","body":[{"operation_type":"Update","params":{"campaign_id":"c1","daily_budget_amount_local_micro":9}}]}`,
		`{"method":"POST","path":"/12/accounts/acc1/campaigns","query":{"funding_instrument_id":"fi1","name":"x","daily_budget_amount_local_micro":1}}`,
		`{"method":"POST","path":"/12/accounts/acc1/line_items","query":{"campaign_id":"c1","objective":"REACH"}}`,
		`{"method":"POST","path":"/12/batch/accounts/acc1/campaigns","body":[{"operation_type":"Create","params":{"name":"x","funding_instrument_id":"fi1"}}]}`,
		`{"method":"POST","path":"/12/accounts/acc1/campaigns","form":{"entity_status":"ACTIVE"}}`,
		`{"method":"GET","path":"https://ads-api.x.com/12/accounts"}`,
		`{"method":"GET","path":"/11/accounts"}`,
		`{"method":"GET","path":"/12/accounts/acc2/campaigns"}`,
		`{"method":"GET","path":"/12/stats/accounts/acc2"}`,
	} {
		if res := xCall(t, s, "api_request", bad); !res.IsError {
			t.Errorf("accepted: %s", bad)
		} else if strings.Contains(bad, "budget") && !strings.Contains(res.Text, "update_budget") {
			t.Errorf("refusal does not point to the dedicated tool: %s", res.Text)
		}
	}
	if len(f.calls) != calls {
		t.Fatalf("a refused request went out: %v", f.calls[calls:])
	}
	for _, ok := range []string{
		`{"method":"POST","path":"/12/accounts/acc1/line_items","query":{"campaign_id":"c1","objective":"REACH","entity_status":"PAUSED"}}`,
		`{"method":"POST","path":"/12/batch/accounts/acc1/campaigns","body":[{"operation_type":"Create","params":{"name":"x","entity_status":"DRAFT"}}]}`,
		`{"method":"PUT","path":"/12/accounts/acc1/campaigns/c1","query":{"entity_status":"PAUSED"}}`,
		`{"method":"GET","path":"/12/accounts/acc1/features"}`,
	} {
		if res := xCall(t, s, "api_request", ok); res.IsError {
			t.Errorf("refused: %s: %s", ok, res.Text)
		}
	}
	// The account listing is narrowed to the allowed accounts.
	xCall(t, s, "api_request", `{"method":"GET","path":"/12/accounts"}`)
	if c := f.last(); c != "GET /12/accounts?account_ids=acc1" {
		t.Fatalf("account listing: %s", c)
	}
}

func TestXAdsStats(t *testing.T) {
	f, _ := xadsFake(t)
	f.handle("GET /12/stats/accounts/acc1", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data_type": "stats", "time_series_length": 1, "data": []map[string]any{{"id": "c1", "id_data": []map[string]any{{"segment": nil, "metrics": map[string]any{"impressions": []int{3482}, "engagements": []int{171}, "billed_charge_local_micro": []int{12340000}, "likes": nil}}}}}})
	})
	jobLooks := 0
	f.handle("POST /12/stats/jobs/accounts/acc1", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": map[string]any{"id_str": "1120829647711653888", "status": "PROCESSING"}})
	})
	f.handle("GET /12/stats/jobs/accounts/acc1", func(w http.ResponseWriter, r *http.Request) {
		jobLooks++
		if jobLooks < 3 {
			f.json(w, 200, map[string]any{"data": []map[string]any{{"id_str": "1120829647711653888", "status": "PROCESSING"}}})
			return
		}
		f.json(w, 200, map[string]any{"data": []map[string]any{{"id_str": "1120829647711653888", "status": "SUCCESS", "url": f.srv.URL + "/files/job.json.gz"}}})
	})
	f.handle("GET /files/job.json.gz", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_ = json.NewEncoder(zw).Encode(map[string]any{
			"data": []map[string]any{{"id": "l1", "id_data": []map[string]any{
				{"segment": map[string]any{"segment_name": "France"}, "metrics": map[string]any{"impressions": []int{10, 20, 30}}},
			}}},
			"request": map[string]any{"params": map[string]any{"entity": "LINE_ITEM", "granularity": "DAY", "start_time": "2026-09-01", "end_time": "2026-10-01", "placement": "ALL_ON_TWITTER", "segmentation_type": "LOCATIONS"}},
		})
		_ = zw.Close()
		_, _ = w.Write(buf.Bytes())
	})
	s := openXAds(t, f, Config{"defaultAccountId": "acc1"})

	res := xCall(t, s, "stats", `{"entity":"CAMPAIGN","entity_ids":["c1"]}`)
	if res.IsError || !strings.Contains(res.Text, "c1: billed_charge 12.34 · engagements 171 · impressions 3,482") || strings.Contains(res.Text, "likes") {
		t.Fatalf("sync stats:\n%s", res.Text)
	}
	q, _ := url.ParseQuery(strings.SplitN(f.last(), "?", 2)[1])
	start, _ := time.Parse(time.RFC3339, q.Get("start_time"))
	end, _ := time.Parse(time.RFC3339, q.Get("end_time"))
	if end.Sub(start) != 7*24*time.Hour || end.Minute() != 0 || q.Get("metric_groups") != "ENGAGEMENT,BILLING" || q.Get("granularity") != "TOTAL" || q.Get("placement") != "ALL_ON_TWITTER" {
		t.Fatalf("sync query: %v", q)
	}

	// Beyond 7 days, or segmented: a job, polled, its gzipped file read.
	res = xCall(t, s, "stats", `{"entity":"LINE_ITEM","entity_ids":["l1"],"start_time":"2026-09-01","end_time":"2026-10-01","granularity":"DAY","segmentation_type":"LOCATIONS"}`)
	if res.IsError || !strings.Contains(res.Text, "LINE_ITEM stats, 2026-09-01 to 2026-10-01 (DAY, ALL_ON_TWITTER)") || !strings.Contains(res.Text, "l1 · France: impressions [10, 20, 30]") || jobLooks != 3 {
		t.Fatalf("async stats (%d looks):\n%s", jobLooks, res.Text)
	}
	if !xContains(f.calls, "POST /12/stats/jobs/accounts/acc1?end_time=2026-10-01&entity=LINE_ITEM&entity_ids=l1&granularity=DAY&metric_groups=ENGAGEMENT%2CBILLING&placement=ALL_ON_TWITTER&segmentation_type=LOCATIONS&start_time=2026-09-01") {
		t.Fatalf("job request: %v", f.calls)
	}
	// A job that takes longer than the tool waits is handed over.
	jobLooks = 0
	s.wait = 0
	res = xCall(t, s, "stats", `{"entity":"CAMPAIGN","entity_ids":["c1"],"start_time":"2026-08-01","end_time":"2026-10-01"}`)
	if res.IsError || !strings.Contains(res.Text, `Call stats_job with job_id="1120829647711653888"`) {
		t.Fatalf("pending job:\n%s", res.Text)
	}
	res = xCall(t, s, "stats_job", `{"job_id":"1120829647711653888"}`)
	if res.IsError || !strings.Contains(res.Text, "still processing") {
		t.Fatalf("stats_job pending: %+v", res)
	}
	jobLooks = 5
	if res = xCall(t, s, "stats_job", `{"job_id":"1120829647711653888"}`); res.IsError || !strings.Contains(res.Text, "impressions [10, 20, 30]") {
		t.Fatalf("stats_job done: %+v", res)
	}
	if res := xCall(t, s, "stats", `{"entity":"CAMPAIGN","entity_ids":["c1"],"start_time":"next week"}`); !res.IsError {
		t.Fatal("unreadable date accepted")
	}
}

func TestXAdsErrors(t *testing.T) {
	f := newXFake(t)
	f.handle("GET /12/accounts", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 403, map[string]any{"errors": []map[string]any{{"code": "UNAUTHORIZED_CLIENT_APPLICATION", "message": "The client application making this request does not have access to Twitter Ads API"}}, "request": map[string]any{"params": map[string]any{}}})
	})
	s := openXAds(t, f, nil)
	err := s.Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not approved for the Ads API") || !strings.Contains(err.Error(), "regenerate the access token") || !strings.Contains(err.Error(), "UNAUTHORIZED_CLIENT_APPLICATION") {
		t.Fatalf("not approved: %v", err)
	}
	f.handle("GET /12/accounts", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 200, map[string]any{"data": []any{}})
	})
	if err := s.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "reaches no ad account") {
		t.Fatalf("no account: %v", err)
	}
	// With no default and no account, a call says how to name one.
	if res := xCall(t, s, "list_campaigns", `{}`); !res.IsError || !strings.Contains(res.Text, "account_id is required") {
		t.Fatalf("no account id: %+v", res)
	}
	f.handle("GET /12/accounts/acc1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		f.json(w, 400, map[string]any{"errors": []map[string]any{{"code": "INVALID_PARAMETER", "message": "Expected time, got \"\" for start_time", "parameter": "start_time"}}})
	})
	res := xCall(t, s, "list_campaigns", `{"account_id":"acc1"}`)
	if !res.IsError || !strings.Contains(res.Text, `INVALID_PARAMETER: Expected time, got "" for start_time (start_time)`) {
		t.Fatalf("400: %s", res.Text)
	}
}
