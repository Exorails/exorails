package httpapi

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestSourcesOfTheSameKind: a server of a kind already in the gateway
// (a second Drive account, a second database) is added under a free name
// with a numbered label, and a database gets a credential of its own: the
// first one keeps its secret. A name chosen by the admin that is taken is
// still refused.
func TestSourcesOfTheSameKind(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, testutil.Vault(t), mailer.Log{})
	c := &client{t: t, app: New(cfg, st, rdb, svc)}
	ctx := context.Background()
	if code, _ := c.do("POST", "/v1/auth/register", map[string]any{"email": "multi@acme.dev", "name": "Ada", "password": "correct horse"}); code != 201 {
		t.Fatalf("register: %d", code)
	}
	_, me := c.do("GET", "/v1/me", nil)
	c.org = me["orgs"].([]any)[0].(map[string]any)["id"].(string)
	if err := st.SetOrgPlan(ctx, c.org, "team", "active", "month"); err != nil {
		t.Fatal(err)
	}
	_, out := c.do("POST", "/v1/environments", map[string]any{"name": "Compta"})
	slug := out["environment"].(map[string]any)["slug"].(string)
	add := func(body map[string]any) (int, map[string]any) {
		return c.do("POST", "/v1/environments/"+slug+"/tools", body)
	}

	code, out := add(map[string]any{"catalogId": "gdrive"})
	if code != 201 || out["tool"].(map[string]any)["alias"] != "gdrive" {
		t.Fatalf("first drive: %d %v", code, out)
	}
	code, out = add(map[string]any{"catalogId": "gdrive"})
	second := out["tool"].(map[string]any)
	if code != 201 || second["alias"] != "gdrive-2" || second["label"] != "Google Drive 2" {
		t.Fatalf("second drive: %d %v", code, out)
	}
	code, out = add(map[string]any{"catalogId": "gdrive", "label": "Drive compta"})
	if code != 201 || out["tool"].(map[string]any)["alias"] != "gdrive-3" || out["tool"].(map[string]any)["label"] != "Drive compta" {
		t.Fatalf("third drive: %d %v", code, out)
	}
	if code, out := add(map[string]any{"catalogId": "gdrive", "name": "gdrive"}); code != 400 || out["error"].(map[string]any)["field"] != "name" {
		t.Fatalf("a chosen name that is taken: %d %v", code, out)
	}

	// Two databases: the second one's credential does not replace the
	// first one's.
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://exorails@127.0.0.1:55432/exorails_test"
	}
	code, out = add(map[string]any{"catalogId": "postgres", "secretValue": dsn})
	if code != 201 {
		t.Fatalf("first database: %d %v", code, out)
	}
	first := out["tool"].(map[string]any)
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	code, out = add(map[string]any{"catalogId": "postgres", "secretValue": dsn + sep + "application_name=compta"})
	if code != 201 {
		t.Fatalf("second database: %d %v", code, out)
	}
	db2 := out["tool"].(map[string]any)
	if db2["alias"] != "postgres-2" || db2["secretId"] == nil || db2["secretId"] == first["secretId"] {
		t.Fatalf("second database: %v (first secret %v)", db2, first["secretId"])
	}
	_, secrets := c.do("GET", "/v1/environments/"+slug+"/secrets", nil)
	names := map[string]bool{}
	for _, s := range secrets["secrets"].([]any) {
		names[s.(map[string]any)["name"].(string)] = true
	}
	if !names["POSTGRES_DSN"] || !names["POSTGRES_DSN_2"] {
		t.Fatalf("secrets: %v", names)
	}
}
