package httpapi

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// Environment URLs expire after the environment's lifetime; the dashboard
// renews an expired one on its own.
func TestURLLifetime(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}
	ctx := context.Background()

	code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": "ttl@lindqvist.dev", "name": "Ttl", "password": "correct horse"})
	if code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}
	_, out = c.do("GET", "/v1/me", nil)
	c.org = out["orgs"].([]any)[0].(map[string]any)["id"].(string)
	userID := out["user"].(map[string]any)["id"].(string)
	code, out = c.do("POST", "/v1/environments", map[string]any{"name": "Lifetime"})
	if code != 201 {
		t.Fatalf("create env: %d %v", code, out)
	}
	env := out["environment"].(map[string]any)
	slug, envID := env["slug"].(string), env["id"].(string)
	base := "/v1/environments/" + slug
	if env["keyTtlDays"].(float64) != 90 {
		t.Fatalf("default lifetime: %v", env["keyTtlDays"])
	}

	// The first URL expires 90 days from now.
	_, out = c.do("GET", base, nil)
	if got := daysFromNow(t, out["keyExpiresAt"]); math.Abs(got-90) > 0.01 {
		t.Fatalf("keyExpiresAt: %v days", got)
	}
	firstPrefix := out["tokenPrefix"].(string)

	// Never: live URLs lose their expiry.
	code, out = c.do("PATCH", base, map[string]any{"keyTtlDays": 0})
	if code != 200 {
		t.Fatalf("patch never: %d %v", code, out)
	}
	_, out = c.do("GET", base, nil)
	if out["keyExpiresAt"] != nil {
		t.Fatalf("never: keyExpiresAt = %v", out["keyExpiresAt"])
	}

	// 30 days: re-timed from the key's creation, same key.
	code, out = c.do("PATCH", base, map[string]any{"keyTtlDays": 30})
	if code != 200 {
		t.Fatalf("patch 30: %d %v", code, out)
	}
	_, out = c.do("GET", base, nil)
	if got := daysFromNow(t, out["keyExpiresAt"]); math.Abs(got-30) > 0.01 {
		t.Fatalf("keyExpiresAt after re-time: %v days", got)
	}
	if out["tokenPrefix"].(string) != firstPrefix {
		t.Fatalf("re-timing must keep the key")
	}
	for _, bad := range []int{-1, 366} {
		if code, _ := c.do("PATCH", base, map[string]any{"keyTtlDays": bad}); code != 400 {
			t.Fatalf("lifetime %d accepted: %d", bad, code)
		}
	}

	// An expired URL is replaced when the holder opens the environment,
	// and the new token is shown once.
	key, err := st.ActiveURLKey(ctx, envID, userID)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := st.SetEnvKeyExpiry(ctx, key.ID, &past); err != nil {
		t.Fatal(err)
	}
	_, out = c.do("GET", base, nil)
	if out["tokenPrefix"].(string) == firstPrefix {
		t.Fatalf("expired key still served")
	}
	if tok, _ := out["token"].(string); tok == "" {
		t.Fatalf("fresh token must be shown once")
	}
	if got := daysFromNow(t, out["keyExpiresAt"]); math.Abs(got-30) > 0.01 {
		t.Fatalf("fresh key lifetime: %v days", got)
	}
}

func daysFromNow(t *testing.T, v any) float64 {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("expected a timestamp, got %v", v)
	}
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return time.Until(at).Hours() / 24
}
