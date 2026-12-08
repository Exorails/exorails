package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
)

// TestStartingOAuthKeepsTheAuthorizer: an admin who only starts an
// authorization on a server someone else connected does not become its
// authorizer: the grant stays the other admin's, and keeps working.
func TestStartingOAuthKeepsTheAuthorizer(t *testing.T) {
	f := newOrgFx(t)
	as := f.authServer()
	_, adaID := f.person("ada@acme.fr", "Ada Admin", model.RoleAdmin)
	bob, bobID := f.person("bob@acme.fr", "Bob Admin", model.RoleAdmin)
	ts := f.addDrive(f.env, "drive")
	f.connect(ts, adaID, "tok-ada", as.srv.URL)
	b := base(f.env) + "/tools/" + ts.ID
	if code, out := bob.do("POST", b+"/oauth/start", nil); code != 200 {
		t.Fatalf("bob starts: %d %v", code, out)
	}
	g, _ := f.st.GrantByToolServer(f.ctx, ts.ID)
	var meta map[string]any
	_ = json.Unmarshal(g.ClientMetadata, &meta)
	if g.Status != "active" || g.Actor() != adaID || meta["pending_actor"] != bobID {
		t.Fatalf("after a start alone: status %s actor %s meta %v", g.Status, g.Actor(), meta)
	}
}

// TestFinishingOAuthMakesTheStarterTheAuthorizer: completing the consent
// makes the person who started it the authorizer; someone who left the
// organization meanwhile cannot complete it.
func TestFinishingOAuthMakesTheStarterTheAuthorizer(t *testing.T) {
	f := newOrgFx(t)
	as := f.authServer()
	_, adaID := f.person("ada@acme.fr", "Ada Admin", model.RoleAdmin)
	bob, bobID := f.person("bob@acme.fr", "Bob Admin", model.RoleAdmin)
	ts := f.addDrive(f.env, "drive")
	f.connect(ts, adaID, "tok-ada", as.srv.URL)
	b := base(f.env) + "/tools/" + ts.ID
	_, out := bob.do("POST", b+"/oauth/start", nil)
	as.issue("tok-bob")
	if code := f.callback(bob, out["authorizeUrl"].(string), "c-bob"); code != 302 {
		t.Fatalf("callback: %d", code)
	}
	g, _ := f.st.GrantByToolServer(f.ctx, ts.ID)
	var meta map[string]any
	_ = json.Unmarshal(g.ClientMetadata, &meta)
	if g.Status != "active" || g.Actor() != bobID || meta["pending_actor"] != nil {
		t.Fatalf("after bob's consent: status %s actor %s meta %v", g.Status, g.Actor(), meta)
	}

	// Carl starts, leaves the organization, then completes in his browser:
	// the link is refused and the server stays Bob's.
	carl, carlID := f.person("carl@acme.fr", "Carl Admin", model.RoleAdmin)
	_, out = carl.do("POST", b+"/oauth/start", nil)
	if code, out := f.owner.do("DELETE", "/v1/team/members/"+carlID, nil); code != 200 {
		t.Fatalf("remove carl: %d %v", code, out)
	}
	as.issue("tok-carl")
	f.callback(carl, out["authorizeUrl"].(string), "c-carl")
	g, _ = f.st.GrantByToolServer(f.ctx, ts.ID)
	meta = nil
	_ = json.Unmarshal(g.ClientMetadata, &meta)
	if g.Actor() != bobID || meta["pending_actor"] != nil || g.StateHash != nil {
		t.Fatalf("after a leaver's callback: actor %s meta %v state %v", g.Actor(), meta, g.StateHash)
	}
}
