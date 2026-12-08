package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// Access to a restricted environment (§12.1): whoever may not use it gets no
// URL, no call log and cannot hand it to an agent; whoever loses it loses
// their keys at once.

// accessWorld is a company with an owner, an admin and two members, an
// environment reserved to a list ("paie", where "listed" is on it) and one
// open to everyone ("tous").
type accessWorld struct {
	t      *testing.T
	st     *store.Store
	rdb    *redis.Client
	cfg    *config.Config
	svc    *service.Service
	app    *fiber.App
	mail   *accessMailbox
	orgID  string
	people map[string]*client // owner, admin, listed, other
	ids    map[string]string  // their user ids
	envs   map[string]map[string]any
}

// accessMailbox records the emails the API sends.
type accessMailbox struct {
	mu   sync.Mutex
	sent []mailer.Message
}

func (m *accessMailbox) Send(_ context.Context, msg mailer.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

// lapsed returns the "needs authorization again" emails sent to addr.
func (m *accessMailbox) lapsed(addr string) []mailer.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mailer.Message
	for _, msg := range m.sent {
		if msg.To == addr && strings.Contains(msg.Subject, "needs authorization again") {
			out = append(out, msg)
		}
	}
	return out
}

func newAccessWorld(t *testing.T) *accessWorld {
	t.Helper()
	_, st := testutil.DB(t)
	w := &accessWorld{t: t, st: st, rdb: testutil.Redis(t), cfg: testutil.Config(), mail: &accessMailbox{}, people: map[string]*client{}, ids: map[string]string{}, envs: map[string]map[string]any{}}
	v := testutil.Vault(t)
	w.svc = service.New(w.cfg, st, w.rdb, v, w.mail)
	w.app = New(w.cfg, st, w.rdb, w.svc)
	ctx := context.Background()

	owner := w.join("owner", "")
	// A company of several people and environments: the Team plan.
	if err := st.SetOrgPlan(ctx, w.orgID, "team", model.PlanStateActive, "month"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"paie", "tous"} {
		code, out := owner.do("POST", "/v1/environments", map[string]any{"name": name})
		if code != 201 {
			t.Fatalf("create %s: %d %v", name, code, out)
		}
		w.envs[name] = out["environment"].(map[string]any)
	}
	w.join("admin", model.RoleAdmin)
	w.join("listed", model.RoleMember)
	w.join("other", model.RoleMember)
	if code, out := owner.do("POST", "/v1/environments/paie/members", map[string]any{"email": "listed@acme.test"}); code != 200 || out["added"] != true {
		t.Fatalf("list: %d %v", code, out)
	}
	if code, out := owner.do("PATCH", "/v1/environments/paie", map[string]any{"openToAll": false}); code != 200 {
		t.Fatalf("close: %d %v", code, out)
	}
	return w
}

// join registers a person; the first one owns the company, the others are
// added to it with a role.
func (w *accessWorld) join(name, role string) *client {
	w.t.Helper()
	c := &client{t: w.t, app: w.app}
	if code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": name + "@acme.test", "name": name, "password": "correct horse"}); code != 201 {
		w.t.Fatalf("register %s: %d %v", name, code, out)
	}
	_, me := c.do("GET", "/v1/me", nil)
	w.ids[name] = me["user"].(map[string]any)["id"].(string)
	if role == "" {
		w.orgID = me["orgs"].([]any)[0].(map[string]any)["id"].(string)
	} else if err := w.st.AddMember(context.Background(), w.orgID, w.ids[name], role); err != nil {
		w.t.Fatal(err)
	}
	c.org = w.orgID
	w.people[name] = c
	return c
}

// envID is the id of one of the world's environments.
func (w *accessWorld) envID(name string) string { return w.envs[name]["id"].(string) }

// key gives a person a live key of a kind on an environment and caches it in
// Redis as the gateway would; it returns its hash.
func (w *accessWorld) key(env, person, kind string) string {
	w.t.Helper()
	tok := ids.NewEnvKeyToken()
	uid := w.ids[person]
	if _, err := w.st.CreateEnvKey(context.Background(), w.envID(env), &uid, kind, ids.Hash(tok), ids.Prefix(tok), "", nil, nil, nil); err != nil {
		w.t.Fatal(err)
	}
	w.rdb.Set(context.Background(), "envkey:"+ids.Hash(tok), "{}", time.Minute)
	return ids.Hash(tok)
}

