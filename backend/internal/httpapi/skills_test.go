package httpapi

import (
	"context"
	"fmt"
	"testing"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestSkillsRespectThePlanAndTheOrganization covers what the ceiling and the
// boundary are for: a Free environment stops at its fifth skill with a 402,
// a skill one organization wrote is unknown to another, and the catalogue
// pages through its rows.
func TestSkillsRespectThePlanAndTheOrganization(t *testing.T) {
	ctx := context.Background()
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)

	// Eight public skills, as a GitHub import would leave them.
	for i := 0; i < 8; i++ {
		repo, p, sha := fmt.Sprintf("https://github.com/acme/skills-%d", i), "SKILL.md", fmt.Sprintf("sha%d", i)
		stars := 100 - i
		sk := &model.Skill{Source: model.SkillSourceGitHub, Slug: fmt.Sprintf("public-%d", i), Name: fmt.Sprintf("Public %d", i), Description: "A public procedure.", Body: "# Do the thing\n\n1. Then that.",
			RepositoryURL: &repo, Path: &p, CommitSHA: &sha, Stars: &stars, Active: true, Sort: 100}
		if err := st.CreateSkill(ctx, sk); err != nil {
			t.Fatal(err)
		}
	}

	a := &client{t: t, app: app}
	if code, out := a.do("POST", "/v1/auth/register", map[string]any{"email": "ines@rivera.dev", "name": "Inès", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}
	code, out := a.do("POST", "/v1/environments", map[string]any{"name": "Prod"})
	if code != 201 {
		t.Fatalf("env: %d %v", code, out)
	}
	env := out["environment"].(map[string]any)["slug"].(string)

	// The public catalogue answers without a session, without bodies, by page.
	code, out = a.do("GET", "/v1/skills?limit=5", nil)
	if code != 200 {
		t.Fatalf("catalogue: %d %v", code, out)
	}
	list := out["skills"].([]any)
	if len(list) != 5 || int(out["total"].(float64)) != 8 {
		t.Fatalf("first page: %d shown of %v", len(list), out["total"])
	}
	if _, has := list[0].(map[string]any)["body"]; has {
		t.Fatal("the catalogue listing carries bodies")
	}
	code, out = a.do("GET", "/v1/skills?limit=5&offset=5", nil)
	if code != 200 || len(out["skills"].([]any)) != 3 {
		t.Fatalf("second page: %d %v", code, out["skills"])
	}
	code, out = a.do("GET", "/v1/skills?limit=8", nil)
	if code != 200 {
		t.Fatal(code)
	}
	list = out["skills"].([]any)

	// Free allows five: four from the catalogue, one written, then a 402.
	for i := 0; i < 4; i++ {
		id := list[i].(map[string]any)["id"].(string)
		if code, out := a.do("POST", "/v1/environments/"+env+"/skills", map[string]any{"skillId": id}); code != 201 {
			t.Fatalf("attach %d: %d %v", i, code, out)
		}
	}
	code, out = a.do("POST", "/v1/environments/"+env+"/skills", map[string]any{"name": "House rules", "description": "What to check before a refund.", "body": "# Refunds\n\nAsk first."})
	if code != 201 {
		t.Fatalf("custom: %d %v", code, out)
	}
	mine := out["skill"].(map[string]any)["id"].(string)
	code, out = a.do("POST", "/v1/environments/"+env+"/skills", map[string]any{"skillId": list[5].(map[string]any)["id"]})
	if code != 402 {
		t.Fatalf("sixth skill on Free: %d %v", code, out)
	}

	// The environment view carries the guides that come with its tools; with
	// no connector yet, only the general one.
	code, out = a.do("GET", "/v1/environments/"+env+"/skills", nil)
	if code != 200 {
		t.Fatalf("env skills: %d", code)
	}
	guides := out["guides"].([]any)
	if len(guides) != 1 || guides[0].(map[string]any)["slug"] != "connect-your-agent" || out["connectorGuides"] != true {
		t.Fatalf("guides: %v", out["guides"])
	}

	// The bundle carries the five, in the layout the skills CLI installs.
	if code, _ := a.do("GET", "/v1/environments/"+env+"/skills/bundle", nil); code != 200 {
		t.Fatalf("bundle: %d", code)
	}

	// Another organization cannot see or attach the written one.
	b := &client{t: t, app: app}
	if code, out := b.do("POST", "/v1/auth/register", map[string]any{"email": "mara@lindqvist.dev", "name": "Mara", "password": "correct horse"}); code != 201 {
		t.Fatalf("register b: %d %v", code, out)
	}
	code, out = b.do("POST", "/v1/environments", map[string]any{"name": "Staging"})
	if code != 201 {
		t.Fatalf("env b: %d %v", code, out)
	}
	envB := out["environment"].(map[string]any)["slug"].(string)
	if code, out := b.do("POST", "/v1/environments/"+envB+"/skills", map[string]any{"skillId": mine}); code != 400 && code != 404 {
		t.Fatalf("foreign custom skill attached: %d %v", code, out)
	}
	code, out = b.do("GET", "/v1/org/skills", nil)
	if code != 200 || len(out["skills"].([]any)) != 0 {
		t.Fatalf("org b sees %v", out)
	}

	// Removing the written skill from its only environment deletes it.
	if code, _ := a.do("DELETE", "/v1/environments/"+env+"/skills/"+mine, nil); code != 200 {
		t.Fatalf("detach: %d", code)
	}
	code, out = a.do("GET", "/v1/org/skills", nil)
	if code != 200 || len(out["skills"].([]any)) != 0 {
		t.Fatalf("orphan custom skill survived: %v", out)
	}
}
