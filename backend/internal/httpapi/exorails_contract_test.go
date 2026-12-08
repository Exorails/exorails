package httpapi

import (
	"context"
	"testing"
	"time"
)

// TestExorailsAPIContract pins what the console of Exorails reads that
// changed with the fork from Clemali: the currencies (config, plans, usage
// and the org), the activity of the gateways, and the routes of the
// assistant that are gone.
func TestExorailsAPIContract(t *testing.T) {
	f := newOrgFx(t)
	has := func(what string, v any, keys ...string) map[string]any {
		t.Helper()
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("%s is not an object: %v", what, v)
		}
		for _, k := range keys {
			if _, ok := m[k]; !ok {
				t.Fatalf("%s lacks %q: %v", what, k, m)
			}
		}
		return m
	}
	lacks := func(what string, m map[string]any, keys ...string) {
		t.Helper()
		for _, k := range keys {
			if _, ok := m[k]; ok {
				t.Fatalf("%s still has %q: %v", what, k, m)
			}
		}
	}

	_, cfg := f.owner.do("GET", "/v1/config", nil)
	has("/v1/config", cfg, "currency", "currencies", "stripe", "mcpUrl")
	lacks("/v1/config", cfg, "assistant", "slack", "teams")
	if cur := cfg["currencies"].([]any); len(cur) != 2 || cur[0] != "eur" || cur[1] != "usd" || cfg["currency"] != "eur" {
		t.Fatalf("currencies: %v %v", cfg["currency"], cur)
	}

	_, plans := f.owner.do("GET", "/v1/plans", nil)
	has("/v1/plans", plans, "plans", "currency", "currencies")
	codes := []string{}
	for _, p := range plans["plans"].([]any) {
		m := has("a plan", p, "code", "baseCentsMonthly", "baseCentsYearly", "includedCalls", "blockCents", "includedSeats", "extraSeatCents", "maxEnvs", "maxToolsPerEnv", "maxSkillsPerEnv", "features")
		lacks("a plan", m, "maxKnowledgeDocs", "maxKnowledgeChunks", "knowledgeSyncMinutes")
		lacks("a plan's features", m["features"].(map[string]any), "actions", "ocr")
		codes = append(codes, m["code"].(string))
	}
	if len(codes) != 4 || codes[1] != "pro" {
		t.Fatalf("public plans: %v (Pro is public again)", codes)
	}

	_, usage := f.owner.do("GET", "/v1/usage", nil)
	u := has("/v1/usage", usage, "currency", "calls", "included", "limits")
	lacks("/v1/usage", u, "knowledgeDocs", "knowledgeChunks", "knowledgeOverLimitSince", "knowledgeTrimAt")
	if u["currency"] != "eur" {
		t.Fatalf("usage currency: %v", u["currency"])
	}
	_, org := f.owner.do("GET", "/v1/org", nil)
	o := has("/v1/org's org", org["org"], "billingCurrency", "planCode")
	lacks("/v1/org's org", o, "conversationRetentionDays", "joinDomain")

	// The activity of the week, from the daily rollups.
	f.exec(`insert into env_daily_stats (env_id, day, calls, errors) values ($1, $2::date, 12, 2)`, f.env.ID, time.Now().UTC())
	code, act := f.owner.do("GET", "/v1/activity", nil)
	if code != 200 {
		t.Fatalf("activity: %d %v", code, act)
	}
	week := has("the activity's week", act["week"], "calls", "errors", "envs")
	days := act["days"].([]any)
	if week["calls"] != float64(12) || week["errors"] != float64(2) || week["envs"] != float64(1) || len(days) != 7 ||
		has("a day", days[6], "day", "n")["n"] != float64(12) || act["members"] != float64(1) {
		t.Fatalf("activity: %v", act)
	}

	// The gateway's own view and the list: no assistant fields.
	_, env := f.owner.do("GET", base(f.env), nil)
	lacks("the gateway view", env, "behaviour", "starters")
	e := has("the gateway view's environment", env["environment"], "openToAll", "publicId")
	lacks("the gateway view's environment", e, "audience", "avatar", "instructions", "starters", "behaviour")
	_, list := f.owner.do("GET", "/v1/environments", nil)
	row := has("a gateway of the list", list["environments"].([]any)[0], "openToAll", "membersCount", "peopleCount", "calls30d")
	lacks("a gateway of the list", row, "audience", "avatar", "questions30d")

	// What only the assistant had is gone.
	for _, r := range []struct{ method, path string }{
		{"GET", "/v1/assistants"},
		{"GET", base(f.env) + "/conversations"},
		{"POST", base(f.env) + "/files"},
		{"POST", base(f.env) + "/transcribe"},
		{"GET", base(f.env) + "/overview"},
		{"GET", base(f.env) + "/bots"},
		{"GET", base(f.env) + "/knowledge/accounts"},
		{"GET", "/v1/files/00000000-0000-0000-0000-000000000000"},
		{"POST", "/v1/bots/slack/events"},
	} {
		if code, _ := f.owner.do(r.method, r.path, map[string]any{}); code != 404 {
			t.Errorf("%s %s: %d, want 404", r.method, r.path, code)
		}
	}

	// A server's options never take "scoped".
	ts := f.addDrive(f.env, "drive")
	code, out := f.owner.do("PATCH", base(f.env)+"/tools/"+ts.ID, map[string]any{"connectorConfig": map[string]any{"scoped": true}})
	if code != 200 {
		t.Fatalf("options with scoped: %d %v", code, out)
	}
	if opts := out["tool"].(map[string]any)["connectorConfig"].(map[string]any); opts["scoped"] != nil {
		t.Fatalf("scoped was stored: %v", opts)
	}
	var stored []byte
	if err := f.pool.QueryRow(context.Background(), `select connector_config from tool_servers where id = $1`, ts.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != `{"readOnly": true}` {
		t.Fatalf("stored options: %s", stored)
	}
}
