package db_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Exorails/exorails/backend/internal/db"
)

const defaultTestDB = "postgres://exorails@127.0.0.1:55432/exorails_test?sslmode=disable"

// freshDB creates an empty database next to the test database, migrated
// from 00001, and drops it when the test ends. The shared test database
// cannot show what a fresh production database looks like: it carries the
// rows and the history of every run before.
func freshDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("TEST_DATABASE_URL")
	if raw == "" {
		raw = defaultTestDB
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := db.Connect(ctx, raw, 2)
	if err != nil {
		t.Skipf("test database not reachable (%v)", err)
	}
	t.Cleanup(admin.Close)
	name := fmt.Sprintf("exorails_fresh_%x", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `create database `+name); err != nil {
		t.Skipf("cannot create a database (%v)", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = admin.Exec(c, `drop database if exists `+name+` with (force)`)
	})
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := db.Connect(ctx, u.String(), 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate a fresh database: %v", err)
	}
	return pool
}

// TestFreshDatabase: every migration applies to an empty database, and
// what it ends with is Exorails: no table, view, function, text search
// configuration or column of Clemali's assistant; the gateway's plan grid
// with Pro public again; documentation links on exorails.net; what stays
// from 00019 to 00037 (access lists, personal grants, locales) in place.
func TestFreshDatabase(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	exists := func(sql string, args ...any) bool {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, sql, args...).Scan(&ok); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return ok
	}

	for _, rel := range []string{
		"conversations", "messages", "assistant_actions", "assistant_gaps", "assistant_files",
		"bot_installs", "bot_threads", "bot_identities",
		"knowledge_folders", "knowledge_orgs", "knowledge_usage",
		"kb_sources", "kb_cursors", "kb_folders", "kb_documents", "kb_links", "kb_chunks", "kb_vectors", "kb_embed_models", "kb_denials",
		"kb_visible",
	} {
		if exists(`select to_regclass($1) is not null`, "public."+rel) {
			t.Errorf("%s is still there", rel)
		}
	}
	if exists(`select exists (select 1 from pg_proc where proname in ('kb_tsv', 'kb_name'))`) {
		t.Error("a kb_* function is still there")
	}
	if exists(`select exists (select 1 from pg_ts_config where cfgname = 'kb_text') or exists (select 1 from pg_ts_dict where dictname in ('kb_fr_stop', 'kb_en_stop'))`) {
		t.Error("the kb_text search configuration or its dictionaries are still there")
	}
	for table, cols := range map[string][]string{
		"environments":     {"audience", "avatar", "instructions", "starters", "behaviour"},
		"tool_servers":     {"usage"},
		"orgs":             {"conversation_retention_days", "join_domain"},
		"plan_definitions": {"max_knowledge_docs", "max_knowledge_chunks", "knowledge_sync_minutes"},
	} {
		for _, col := range cols {
			if exists(`select exists (select 1 from information_schema.columns where table_schema = 'public' and table_name = $1 and column_name = $2)`, table, col) {
				t.Errorf("%s.%s is still there", table, col)
			}
		}
	}
	for table, cols := range map[string][]string{
		"environments":        {"open_to_all"},
		"environment_members": {"env_id", "user_id", "role"},
		"tool_servers":        {"grant_mode"},
		"oauth_grants":        {"user_id"},
		"users":               {"locale"},
		"orgs":                {"billing_currency"},
	} {
		for _, col := range cols {
			if !exists(`select exists (select 1 from information_schema.columns where table_schema = 'public' and table_name = $1 and column_name = $2)`, table, col) {
				t.Errorf("%s.%s is missing", table, col)
			}
		}
	}

	type plan struct {
		monthly, yearly, block, seats, extra, retention, audit int
		calls                                                  int64
		envs, tools, skills                                    *int
		features                                               map[string]bool
		public                                                 bool
	}
	n := func(v int) *int { return &v }
	want := map[string]plan{
		"free": {0, 0, 0, 1, 0, 24, 0, 10000, n(2), n(10), n(5),
			map[string]bool{"spend_cap": false, "shared_envs": false, "sso": false, "access_review": false, "email_support": false, "overage": false, "browser": false, "browser_shared": false}, true},
		"pro": {600, 6000, 500, 1, 0, 720, 0, 100000, nil, nil, n(15),
			map[string]bool{"spend_cap": true, "shared_envs": false, "sso": false, "access_review": false, "email_support": true, "overage": true, "browser": false, "browser_shared": false}, true},
		"team": {4900, 49000, 400, 5, 800, 2160, 90, 500000, nil, nil, nil,
			map[string]bool{"spend_cap": true, "shared_envs": true, "sso": true, "access_review": true, "email_support": true, "overage": true, "browser": true, "browser_shared": true}, true},
		"enterprise": {150000, 1500000, 0, 0, 0, 8760, 365, 0, nil, nil, nil,
			map[string]bool{"spend_cap": false, "shared_envs": true, "sso": true, "access_review": true, "email_support": true, "overage": false,
				"unlimited_calls": true, "self_hosted": true, "saml": true, "sla": true, "browser": true, "browser_shared": true}, true},
	}
	rows, err := pool.Query(ctx, `select code, base_cents_monthly, base_cents_yearly, block_cents, included_seats, extra_seat_cents, call_log_retention_hours, audit_retention_days,
		included_calls, block_size, max_envs, max_tools_per_env, max_skills_per_env, features, stripe_price_ids, public from plan_definitions order by sort`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var code string
		var got plan
		var blockSize int
		var features, prices []byte
		if err := rows.Scan(&code, &got.monthly, &got.yearly, &got.block, &got.seats, &got.extra, &got.retention, &got.audit,
			&got.calls, &blockSize, &got.envs, &got.tools, &got.skills, &features, &prices, &got.public); err != nil {
			t.Fatal(err)
		}
		seen[code] = true
		w, ok := want[code]
		if !ok {
			t.Errorf("unexpected plan %s", code)
			continue
		}
		if got.monthly != w.monthly || got.yearly != w.yearly || got.block != w.block || got.seats != w.seats || got.extra != w.extra ||
			got.retention != w.retention || got.audit != w.audit || got.calls != w.calls || blockSize != 100000 || got.public != w.public {
			t.Errorf("%s: %+v, want %+v (block size %d)", code, got, w, blockSize)
		}
		for _, p := range []struct {
			name      string
			got, want *int
		}{{"max_envs", got.envs, w.envs}, {"max_tools_per_env", got.tools, w.tools}, {"max_skills_per_env", got.skills, w.skills}} {
			if (p.got == nil) != (p.want == nil) || (p.got != nil && *p.got != *p.want) {
				t.Errorf("%s.%s: %v, want %v", code, p.name, p.got, p.want)
			}
		}
		var f map[string]bool
		if err := json.Unmarshal(features, &f); err != nil {
			t.Fatal(err)
		}
		if len(f) != len(w.features) {
			t.Errorf("%s features: %v, want %v", code, f, w.features)
		}
		for k, v := range w.features {
			if f[k] != v {
				t.Errorf("%s feature %s: %v, want %v", code, k, f[k], v)
			}
		}
		if string(prices) != "{}" {
			t.Errorf("%s: stripe price ids %s, want none", code, prices)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(want) {
		t.Errorf("plans: %v", seen)
	}

	if exists(`select exists (select 1 from catalog_entries where docs_url like '%clemali.com%')`) {
		t.Error("a catalogue documentation link still points at clemali.com (moved there by 00025)")
	}
	if !exists(`select exists (select 1 from catalog_entries where docs_url = 'https://exorails.net/docs/connectors#gmail')`) {
		t.Error("the Gmail connector's documentation link is not on exorails.net")
	}
}
