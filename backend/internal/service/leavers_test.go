package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Exorails/exorails/backend/internal/auth"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// outbox records the emails a service sends.
type outbox struct {
	mu   sync.Mutex
	msgs []mailer.Message
}

func (o *outbox) Send(_ context.Context, m mailer.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, m)
	return nil
}

func (o *outbox) to(addr string) []mailer.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []mailer.Message
	for _, m := range o.msgs {
		if m.To == addr {
			out = append(out, m)
		}
	}
	return out
}

// leaverFx is a company (Acme) with its owner, and one environment.
type leaverFx struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	st    *store.Store
	svc   *service.Service
	mail  *outbox
	owner *model.User
	org   *model.Org
	env   *model.Environment
}

func newLeaverFx(t *testing.T) *leaverFx {
	t.Helper()
	pool, st := testutil.DB(t)
	mail := &outbox{}
	f := &leaverFx{t: t, ctx: context.Background(), pool: pool, st: st, mail: mail,
		svc: service.New(testutil.Config(), st, testutil.Redis(t), testutil.Vault(t), mail)}
	f.owner, _ = st.CreateUser(f.ctx, "olivia@acme.dev", "Olivia Owner", nil, true, false)
	f.org, _ = st.CreateOrg(f.ctx, "Acme", "team", f.owner.ID)
	f.env = f.newEnv("Support", "support")
	return f
}

func (f *leaverFx) newEnv(name, slug string) *model.Environment {
	f.t.Helper()
	env, err := f.st.CreateEnvironment(f.ctx, f.org.ID, name, slug, []byte("dek"), 1)
	if err != nil {
		f.t.Fatal(err)
	}
	return env
}

func (f *leaverFx) person(email, name, role string) *model.User {
	f.t.Helper()
	u, err := f.st.CreateUser(f.ctx, email, name, nil, true, false)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.AddMember(f.ctx, f.org.ID, u.ID, role); err != nil {
		f.t.Fatal(err)
	}
	return u
}

// source adds an OAuth connector to env with a working grant: personal
// (the person's own) when user is set, else shared, authorized by actor,
// of the account alias@acme.dev.
func (f *leaverFx) source(env *model.Environment, connector, alias string, user *model.User, actor string) *model.ToolServer {
	f.t.Helper()
	return f.sourceOf(env, connector, alias, user, actor, alias+"@acme.dev")
}

// shared adds an OAuth connector to env with a working shared grant,
// authorized by actor, of the account at address ("": nothing tells it).
func (f *leaverFx) shared(env *model.Environment, connector, alias, actor, address string) *model.ToolServer {
	f.t.Helper()
	return f.sourceOf(env, connector, alias, nil, actor, address)
}

func (f *leaverFx) sourceOf(env *model.Environment, connector, alias string, user *model.User, actor, address string) *model.ToolServer {
	f.t.Helper()
	mode := model.GrantShared
	if user != nil {
		mode = model.GrantPersonal
	}
	ts, err := f.st.CreateToolServer(f.ctx, store.NewToolServer{EnvID: env.ID, Alias: alias, Label: alias, Kind: model.KindConnector, Connector: &connector, AuthMode: model.AuthOAuth, GrantMode: mode})
	if err != nil {
		f.t.Fatal(err)
	}
	meta := map[string]any{"actor": actor}
	if address != "" {
		meta["account"] = address
	}
	raw, _ := json.Marshal(meta)
	g := &model.OAuthGrant{ToolServerID: ts.ID, EnvID: env.ID, ClientMetadata: raw, AccessTokenEnc: []byte("a"), RefreshTokenEnc: []byte("r"), Status: "active"}
	if user != nil {
		g.UserID = &user.ID
	}
	if err := f.st.UpsertGrant(f.ctx, g); err != nil {
		f.t.Fatal(err)
	}
	return ts
}

func (f *leaverFx) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func ptr(s string) *string { return &s }

