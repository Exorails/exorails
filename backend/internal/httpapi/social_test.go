package httpapi

import "testing"

// TestSocialConnectorsFlag: SOCIAL_CONNECTORS=staff lists and adds the
// LinkedIn, Meta and X connectors for staff only; on opens them; off hides
// them from everyone.
func TestSocialConnectorsFlag(t *testing.T) {
	f := newOrgFx(t)
	listed := func(c *client) map[string]bool {
		t.Helper()
		code, out := c.do("GET", "/v1/catalog", nil)
		if code != 200 {
			t.Fatalf("catalog: %d %v", code, out)
		}
		ids := map[string]bool{}
		for _, e := range out["catalog"].([]any) {
			ids[e.(map[string]any)["id"].(string)] = true
		}
		return ids
	}
	staff := f.staff()

	f.cfg.SocialConnectors = "staff"
	if ids := listed(f.owner); ids["x"] || ids["meta_ads"] || ids["linkedin"] || !ids["postgres"] {
		t.Fatalf("customer sees the social connectors in staff mode: %v", ids)
	}
	if ids := listed(staff); !ids["x"] || !ids["facebook"] || !ids["linkedin_ads"] {
		t.Fatalf("staff does not see them: %v", ids)
	}
	if code, out := f.owner.do("POST", base(f.env)+"/tools", map[string]any{"catalogId": "x", "connector": "x", "secretValue": `{"apiKey":"k"}`}); code != 404 {
		t.Fatalf("customer added a social connector in staff mode: %d %v", code, out)
	}

	f.cfg.SocialConnectors = "on"
	if ids := listed(f.owner); !ids["x"] || !ids["instagram"] {
		t.Fatalf("on: %v", ids)
	}

	f.cfg.SocialConnectors = "off"
	if ids := listed(staff); ids["x"] || ids["x_ads"] {
		t.Fatalf("off: %v", ids)
	}
}
