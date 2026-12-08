package httpapi

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestSeveralAccountsOfAPerson: a person adds a second Gmail account next
// to the first (a new authorization, the first untouched), sees both,
// authorizes one of them again by its id, disconnects one alone, and a
// second authorization of an address already connected merges with it.
func TestSeveralAccountsOfAPerson(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, testutil.Vault(t), mailer.Log{})
	c := &client{t: t, app: New(cfg, st, rdb, svc)}
	ctx := context.Background()
	if cur, err := st.OAuthAppByIssuer(ctx, connectors.GoogleIssuer); err == nil {
		_ = st.DeleteOAuthApp(ctx, cur.ID)
	}
	t.Cleanup(func() {
		if cur, err := st.OAuthAppByIssuer(context.Background(), connectors.GoogleIssuer); err == nil {
			_ = st.DeleteOAuthApp(context.Background(), cur.ID)
		}
	})
	cfg.GoogleClientID, cfg.GoogleClientSecret = "exorails.apps.googleusercontent.com", "GOCSPX-test"
	if err := svc.SyncOAuthApps(ctx); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "ada@acme.dev", "name": "Ada", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d", code)
	}
	_, me := c.do("GET", "/v1/me", nil)
	c.org = me["orgs"].([]any)[0].(map[string]any)["id"].(string)
	user := me["user"].(map[string]any)["id"].(string)
	_, out := c.do("POST", "/v1/environments", map[string]any{"name": "Support"})
	slug := out["environment"].(map[string]any)["slug"].(string)
	code, out := c.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{"catalogId": "gmail"})
	if code != 201 {
		t.Fatalf("add gmail: %d %v", code, out)
	}
	toolID := out["tool"].(map[string]any)["id"].(string)
	env, err := st.EnvironmentBySlug(ctx, c.org, slug)
	if err != nil {
		t.Fatal(err)
	}
	// authorize completes a person's authorization, as the callback and
	// its probe would: tokens, then the account's address.
	authorize := func(account string) string {
		t.Helper()
		grants, err := st.PersonalGrants(ctx, toolID, user)
		if err != nil || len(grants) == 0 {
			t.Fatalf("no authorization under way: %v", err)
		}
		var g *model.OAuthGrant
		for i := range grants {
			if len(grants[i].AccessTokenEnc) == 0 {
				g = &grants[i]
			}
		}
		if g == nil {
			t.Fatal("no grant waiting for its tokens")
		}
		dek, err := svc.Creds.DEK(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Creds.StoreTokens(ctx, env, g, dek, &oauthclient.Token{AccessToken: "tok-" + account, Expiry: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGrantAccount(ctx, g.ID, account); err != nil {
			t.Fatal(err)
		}
		if err := st.DedupePersonalGrants(ctx, g.ID, toolID, user, account); err != nil {
			t.Fatal(err)
		}
		return g.ID
	}
	accounts := func() []any {
		t.Helper()
		code, out := c.do("GET", "/v1/environments/"+slug+"/connections", nil)
		if code != 200 {
			t.Fatalf("connections: %d %v", code, out)
		}
		return out["accounts"].([]any)[0].(map[string]any)["accounts"].([]any)
	}

	if code, out := c.do("POST", "/v1/environments/"+slug+"/connections/"+toolID, map[string]any{}); code != 200 || out["authorizeUrl"] == nil {
		t.Fatalf("connect: %d %v", code, out)
	}
	first := authorize("ada@perso.fr")
	code, out = c.do("POST", "/v1/environments/"+slug+"/connections/"+toolID, map[string]any{"another": true})
	if code != 200 {
		t.Fatalf("another: %d %v", code, out)
	}
	u, _ := url.Parse(out["authorizeUrl"].(string))
	if !strings.Contains(u.Query().Get("prompt"), "select_account") {
		t.Fatalf("another account lets the person choose it: %s", u)
	}
	if g, _ := st.GrantByID(ctx, first); len(g.AccessTokenEnc) == 0 || g.Status != "active" {
		t.Fatalf("the first account is untouched: %+v", g)
	}
	second := authorize("ada@pro.fr")
	if first == second || len(accounts()) != 2 {
		t.Fatalf("two accounts: %v", accounts())
	}

	// Authorizing one account again writes that one.
	if code, _ := c.do("POST", "/v1/environments/"+slug+"/connections/"+toolID, map[string]any{"grant": second}); code != 200 {
		t.Fatalf("again: %d", code)
	}
	if grants, _ := st.PersonalGrants(ctx, toolID, user); len(grants) != 2 {
		t.Fatalf("authorizing again adds no grant: %d", len(grants))
	}
	if code, out := c.do("POST", "/v1/environments/"+slug+"/connections/"+toolID, map[string]any{"grant": "01a0d7f6-0000-7000-8000-000000000000"}); code != 404 {
		t.Fatalf("someone else's grant: %d %v", code, out)
	}

	// The same address authorized as another account merges with it.
	if code, _ := c.do("POST", "/v1/environments/"+slug+"/connections/"+toolID, map[string]any{"another": true}); code != 200 {
		t.Fatal("another again")
	}
	authorize("ADA@perso.fr")
	if n := len(accounts()); n != 2 {
		t.Fatalf("the same address twice merges: %d accounts", n)
	}

	// One account disconnected alone.
	if code, out := c.do("DELETE", "/v1/environments/"+slug+"/connections/"+toolID+"?grant="+second, nil); code != 200 {
		t.Fatalf("disconnect one: %d %v", code, out)
	}
	left := accounts()
	if len(left) != 1 || left[0].(map[string]any)["account"] == "ada@pro.fr" {
		t.Fatalf("one left: %v", left)
	}
}
