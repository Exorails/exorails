package store_test

import (
	"context"
	"sort"
	"testing"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// accessFixture is a company with an owner, an admin, two members and an
// outsider, and two environments: one reserved to a list, one open to all.
type accessFixture struct {
	st                                   *store.Store
	org                                  *model.Org
	owner, admin, listed, other, outside *model.User
	restricted, open                     *model.Environment
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	_, st := testutil.DBConns(t, 2)
	ctx := context.Background()
	f := &accessFixture{st: st}
	user := func(email string) *model.User {
		u, err := st.CreateUser(ctx, email, email, nil, true, false)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	f.owner, f.admin, f.listed, f.other, f.outside = user("owner@acme.test"), user("admin@acme.test"), user("listed@acme.test"), user("other@acme.test"), user("outside@else.test")
	org, err := st.CreateOrg(ctx, "Acme", "team", f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.org = org
	for u, role := range map[*model.User]string{f.admin: model.RoleAdmin, f.listed: model.RoleMember, f.other: model.RoleMember} {
		if err := st.AddMember(ctx, org.ID, u.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	f.restricted, f.open = f.env(t, "Paie", false), f.env(t, "Tout le monde", true)
	if err := st.AddEnvMember(ctx, f.restricted.ID, f.listed.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	return f
}

// env adds an environment to the company, open to all or reserved to a list.
func (f *accessFixture) env(t *testing.T, name string, open bool) *model.Environment {
	t.Helper()
	ctx := context.Background()
	e, err := f.st.InsertEnvironment(ctx, ids.NewString(), f.org.ID, name, ids.Slugify(name), []byte("dek"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateEnvironment(ctx, e.ID, store.EnvSettings{Name: e.Name, ToolPrefixMode: e.ToolPrefixMode, CallTimeoutMs: e.CallTimeoutMs, AuthPolicy: e.AuthPolicy, KeyTTLDays: e.KeyTTLDays, OpenToAll: &open}); err != nil {
		t.Fatal(err)
	}
	e, err = f.st.EnvironmentByID(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// key mints a live key of a kind for a person (nil: a key without one).
func (f *accessFixture) key(t *testing.T, env *model.Environment, u *model.User, kind string) string {
	t.Helper()
	tok := ids.NewEnvKeyToken()
	var uid *string
	if u != nil {
		uid = &u.ID
	}
	if _, err := f.st.CreateEnvKey(context.Background(), env.ID, uid, kind, ids.Hash(tok), ids.Prefix(tok), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	return ids.Hash(tok)
}

func (f *accessFixture) revoked(t *testing.T, hash string) bool {
	t.Helper()
	k, err := f.st.EnvKeyByHash(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	return k.RevokedAt != nil
}

func sameHashes(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	a, b := append([]string(nil), got...), append([]string(nil), want...)
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestMayUseEnv(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	check := func(name string, env *model.Environment, orgID string, u *model.User, want bool) {
		t.Helper()
		got, err := f.st.MayUseEnv(ctx, orgID, env.ID, u.ID)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != want {
			t.Fatalf("%s: may use = %v, want %v", name, got, want)
		}
	}
	// Reserved to a list: its people, and the company's owners and admins.
	check("owner, restricted", f.restricted, f.org.ID, f.owner, true)
	check("admin, restricted", f.restricted, f.org.ID, f.admin, true)
	check("listed member, restricted", f.restricted, f.org.ID, f.listed, true)
	check("member not listed, restricted", f.restricted, f.org.ID, f.other, false)
	check("outsider, restricted", f.restricted, f.org.ID, f.outside, false)
	// Open to all: the whole company, nobody else.
	check("member, open", f.open, f.org.ID, f.other, true)
	check("outsider, open", f.open, f.org.ID, f.outside, false)
	// Another company's id never matches, whoever asks.
	check("wrong org", f.restricted, f.outside.ID, f.owner, false)

	// A person listed but no longer in the company does not qualify: the
	// list outlives the membership.
	if err := f.st.RemoveMember(ctx, f.org.ID, f.listed.ID); err != nil {
		t.Fatal(err)
	}
	check("listed, left the company", f.restricted, f.org.ID, f.listed, false)
	check("left the company, open", f.open, f.org.ID, f.listed, false)

	// A deleted person, a deleted environment.
	if err := f.st.SoftDeleteUser(ctx, f.admin.ID); err != nil {
		t.Fatal(err)
	}
	check("deleted admin", f.restricted, f.org.ID, f.admin, false)
	// The batch form agrees.
	if ids, err := f.st.EnvIDsUsableBy(ctx, f.org.ID, f.other.ID); err != nil || len(ids) != 1 || ids[0] != f.open.ID {
		t.Fatalf("usable by a member not listed: %v (%v)", ids, err)
	}
	if ids, err := f.st.EnvIDsUsableBy(ctx, f.org.ID, f.owner.ID); err != nil || len(ids) != 2 {
		t.Fatalf("usable by the owner: %v (%v)", ids, err)
	}
	if ids, err := f.st.EnvIDsUsableBy(ctx, f.org.ID, f.admin.ID); err != nil || len(ids) != 0 {
		t.Fatalf("usable by a deleted admin: %v (%v)", ids, err)
	}
	if err := f.st.DeleteEnvironment(ctx, f.open.ID); err != nil {
		t.Fatal(err)
	}
	check("deleted assistant", f.open, f.org.ID, f.owner, false)
}

// Removing a person from an environment revokes every key they hold on it,
// whatever its kind, and nothing else.
func TestRevokeEnvKeysForUserInEnv(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	url := f.key(t, f.restricted, f.listed, "url")
	oauth := f.key(t, f.restricted, f.listed, "oauth")
	elsewhere := f.key(t, f.open, f.listed, "url")
	someoneElse := f.key(t, f.restricted, f.admin, "url")

	hashes, err := f.st.RevokeEnvKeysForUserInEnv(ctx, f.restricted.ID, f.listed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sameHashes(hashes, url, oauth) {
		t.Fatalf("revoked %v, want the url and oauth keys", hashes)
	}
	if !f.revoked(t, url) || !f.revoked(t, oauth) || f.revoked(t, elsewhere) || f.revoked(t, someoneElse) {
		t.Fatal("only the person's keys on that assistant may be revoked")
	}
	if again, err := f.st.RevokeEnvKeysForUserInEnv(ctx, f.restricted.ID, f.listed.ID); err != nil || len(again) != 0 {
		t.Fatalf("a second revocation returns nothing: %v %v", again, err)
	}
}

// Closing an environment to its list revokes the keys of everyone neither
// listed nor an admin; a key without a person goes too.
func TestRevokeEnvKeysOfNonUsers(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	owner := f.key(t, f.open, f.owner, "url")
	admin := f.key(t, f.open, f.admin, "oauth")
	listed := f.key(t, f.open, f.listed, "url")
	other := f.key(t, f.open, f.other, "url")
	nobody := f.key(t, f.open, nil, "url")
	if err := f.st.AddEnvMember(ctx, f.open.ID, f.listed.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}

	// Still open: everyone in the company keeps their keys, and a key of
	// someone who is not in it (they left) goes.
	outsider := f.key(t, f.open, f.outside, "url")
	if hashes, err := f.st.RevokeEnvKeysOfNonUsers(ctx, f.open.ID, f.org.ID); err != nil || !sameHashes(hashes, outsider) {
		t.Fatalf("open assistant: revoked %v (%v), want only the outsider's key", hashes, err)
	}

	closed := false
	if err := f.st.UpdateEnvironment(ctx, f.open.ID, store.EnvSettings{Name: f.open.Name, ToolPrefixMode: f.open.ToolPrefixMode, CallTimeoutMs: f.open.CallTimeoutMs, AuthPolicy: f.open.AuthPolicy, KeyTTLDays: f.open.KeyTTLDays, OpenToAll: &closed}); err != nil {
		t.Fatal(err)
	}
	hashes, err := f.st.RevokeEnvKeysOfNonUsers(ctx, f.open.ID, f.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sameHashes(hashes, other, nobody) {
		t.Fatalf("revoked %v, want the member not listed and the key without a person", hashes)
	}
	if f.revoked(t, owner) || f.revoked(t, admin) || f.revoked(t, listed) {
		t.Fatal("owners, admins and listed people keep their keys")
	}
	// Another company's id revokes nothing.
	more := f.key(t, f.open, f.other, "url")
	if hashes, _ := f.st.RevokeEnvKeysOfNonUsers(ctx, f.open.ID, f.outside.ID); len(hashes) != 0 || f.revoked(t, more) {
		t.Fatal("the organization must match the assistant")
	}
}

// A demotion revokes the person's keys on the environments reserved to a list
// they are not on, and only once they are no longer an admin.
func TestRevokeRestrictedKeysOfUser(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	restricted := f.key(t, f.restricted, f.admin, "url")
	open := f.key(t, f.open, f.admin, "url")
	listedElsewhere := f.env(t, "Direction", false)
	if err := f.st.AddEnvMember(ctx, listedElsewhere.ID, f.admin.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	listed := f.key(t, listedElsewhere, f.admin, "oauth")

	// Still an admin: nothing to revoke.
	if hashes, err := f.st.RevokeRestrictedKeysOfUser(ctx, f.org.ID, f.admin.ID); err != nil || len(hashes) != 0 {
		t.Fatalf("admin: revoked %v (%v)", hashes, err)
	}
	if err := f.st.SetMemberRole(ctx, f.org.ID, f.admin.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	hashes, err := f.st.RevokeRestrictedKeysOfUser(ctx, f.org.ID, f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sameHashes(hashes, restricted) || f.revoked(t, open) || f.revoked(t, listed) {
		t.Fatalf("revoked %v: only the key on the assistant they are not listed on", hashes)
	}
	ids, err := f.st.EnvIDsNotUsableBy(ctx, f.org.ID, f.admin.ID)
	if err != nil || len(ids) != 1 || ids[0] != f.restricted.ID {
		t.Fatalf("assistants no longer usable: %v (%v)", ids, err)
	}
}

// TestCountEnvAudienceFollowsMayUse: the number of people who may ask an
// environment is the number MayUseEnv lets in, a member off the list of a
// reserved environment included in neither (R41: an alias of the count's
// query used to be shadowed inside the rule, which then let everyone in).
func TestCountEnvAudienceFollowsMayUse(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	for _, env := range []*model.Environment{f.restricted, f.open} {
		may := 0
		for _, u := range []*model.User{f.owner, f.admin, f.listed, f.other, f.outside} {
			ok, err := f.st.MayUseEnv(ctx, f.org.ID, env.ID, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				may++
			}
		}
		n, err := f.st.CountEnvAudience(ctx, f.org.ID, env.ID)
		if err != nil {
			t.Fatal(err)
		}
		if n != may {
			t.Fatalf("%s: counted %d people, %d may ask", env.Name, n, may)
		}
	}
	if n, _ := f.st.CountEnvAudience(ctx, f.org.ID, f.restricted.ID); n != 3 {
		t.Fatalf("the reserved assistant: %d, want the owner, the admin and the listed member", n)
	}
}