// revoked reports whether a key was revoked and dropped from the gateway's
// Redis cache; it fails the test when only one of the two happened.
func (w *accessWorld) revoked(hash string) bool {
	w.t.Helper()
	k, err := w.st.EnvKeyByHash(context.Background(), hash)
	if err != nil {
		w.t.Fatal(err)
	}
	cached := w.rdb.Exists(context.Background(), "envkey:"+hash).Val() == 1
	if (k.RevokedAt != nil) == cached {
		w.t.Fatalf("key revoked=%v but still cached=%v", k.RevokedAt != nil, cached)
	}
	return k.RevokedAt != nil
}

func (w *accessWorld) hasKey(env, person string) bool {
	_, err := w.st.ActiveURLKey(context.Background(), w.envID(env), w.ids[person])
	return err == nil
}

func accessErrCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

// Someone who may not use a restricted environment is shown the environment
// without a URL: nothing is minted for them, rotating is refused, and its
// activity is not theirs to read.
func TestNonUsersGetNoURLAndNoActivity(t *testing.T) {
	w := newAccessWorld(t)
	other := w.people["other"]

	// The list: the restricted environment comes without its key fields.
	code, out := other.do("GET", "/v1/environments", nil)
	if code != 200 {
		t.Fatalf("list: %d %v", code, out)
	}
	for _, e := range out["environments"].([]any) {
		m := e.(map[string]any)
		_, hasURL := m["urlMasked"]
		_, hasPrefix := m["tokenPrefix"]
		switch m["slug"] {
		case "paie":
			if hasURL || hasPrefix {
				t.Fatalf("restricted assistant listed with a key: %v", m)
			}
		case "tous":
			if !hasURL || !hasPrefix || m["tokenPrefix"] == "" {
				t.Fatalf("open assistant listed without a key: %v", m)
			}
		}
	}
	if w.hasKey("paie", "other") {
		t.Fatal("listing minted a key for someone who may not use the assistant")
	}

	// The page: no token, URL or prefix, and no key minted.
	code, out = other.do("GET", "/v1/environments/paie", nil)
	if code != 200 {
		t.Fatalf("view: %d %v", code, out)
	}
	for _, f := range []string{"tokenPrefix", "urlMasked", "url", "token"} {
		if _, ok := out[f]; ok {
			t.Fatalf("view returned %s to a non-user: %v", f, out[f])
		}
	}
	if out["keyExpiresAt"] != nil {
		t.Fatalf("keyExpiresAt: %v", out["keyExpiresAt"])
	}
	if w.hasKey("paie", "other") {
		t.Fatal("the page minted a key for someone who may not use the assistant")
	}

	// Rotating, the call log and the stats are refused.
	for _, r := range [][2]string{{"POST", "/v1/environments/paie/keys/rotate"}, {"GET", "/v1/environments/paie/calls"}, {"GET", "/v1/environments/paie/stats"}} {
		if code, out := other.do(r[0], r[1], nil); code != 403 || accessErrCode(out) != "no_access" {
			t.Fatalf("%s %s by a non-user: %d %v", r[0], r[1], code, out)
		}
	}
	if w.hasKey("paie", "other") {
		t.Fatal("a refused rotation minted a key")
	}

	// Those who may use it: its list, the admins, the owner.
	for _, name := range []string{"listed", "admin", "owner"} {
		c := w.people[name]
		code, out := c.do("GET", "/v1/environments/paie", nil)
		if code != 200 || out["tokenPrefix"] == nil || out["urlMasked"] == nil {
			t.Fatalf("%s view: %d %v", name, code, out)
		}
		for _, r := range [][2]string{{"GET", "/v1/environments/paie/calls"}, {"GET", "/v1/environments/paie/stats"}, {"POST", "/v1/environments/paie/keys/rotate"}} {
			if code, out := c.do(r[0], r[1], nil); code != 200 {
				t.Fatalf("%s %s %s: %d %v", name, r[0], r[1], code, out)
			}
		}
	}
	// The open environment is everyone's.
	if code, out := other.do("GET", "/v1/environments/tous/calls", nil); code != 200 {
		t.Fatalf("open assistant's calls: %d %v", code, out)
	}
}

