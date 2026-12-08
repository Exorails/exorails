package httpapi

import "testing"

// TestStatsDailyByToken: /v1/stats/daily exists only once
// STATS_READ_ONLY_TOKEN is set, and only for that token (X-Stats-Token); staff read
// the same stats in the admin, which stays closed to everyone else.
func TestStatsDailyByToken(t *testing.T) {
	f := newOrgFx(t)
	const q = "/v1/stats/daily?from=2026-10-01&to=2026-10-02"
	if code, _, _ := raw(t, f.app, "GET", q, nil, map[string]string{"X-Stats-Token": "anything"}); code != 404 {
		t.Fatalf("without a configured token: %d", code)
	}
	f.cfg.StatsReadOnlyToken = "stats-token-for-tests"
	for _, h := range []map[string]string{nil, {"X-Stats-Token": "wrong"}, {"X-Stats-Token": ""}} {
		if code, _, _ := raw(t, f.app, "GET", q, nil, h); code != 404 {
			t.Fatalf("%v: %d", h, code)
		}
	}
	code, out, _ := raw(t, f.app, "GET", q, nil, map[string]string{"X-Stats-Token": "stats-token-for-tests"})
	if days, _ := out["days"].([]any); code != 200 || len(days) != 2 {
		t.Fatalf("with the token: %d %v", code, out)
	}
	if code, _ := f.owner.do("GET", "/v1/admin/stats/daily?from=2026-10-01&to=2026-10-02", nil); code != 404 {
		t.Fatalf("admin stats for a non-staff owner: %d", code)
	}
}