// TestDeleteAccountForgetsPersonalAccounts: deleting an account deletes
// the person's own authorizations, sign-in identities and access lists;
// the worker never probes with their account again; and they can sign in
// with Google again as someone new. An identity left by an account
// deleted before this rule is forgotten at sign-in.
func TestDeleteAccountForgetsPersonalAccounts(t *testing.T) {
	f := newLeaverFx(t)
	bob := f.person("bob@acme.dev", "Bob", model.RoleMember)
	if err := f.st.CreateIdentity(f.ctx, bob.ID, "google", "g-bob", ptr("bob.personal@gmail.com")); err != nil {
		t.Fatal(err)
	}
	gmail := f.source(f.env, "gmail", "gmail", bob, bob.ID)
	if _, err := f.pool.Exec(f.ctx, `insert into environment_members (env_id, user_id) values ($1, $2)`, f.env.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if g, err := f.st.LatestPersonalGrant(f.ctx, gmail.ID); err != nil || *g.UserID != bob.ID {
		t.Fatalf("before: %v %v", g, err)
	}
	if err := f.svc.DeleteAccount(f.ctx, bob); err != nil {
		t.Fatal(err)
	}
	for table, n := range map[string]int{
		"oauth_grants":        f.count(`select count(*) from oauth_grants where user_id = $1`, bob.ID),
		"oauth_identities":    f.count(`select count(*) from oauth_identities where user_id = $1`, bob.ID),
		"environment_members": f.count(`select count(*) from environment_members where user_id = $1`, bob.ID),
	} {
		if n != 0 {
			t.Errorf("%s: %d rows left", table, n)
		}
	}
	if _, err := f.st.LatestPersonalGrant(f.ctx, gmail.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the probe still has a grant: %v", err)
	}
	u, created, err := f.svc.SocialLogin(f.ctx, &auth.SocialProfile{Provider: "google", UID: "g-bob", Email: "bob.personal@gmail.com", Verified: true, Name: "Bob"})
	if err != nil || !created || u.ID == bob.ID {
		t.Fatalf("signing in again: %v created %v err %v", u, created, err)
	}

	// An identity of an account deleted before: forgotten at sign-in.
	eve, _ := f.st.CreateUser(f.ctx, "eve@acme.dev", "Eve", nil, true, false)
	if err := f.st.CreateIdentity(f.ctx, eve.ID, "google", "g-eve", ptr("eve@gmail.com")); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SoftDeleteUser(f.ctx, eve.ID); err != nil {
		t.Fatal(err)
	}
	u, created, err = f.svc.SocialLogin(f.ctx, &auth.SocialProfile{Provider: "google", UID: "g-eve", Email: "eve@gmail.com", Verified: true, Name: "Eve"})
	if err != nil || !created || u.ID == eve.ID {
		t.Fatalf("an orphan identity: %v created %v err %v", u, created, err)
	}
	if n := f.count(`select count(*) from oauth_identities where user_id = $1`, eve.ID); n != 0 {
		t.Fatalf("the orphan identity stays: %d", n)
	}
}

// TestLatestPersonalGrantSkipsLeavers: the worker probes a personal source
// with the account of someone who may still use the environment, never with
// that of someone removed from the company.
func TestLatestPersonalGrantSkipsLeavers(t *testing.T) {
	f := newLeaverFx(t)
	ann := f.person("ann@acme.dev", "Ann", model.RoleMember)
	gmail := f.source(f.env, "gmail", "gmail", ann, ann.ID)
	if err := f.st.RemoveMember(f.ctx, f.org.ID, ann.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.LatestPersonalGrant(f.ctx, gmail.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a leaver's grant: %v", err)
	}
}

// TestRemoveMemberStopsTheSharedAccountsTheyAuthorized: when the person
// who authorized a shared account of their own leaves the company, every
// source using it stops (its grant expires, its tokens are dropped) until
// an admin authorizes it again, and the owners and admins are told which
// ones; sources others authorized are untouched. The worker's sweep does
// the same for anyone who left without it.
func TestRemoveMemberStopsTheSharedAccountsTheyAuthorized(t *testing.T) {
	f := newLeaverFx(t)
	ada := f.person("ada@acme.dev", "Ada Admin", model.RoleAdmin)
	f.person("adam@acme.dev", "Adam Admin", model.RoleAdmin)
	f.person("mel@acme.dev", "Mel Member", model.RoleMember)
	rh := f.newEnv("RH", "rh")
	drive := f.shared(f.env, "gdrive", "drive", ada.ID, "ada@acme.dev")
	copied := f.shared(rh, "gdrive", "drive-rh", ada.ID, "ada@acme.dev")
	notion := f.source(f.env, "notion", "notion", nil, f.owner.ID)
	if err := f.svc.RemoveMember(f.ctx, f.org, f.owner, ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []*model.ToolServer{drive, copied} {
		g, _ := f.st.GrantByToolServer(f.ctx, ts.ID)
		fresh, _ := f.st.ToolServerByIDAny(f.ctx, ts.ID)
		if g.Status != "expired" || len(g.AccessTokenEnc) != 0 || len(g.RefreshTokenEnc) != 0 || !strings.Contains(g.LastError, "left the organization") ||
			fresh.Status != model.ToolStatusNeedsAuth {
			t.Fatalf("%s: grant %s tokens %d/%d %q, source %s", ts.Alias, g.Status, len(g.AccessTokenEnc), len(g.RefreshTokenEnc), g.LastError, fresh.Status)
		}
	}
	if g, _ := f.st.GrantByToolServer(f.ctx, notion.ID); g.Status != "active" || len(g.AccessTokenEnc) == 0 {
		t.Fatalf("another authorizer's source: %s", g.Status)
	}
	if n := f.count(`select count(*) from audit_log where action = 'tool.authorizer_left'`); n != 2 {
		t.Fatalf("audit rows: %d", n)
	}
	for _, addr := range []string{"olivia@acme.dev", "adam@acme.dev"} {
		m := f.mail.to(addr)
		if len(m) != 1 || !strings.Contains(m[0].Subject, "Ada Admin left") || !strings.Contains(m[0].Text, "drive in Support") || !strings.Contains(m[0].Text, "drive-rh in RH") {
			t.Fatalf("%s: %+v", addr, m)
		}
	}
	if len(f.mail.to("mel@acme.dev")) != 0 || len(f.mail.to("ada@acme.dev")) != 0 {
		t.Fatal("only the owners and admins are told")
	}
	if n, err := f.svc.PauseGrantsOfLeavers(f.ctx); err != nil || n != 0 {
		t.Fatalf("a second sweep: %d %v", n, err)
	}

	// Someone removed without the service (before this rule): the sweep
	// stops their source and tells the owners.
	zed := f.person("zed@acme.dev", "Zed Admin", model.RoleAdmin)
	sheets := f.shared(f.env, "gsheets", "sheets", zed.ID, "zed@acme.dev")
	if err := f.st.RemoveMember(f.ctx, f.org.ID, zed.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.PauseGrantsOfLeavers(f.ctx); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if g, _ := f.st.GrantByToolServer(f.ctx, sheets.ID); g.Status != "expired" {
		t.Fatalf("sheets: %s", g.Status)
	}
	if m := f.mail.to("olivia@acme.dev"); len(m) != 2 || !strings.Contains(m[1].Subject, "Zed Admin left") {
		t.Fatalf("sweep email: %+v", m)
	}

	// Deleting one's account does the same.
	bea := f.person("bea@acme.dev", "Bea Admin", model.RoleAdmin)
	linear := f.shared(rh, "linear", "linear", bea.ID, "")
	if err := f.svc.DeleteAccount(f.ctx, bea); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.st.GrantByToolServer(f.ctx, linear.ID); g.Status != "expired" {
		t.Fatalf("a deleted account's source: %s", g.Status)
	}
}

// TestLeaverHandsOtherAccountsToAnOwner: when the person who authorized a
// shared account leaves, only the tools using an account of theirs (their
// address in any case, an address they sign in with, or an account nothing
// tells the owner of) stop.
// A dedicated account keeps working: an owner becomes its authorizer, the
// audit log says so and the owners get an email naming the sources. The
// sweep does the same, and stops everything of someone whose address is no
// longer known.
func TestLeaverHandsOtherAccountsToAnOwner(t *testing.T) {
	f := newLeaverFx(t)
	ada := f.person("ada@acme.dev", "Ada Admin", model.RoleAdmin)
	if err := f.st.CreateIdentity(f.ctx, ada.ID, "google", "g-ada", ptr("ada.perso@gmail.com")); err != nil {
		t.Fatal(err)
	}
	f.person("adam@acme.dev", "Adam Admin", model.RoleAdmin)
	f.person("mel@acme.dev", "Mel Member", model.RoleMember)
	own := f.shared(f.env, "gdrive", "own", ada.ID, "Ada@Acme.dev")
	perso := f.shared(f.env, "gdrive", "perso", ada.ID, "ada.perso@gmail.com")
	unknown := f.shared(f.env, "linear", "unknown", ada.ID, "")
	dedicated := f.shared(f.env, "gsheets", "dedicated", ada.ID, "compta@acme.dev")
	if err := f.svc.RemoveMember(f.ctx, f.org, f.owner, ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []*model.ToolServer{own, perso, unknown} {
		g, _ := f.st.GrantByToolServer(f.ctx, ts.ID)
		fresh, _ := f.st.ToolServerByIDAny(f.ctx, ts.ID)
		if g.Status != "expired" || len(g.RefreshTokenEnc) != 0 || fresh.Status != model.ToolStatusNeedsAuth {
			t.Fatalf("%s: grant %s (%d refresh bytes), source %s: an account of hers must stop", ts.Alias, g.Status, len(g.RefreshTokenEnc), fresh.Status)
		}
	}
	g, _ := f.st.GrantByToolServer(f.ctx, dedicated.ID)
	fresh, _ := f.st.ToolServerByIDAny(f.ctx, dedicated.ID)
	if g.Status != "active" || len(g.RefreshTokenEnc) == 0 || g.Actor() != f.owner.ID || fresh.Status == model.ToolStatusNeedsAuth {
		t.Fatalf("dedicated: grant %s actor %s, source %s: it keeps working with the owner as its authorizer", g.Status, g.Actor(), fresh.Status)
	}
	if n := f.count(`select count(*) from audit_log where action = 'tool.authorizer_left'`); n != 3 {
		t.Fatalf("stops audited: %d", n)
	}
	if n := f.count(`select count(*) from audit_log where action = 'tool.authorizer_transferred' and target_id = $1 and meta->>'to' = $2 and meta->>'authorizer' = $3`,
		dedicated.ID, f.owner.ID, ada.ID); n != 1 {
		t.Fatalf("hand-over audited: %d", n)
	}
	var left, handed []mailer.Message
	for _, m := range f.mail.to("olivia@acme.dev") {
		switch {
		case strings.Contains(m.Subject, "authorize 3 tools again"):
			left = append(left, m)
		case strings.Contains(m.Subject, "Olivia Owner now authorizes a tool"):
			handed = append(handed, m)
		}
	}
	if len(left) != 1 || len(handed) != 1 || !strings.Contains(handed[0].Text, "dedicated in Support") || strings.Contains(left[0].Text, "dedicated in Support") ||
		len(f.mail.to("olivia@acme.dev")) != 2 {
		t.Fatalf("the owner's emails: %+v", f.mail.to("olivia@acme.dev"))
	}
	if m := f.mail.to("adam@acme.dev"); len(m) != 1 || !strings.Contains(m[0].Subject, "authorize 3 tools again") {
		t.Fatalf("an admin is told what stopped, not what an owner took over: %+v", m)
	}
	if len(f.mail.to("mel@acme.dev")) != 0 {
		t.Fatal("a member is not told")
	}
	if n, err := f.svc.PauseGrantsOfLeavers(f.ctx); err != nil || n != 0 {
		t.Fatalf("a second sweep: %d %v", n, err)
	}

	// Deleting one's account follows the same rule.
	bea := f.person("bea@acme.dev", "Bea Admin", model.RoleAdmin)
	shared := f.shared(f.env, "gsheets", "shared-mailbox", bea.ID, "support@acme.dev")
	if err := f.svc.DeleteAccount(f.ctx, bea); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.st.GrantByToolServer(f.ctx, shared.ID); g.Status != "active" || g.Actor() != f.owner.ID {
		t.Fatalf("a deleted account's dedicated account: %s, actor %s", g.Status, g.Actor())
	}

	// The sweep: someone removed without the service keeps the rule; for
	// someone whose account was deleted and anonymized meanwhile, nothing
	// tells whose an account is, and it stops.
	yan := f.person("yan@acme.dev", "Yan Admin", model.RoleAdmin)
	yanDedicated := f.shared(f.env, "gsheets", "yan-dedicated", yan.ID, "ops@acme.dev")
	zed := f.person("zed@acme.dev", "Zed Admin", model.RoleAdmin)
	zedDedicated := f.shared(f.env, "gsheets", "zed-dedicated", zed.ID, "ops@acme.dev")
	for _, u := range []*model.User{yan, zed} {
		if err := f.st.RemoveMember(f.ctx, f.org.ID, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.st.SoftDeleteUser(f.ctx, zed.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.PauseGrantsOfLeavers(f.ctx); err != nil || n != 2 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if g, _ := f.st.GrantByToolServer(f.ctx, yanDedicated.ID); g.Status != "active" || g.Actor() != f.owner.ID {
		t.Fatalf("yan's dedicated account: %s, actor %s", g.Status, g.Actor())
	}
	if g, _ := f.st.GrantByToolServer(f.ctx, zedDedicated.ID); g.Status != "expired" {
		t.Fatalf("an anonymized leaver's account: %s", g.Status)
	}
}