// Approving an agent hands it the approver's access: only someone who may
// use the environment can, and the consent page offers only those.
func TestConsentNeedsUseOfTheAssistant(t *testing.T) {
	w := newAccessWorld(t)
	ctx := context.Background()
	if err := w.st.UpsertOAuthClient(ctx, &model.OAuthClient{ID: "https://agent.example/client.json", Name: "Agent", Kind: "cimd", RedirectURIs: json.RawMessage(`["https://agent.example/cb"]`), Metadata: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	approve := func(c *client, env string) (int, map[string]any) {
		return c.do("POST", "/v1/oauth/approve", map[string]any{"clientId": "https://agent.example/client.json", "redirectUri": "https://agent.example/cb",
			"envId": w.envID(env), "state": "s", "codeChallenge": "dJfCW4_ceiIRE-xPQWjhZX533zeBObep6qaNqrH1X3E"})
	}
	other := w.people["other"]
	if code, out := approve(other, "paie"); code != 403 || accessErrCode(out) != "no_access" {
		t.Fatalf("approve by a non-user: %d %v", code, out)
	}
	if code, out := approve(other, "tous"); code != 200 {
		t.Fatalf("approve on the open assistant: %d %v", code, out)
	}
	if code, out := approve(w.people["listed"], "paie"); code != 200 {
		t.Fatalf("approve by a listed member: %d %v", code, out)
	}

	listed := func(c *client, env string) []string {
		t.Helper()
		code, out := c.do("GET", "/v1/oauth/consent?client_id="+"https://agent.example/client.json"+"&env="+env, nil)
		if code != 200 {
			t.Fatalf("consent info: %d %v", code, out)
		}
		var slugs []string
		for _, e := range out["environments"].([]any) {
			slugs = append(slugs, e.(map[string]any)["slug"].(string))
		}
		return slugs
	}
	// Choosing among everything: only what they may use.
	if got := listed(other, ""); len(got) != 1 || got[0] != "tous" {
		t.Fatalf("offered to a non-user: %v", got)
	}
	if got := listed(w.people["admin"], ""); len(got) != 2 {
		t.Fatalf("offered to an admin: %v", got)
	}
	// Asked for by the agent: listed, so that approving says why not.
	if got := listed(other, w.envs["paie"]["publicId"].(string)); len(got) != 1 || got[0] != "paie" {
		t.Fatalf("the requested assistant: %v", got)
	}
}

// Taken off the list, a member loses every key on the environment at once;
// an admin, or a member of an environment open to all, keeps theirs.
func TestRemovalRevokesKeys(t *testing.T) {
	w := newAccessWorld(t)
	owner := w.people["owner"]
	url, oauth := w.key("paie", "listed", "url"), w.key("paie", "listed", "oauth")
	elsewhere := w.key("tous", "listed", "url")
	if code, out := owner.do("DELETE", "/v1/environments/paie/members/"+w.ids["listed"], nil); code != 200 {
		t.Fatalf("remove: %d %v", code, out)
	}
	if !w.revoked(url) || !w.revoked(oauth) || w.revoked(elsewhere) {
		t.Fatal("removal must revoke the person's keys on that assistant only")
	}
	// Gone from the list, refused from now on.
	if code, _ := w.people["listed"].do("GET", "/v1/environments/paie/calls", nil); code != 403 {
		t.Fatalf("removed member reads the call log: %d", code)
	}
	// A second removal finds nothing left to do.
	if code, _ := owner.do("DELETE", "/v1/environments/paie/members/"+w.ids["listed"], nil); code != 404 {
		t.Fatalf("removing again: %d", code)
	}

	// An admin taken off a list still uses the environment.
	if code, _ := owner.do("POST", "/v1/environments/paie/members", map[string]any{"email": "admin@acme.test"}); code != 200 {
		t.Fatal("list the admin")
	}
	admin := w.key("paie", "admin", "url")
	if code, _ := owner.do("DELETE", "/v1/environments/paie/members/"+w.ids["admin"], nil); code != 200 || w.revoked(admin) {
		t.Fatal("an admin keeps their keys")
	}
	// A member taken off the list of an open environment still uses it.
	if code, _ := owner.do("POST", "/v1/environments/tous/members", map[string]any{"email": "other@acme.test"}); code != 200 {
		t.Fatal("list other")
	}
	open := w.key("tous", "other", "url")
	if code, _ := owner.do("DELETE", "/v1/environments/tous/members/"+w.ids["other"], nil); code != 200 || w.revoked(open) {
		t.Fatal("the open assistant is still theirs")
	}
}

// Closing an environment to its list revokes the keys of everyone else, at
// once; saving it closed again changes nothing more.
func TestClosingRevokesKeys(t *testing.T) {
	w := newAccessWorld(t)
	owner := w.people["owner"]
	if code, _ := owner.do("POST", "/v1/environments/tous/members", map[string]any{"email": "listed@acme.test"}); code != 200 {
		t.Fatal("list")
	}
	other, listed, admin := w.key("tous", "other", "url"), w.key("tous", "listed", "oauth"), w.key("tous", "admin", "url")
	if code, out := owner.do("PATCH", "/v1/environments/tous", map[string]any{"openToAll": false}); code != 200 {
		t.Fatalf("close: %d %v", code, out)
	}
	if !w.revoked(other) || w.revoked(listed) || w.revoked(admin) {
		t.Fatal("closing must revoke the keys of people neither listed nor admin, only")
	}
	if code, _ := owner.do("PATCH", "/v1/environments/tous", map[string]any{"openToAll": false}); code != 200 || w.revoked(listed) || w.revoked(admin) {
		t.Fatal("saving it closed again")
	}
}

// A demoted admin loses the environments reserved to a list they are not on,
// and keeps the others.
func TestDemotionRevokesKeys(t *testing.T) {
	w := newAccessWorld(t)
	owner := w.people["owner"]
	restricted, open := w.key("paie", "admin", "url"), w.key("tous", "admin", "oauth")
	if code, out := owner.do("PATCH", "/v1/team/members/"+w.ids["admin"], map[string]any{"role": "admin"}); code != 200 || w.revoked(restricted) {
		t.Fatalf("still admin: %d %v", code, out)
	}
	if code, out := owner.do("PATCH", "/v1/team/members/"+w.ids["admin"], map[string]any{"role": "member"}); code != 200 {
		t.Fatalf("demote: %d %v", code, out)
	}
	if !w.revoked(restricted) || w.revoked(open) {
		t.Fatal("demotion must revoke the key on the restricted assistant only")
	}
	if code, _ := w.people["admin"].do("GET", "/v1/environments/paie/calls", nil); code != 403 {
		t.Fatal("a demoted admin reads a restricted call log")
	}
}

func accessGrant(t *testing.T, st *store.Store, toolID string) *model.OAuthGrant {
	t.Helper()
	g, err := st.GrantByToolServer(context.Background(), toolID)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The API's and the worker's credential resolver warn about a lapsed
// grant like the gateway's: the admins are sent to the gateway's tools.
func TestServiceWarnsAboutALapsedGrant(t *testing.T) {
	w := newAccessWorld(t)
	ctx := context.Background()
	conn := "gdrive"
	ts, err := w.st.CreateToolServer(ctx, store.NewToolServer{EnvID: w.envID("paie"), Alias: "drive", Label: "Google Drive", AuthMode: model.AuthOAuth, Kind: model.KindConnector, Connector: &conn})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.UpsertGrant(ctx, &model.OAuthGrant{ToolServerID: ts.ID, EnvID: ts.EnvID, ClientID: "c", AccessTokenEnc: []byte("x"), Status: "active"}); err != nil {
		t.Fatal(err)
	}
	w.svc.Creds.OnGrantExpired(accessGrant(t, w.st, ts.ID), "refresh failed: invalid_grant")
	want := w.cfg.PublicAppURL + "/gateways/paie/tools"
	for _, who := range []string{"owner@acme.test", "admin@acme.test"} {
		got := w.mail.lapsed(who)
		if len(got) != 1 || !strings.Contains(got[0].Text, ": "+want+"\n") {
			t.Fatalf("%s: %d emails, want the tools link %s", who, len(got), want)
		}
	}
	if len(w.mail.lapsed("other@acme.test")) != 0 || len(w.mail.lapsed("listed@acme.test")) != 0 {
		t.Fatal("members are not warned")
	}
	// The same lapse seen again sends nothing more.
	w.svc.Creds.OnGrantExpired(accessGrant(t, w.st, ts.ID), "again")
	if len(w.mail.lapsed("owner@acme.test")) != 1 {
		t.Fatal("warned twice for one lapse")
	}
}
