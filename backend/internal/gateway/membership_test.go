package gateway

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// shortMemberships makes the membership verdicts expire fast for a test.
func shortMemberships(t *testing.T, ttl time.Duration) {
	t.Helper()
	old := membershipTTL
	membershipTTL = ttl
	t.Cleanup(func() { membershipTTL = old })
}

// setOpenToAll opens or closes the fixture's environment the way the API does.
func setOpenToAll(t *testing.T, gw *Gateway, fx *fixture, open bool) {
	t.Helper()
	env := fx.env
	if err := fx.st.UpdateEnvironment(context.Background(), env.ID, store.EnvSettings{Name: env.Name, ToolPrefixMode: env.ToolPrefixMode, CallTimeoutMs: env.CallTimeoutMs,
		LogArguments: env.LogArguments, AuthPolicy: model.AuthPolicyURL, KeyTTLDays: env.KeyTTLDays, OpenToAll: &open}); err != nil {
		t.Fatal(err)
	}
	settle(t, gw, env.ID)
}

// memberWithKey adds someone to the fixture's company with a role (none:
// not in it) and gives them a URL key; it returns the person and their URL.
func memberWithKey(t *testing.T, srvURL string, fx *fixture, email, role string) (*model.User, string) {
	t.Helper()
	ctx := context.Background()
	u, err := fx.st.CreateUser(ctx, email, email, nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if role != "" {
		if err := fx.st.AddMember(ctx, fx.org.ID, u.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	tok := ids.NewEnvKeyToken()
	if _, err := fx.st.CreateEnvKey(ctx, fx.env.ID, &u.ID, "url", ids.Hash(tok), ids.Prefix(tok), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	return u, srvURL + "/e/" + fx.env.PublicID + "/" + tok
}

// The gateway refuses a person who may no longer use a restricted
// environment even when nobody revoked their key: within the verdict's life,
// with the 403 an agent can explain.
func TestGatewayRefusesWhoMayNoLongerUseTheAssistant(t *testing.T) {
	shortMemberships(t, 300*time.Millisecond)
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()
	listed, listedURL := memberWithKey(t, srv.URL, fx, "listed@lindqvist.dev", model.RoleMember)
	_, otherURL := memberWithKey(t, srv.URL, fx, "other@lindqvist.dev", model.RoleMember)
	admin, adminURL := memberWithKey(t, srv.URL, fx, "admin@lindqvist.dev", model.RoleAdmin)
	_, outsiderURL := memberWithKey(t, srv.URL, fx, "outsider@else.dev", "")

	// Open to the company: every member, not someone outside it.
	for name, url := range map[string]string{"listed": listedURL, "other": otherURL, "admin": adminURL} {
		if code, msg := postPolicy(t, url, ""); code != http.StatusOK {
			t.Fatalf("%s on an open assistant: %d %s", name, code, msg)
		}
	}
	if code, msg := postPolicy(t, outsiderURL, ""); code != http.StatusForbidden || msg != errNoLongerMember.Error() {
		t.Fatalf("someone outside the company: %d %q", code, msg)
	}

	// Reserved to a list: its people and the admins. Closing takes effect
	// at the next configuration, not when the verdicts expire.
	if err := fx.st.AddEnvMember(ctx, fx.env.ID, listed.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	setOpenToAll(t, gw, fx, false)
	if code, msg := postPolicy(t, otherURL, ""); code != http.StatusForbidden || msg != errNoLongerMember.Error() {
		t.Fatalf("a member not on the list: %d %q", code, msg)
	}
	for name, url := range map[string]string{"listed": listedURL, "admin": adminURL, "owner": fx.url} {
		if code, msg := postPolicy(t, url, ""); code != http.StatusOK {
			t.Fatalf("%s on a restricted assistant: %d %s", name, code, msg)
		}
	}

	// Taken off the list and demoted, with no key revoked: refused once the
	// verdicts expire.
	if err := fx.st.RemoveEnvMember(ctx, fx.env.ID, listed.ID); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetMemberRole(ctx, fx.org.ID, admin.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		c1, _ := postPolicy(t, listedURL, "")
		c2, _ := postPolicy(t, adminURL, "")
		if c1 == http.StatusForbidden && c2 == http.StatusForbidden {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still served after losing access: %d %d", c1, c2)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Listed again: served again once the refusal expires.
	if err := fx.st.AddEnvMember(ctx, fx.env.ID, listed.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)
	if code, msg := postPolicy(t, listedURL, ""); code != http.StatusOK {
		t.Fatalf("listed again: %d %s", code, msg)
	}
}

// A key that belongs to no one is refused on an environment reserved to a
// list, and served on one open to the company.
func TestGatewayKeyWithoutAPerson(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()
	tok := ids.NewEnvKeyToken()
	if _, err := fx.st.CreateEnvKey(ctx, fx.env.ID, nil, "url", ids.Hash(tok), ids.Prefix(tok), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	url := srv.URL + "/e/" + fx.env.PublicID + "/" + tok
	if code, msg := postPolicy(t, url, ""); code != http.StatusOK {
		t.Fatalf("open assistant: %d %s", code, msg)
	}
	setOpenToAll(t, gw, fx, false)
	if code, msg := postPolicy(t, url, ""); code != http.StatusForbidden || msg != errNoLongerMember.Error() {
		t.Fatalf("restricted assistant: %d %q", code, msg)
	}
}

// When the database cannot say, the gateway refuses with a message that
// says so, and remembers nothing.
func TestMembershipCheckFailsClosed(t *testing.T) {
	pool, st := testutil.DBConns(t, 1)
	pool.Close()
	g := &Gateway{st: st}
	user := ids.NewString()
	ec := &EnvContext{Key: model.EnvironmentKey{UserID: &user}, Env: model.Environment{ID: ids.NewString(), OrgID: ids.NewString()}, Org: model.Org{ID: ids.NewString()}}
	ec.Env.OpenToAll = true
	if err := g.checkMembership(context.Background(), ec); err != errMemberCheck {
		t.Fatalf("a failed check must refuse: %v", err)
	}
	if _, cached := memberships.Load(ec.Env.ID + "|" + user); cached {
		t.Fatal("a failed check must not be remembered")
	}
}

// Expired verdicts are swept; live ones stay.
func TestSweepMemberships(t *testing.T) {
	now := time.Now()
	memberships.Store("old|x", membershipVerdict{ok: true, exp: now.Add(-time.Second)})
	memberships.Store("live|x", membershipVerdict{ok: true, exp: now.Add(time.Minute)})
	sweepMemberships(now)
	if _, ok := memberships.Load("old|x"); ok {
		t.Fatal("an expired verdict was kept")
	}
	if _, ok := memberships.Load("live|x"); !ok {
		t.Fatal("a live verdict was dropped")
	}
	memberships.Delete("live|x")
}
