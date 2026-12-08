package httpapi

import (
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
)

// TestEnvListCountsWhoMayUse (R30): each gateway of GET
// /v1/environments carries peopleCount, who may ask it by the access rule,
// the number its header shows (the environment view's peopleCount): on one
// reserved to a list, the owners and admins with the people listed; on one
// open to all, the whole company, never a deleted account whose membership
// row stayed. membersCount stays the list's size.
func TestEnvListCountsWhoMayUse(t *testing.T) {
	f := newOrgFx(t)
	_, adamID := f.person("adam@acme.fr", "Adam Admin", model.RoleAdmin)
	_, melID := f.person("mel@acme.fr", "Mel Member", model.RoleMember)
	_, ottoID := f.person("otto@acme.fr", "Otto Off The List", model.RoleMember)
	_, zoeID := f.person("zoe@acme.fr", "Zoé Deleted", model.RoleMember)
	if code, out := f.owner.do("PATCH", base(f.env), map[string]any{"openToAll": false}); code != 200 {
		t.Fatalf("close: %d %v", code, out)
	}
	if code, out := f.owner.do("POST", base(f.env)+"/members", map[string]any{"email": "mel@acme.fr"}); code != 200 {
		t.Fatalf("list mel: %d %v", code, out)
	}
	open := f.newEnv("Accounting")
	// An account deleted while its membership row stayed may ask nothing.
	f.exec(`update users set deleted_at = now() where id = $1`, zoeID)

	may := func(env *model.Environment) int {
		t.Helper()
		n := 0
		for _, id := range []string{f.ownerID, adamID, melID, ottoID, zoeID} {
			if ok, err := f.st.MayUseEnv(f.ctx, f.org.ID, env.ID, id); err != nil {
				t.Fatal(err)
			} else if ok {
				n++
			}
		}
		return n
	}
	if may(f.env) != 3 || may(open) != 4 {
		t.Fatalf("setup: %d may ask the reserved one, %d the open one", may(f.env), may(open))
	}

	code, out := f.owner.do("GET", "/v1/environments", nil)
	if code != 200 {
		t.Fatalf("list: %d %v", code, out)
	}
	seen := 0
	for _, row := range out["environments"].([]any) {
		e := row.(map[string]any)
		var env *model.Environment
		switch e["slug"] {
		case f.env.Slug:
			env = f.env
		case open.Slug:
			env = open
		default:
			continue
		}
		seen++
		_, view := f.owner.do("GET", base(env), nil)
		if e["peopleCount"] != float64(may(env)) || e["peopleCount"] != view["peopleCount"] {
			t.Fatalf("%s: the card counts %v, the header %v, %d may ask", env.Name, e["peopleCount"], view["peopleCount"], may(env))
		}
		if env == f.env && e["membersCount"] != float64(1) {
			t.Fatalf("%s: membersCount %v, the list holds one person", env.Name, e["membersCount"])
		}
	}
	if seen != 2 {
		t.Fatalf("the list holds %d of the two assistants: %v", seen, out["environments"])
	}
}
