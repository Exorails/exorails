package notify_test

import (
	"context"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/notify"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

const app = "https://app.exorails.test"

// outbox records the emails instead of sending them.
type outbox struct {
	mu   sync.Mutex
	sent []mailer.Message
}

func (o *outbox) Send(_ context.Context, m mailer.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, m)
	return nil
}

// take returns the emails sent since the last call, by recipient.
func (o *outbox) take() map[string]mailer.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[string]mailer.Message{}
	for _, m := range o.sent {
		out[m.To] = m
	}
	o.sent = nil
	return out
}

// links reports whether the email's button leads exactly to url.
func links(m mailer.Message, url string) bool {
	return strings.Contains(m.Text, ": "+url+"\n")
}

func recipients(sent map[string]mailer.Message) []string {
	var to []string
	for k := range sent {
		to = append(to, k)
	}
	sort.Strings(to)
	return to
}

// company is an owner, an admin and a member, with one gateway.
type company struct {
	st                   *store.Store
	org                  *model.Org
	env                  *model.Environment
	owner, admin, member *model.User
}

func newCompany(t *testing.T) *company {
	t.Helper()
	_, st := testutil.DB(t)
	ctx := context.Background()
	c := &company{st: st}
	mk := func(email string) *model.User {
		u, err := st.CreateUser(ctx, email, strings.Split(email, "@")[0], nil, true, false)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	c.owner, c.admin, c.member = mk("owner@acme.test"), mk("admin@acme.test"), mk("member@acme.test")
	org, err := st.CreateOrg(ctx, "Acme", "team", c.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.org = org
	if err := st.AddMember(ctx, org.ID, c.admin.ID, model.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMember(ctx, org.ID, c.member.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	env, err := st.InsertEnvironment(ctx, ids.NewString(), org.ID, "Payroll", "payroll", []byte("dek"), 1)
	if err != nil {
		t.Fatal(err)
	}
	c.env = env
	return c
}

// source adds an OAuth source and its grant (shared unless userID is set)
// and returns the grant as a refresh would hold it.
func (c *company) source(t *testing.T, in store.NewToolServer, userID *string) (*model.ToolServer, *model.OAuthGrant) {
	t.Helper()
	ctx := context.Background()
	in.EnvID, in.AuthMode = c.env.ID, model.AuthOAuth
	ts, err := c.st.CreateToolServer(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	g := &model.OAuthGrant{ToolServerID: ts.ID, EnvID: c.env.ID, UserID: userID, AuthorizationServer: "https://auth.example", ClientID: "client", AccessTokenEnc: []byte("x"), Status: "active"}
	if err := c.st.UpsertGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	var got *model.OAuthGrant
	if userID != nil {
		got, err = c.st.PersonalGrant(ctx, ts.ID, *userID)
	} else {
		got, err = c.st.GrantByToolServer(ctx, ts.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
	return ts, got
}

// A shared grant that dies emails the company's owners and admins once,
// whichever process saw it first, with a link to where it is authorized
// again; it warns again when it lapses again after a new authorization.
func TestGrantExpiredWarnsTheAdminsOncePerLapse(t *testing.T) {
	c := newCompany(t)
	ctx := context.Background()
	rdb := testutil.Redis(t)
	box := &outbox{}
	d := notify.Deps{Store: c.st, Redis: rdb, Mailer: box, AppURL: app}
	ts, grant := c.source(t, store.NewToolServer{Alias: "notion", Label: "Notion", URL: "https://mcp.notion.test/mcp", Transport: "http"}, nil)

	notify.GrantExpired(ctx, d, grant, "refresh failed: invalid_grant")
	sent := box.take()
	if got := recipients(sent); len(got) != 2 || got[0] != "admin@acme.test" || got[1] != "owner@acme.test" {
		t.Fatalf("recipients: %v", got)
	}
	m := sent["owner@acme.test"]
	// Not /credentials, which only lists secrets: the Sources table has the
	// Connect button of a source that needs authorizing.
	if !strings.Contains(m.Subject, "Notion") || !links(m, app+"/gateways/payroll/tools") || strings.Contains(m.Text, "/credentials") {
		t.Fatalf("email: %s\n%s", m.Subject, m.Text)
	}

	// The same lapse seen by another process (another Deps on the same
	// Redis) sends nothing more.
	other := notify.Deps{Store: c.st, Redis: rdb, Mailer: box, AppURL: app}
	notify.GrantExpired(ctx, other, grant, "refresh failed: invalid_grant")
	notify.GrantExpired(ctx, d, grant, "access token expired and no refresh token was issued")
	if again := box.take(); len(again) != 0 {
		t.Fatalf("the same lapse warned twice: %v", recipients(again))
	}

	// Authorized again, then lapsing again: a new warning.
	time.Sleep(2 * time.Millisecond)
	if err := c.st.SetGrantTokens(ctx, grant.ID, []byte("y"), nil, nil, "active", ""); err != nil {
		t.Fatal(err)
	}
	fresh, err := c.st.GrantByToolServer(ctx, ts.ID)
	if err != nil {
		t.Fatal(err)
	}
	notify.GrantExpired(ctx, d, fresh, "refresh failed: invalid_grant")
	if got := recipients(box.take()); len(got) != 2 {
		t.Fatalf("a second lapse must warn again: %v", got)
	}
}

// Without Redis a process still warns once per lapse.
func TestGrantExpiredWithoutRedis(t *testing.T) {
	c := newCompany(t)
	ctx := context.Background()
	box := &outbox{}
	d := notify.Deps{Store: c.st, Mailer: box, AppURL: app}
	_, grant := c.source(t, store.NewToolServer{Alias: "linear", Label: "Linear", URL: "https://mcp.linear.test/mcp", Transport: "http"}, nil)
	notify.GrantExpired(ctx, d, grant, "x")
	notify.GrantExpired(ctx, d, grant, "x")
	if got := recipients(box.take()); len(got) != 2 {
		t.Fatalf("recipients: %v", got)
	}
}

// A person's own connection that lapses emails that person only, with the
// link that offers to reconnect it.
func TestGrantExpiredPersonalWarnsThePerson(t *testing.T) {
	c := newCompany(t)
	ctx := context.Background()
	box := &outbox{}
	d := notify.Deps{Store: c.st, Redis: testutil.Redis(t), Mailer: box, AppURL: app}
	conn := "gmail"
	ts, grant := c.source(t, store.NewToolServer{Alias: "gmail", Label: "Gmail", Kind: model.KindConnector, Connector: &conn, GrantMode: model.GrantPersonal}, &c.member.ID)
	notify.GrantExpired(ctx, d, grant, "refresh failed")
	sent := box.take()
	m, ok := sent["member@acme.test"]
	if len(sent) != 1 || !ok {
		t.Fatalf("recipients: %v", recipients(sent))
	}
	if want := app + "/gateways/payroll/connect?connect=" + ts.ID; !links(m, want) {
		t.Fatalf("personal link, want %s: %s", want, m.Text)
	}
}

// A grant whose server or gateway is gone warns nobody.
func TestGrantExpiredForARemovedSource(t *testing.T) {
	c := newCompany(t)
	ctx := context.Background()
	box := &outbox{}
	d := notify.Deps{Store: c.st, Redis: testutil.Redis(t), Mailer: box, AppURL: app}
	ts, grant := c.source(t, store.NewToolServer{Alias: "notion", Label: "Notion", URL: "https://mcp.notion.test/mcp", Transport: "http"}, nil)
	if err := c.st.DeleteToolServer(ctx, c.env.ID, ts.ID); err != nil {
		t.Fatal(err)
	}
	notify.GrantExpired(ctx, d, grant, "x")
	_, other := c.source(t, store.NewToolServer{Alias: "linear", Label: "Linear", URL: "https://mcp.linear.test/mcp", Transport: "http"}, nil)
	if err := c.st.DeleteEnvironment(ctx, c.env.ID); err != nil {
		t.Fatal(err)
	}
	notify.GrantExpired(ctx, d, other, "x")
	if sent := box.take(); len(sent) != 0 {
		t.Fatalf("warned about a removed source: %v", recipients(sent))
	}
	notify.GrantExpired(ctx, d, nil, "x")
}
