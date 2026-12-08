package worker

import (
	"context"
	"testing"

	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// newWorker is a worker on the test database, with no billing.
func newWorker(t *testing.T, cfg *config.Config) (*Worker, *store.Store) {
	t.Helper()
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	svc := service.New(cfg, st, rdb, testutil.Vault(t), mailer.Log{})
	return New(cfg, st, rdb, svc), st
}

// TestRetentionPurgesDeletedCompanyLogs: a company deleted more than 30
// days ago loses its whole audit and call log (account addresses, IP
// addresses); one deleted 5 days ago keeps what its plan
// keeps; a live company keeps its recent rows. Job runs past 30 days go,
// the latest of each job stays.
func TestRetentionPurgesDeletedCompanyLogs(t *testing.T) {
	w, st := newWorker(t, testutil.Config())
	ctx := context.Background()
	pool := st.Pool()
	u, _ := st.CreateUser(ctx, "ada@acme.dev", "Ada", nil, true, false)
	live, _ := st.CreateOrg(ctx, "Live", "team", u.ID)
	gone, _ := st.CreateOrg(ctx, "Gone", "team", u.ID)
	recent, _ := st.CreateOrg(ctx, "Recent", "team", u.ID)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, o := range []string{live.ID, gone.ID, recent.ID} {
		exec(`insert into audit_log (org_id, action, target_type, target_id, meta, ts) values ($1, 'knowledge.folders', 'tool_server', 'x', '{"added":["My Drive/RH/Salaires"]}', now() - interval '400 days')`, o)
		exec(`insert into audit_log (org_id, action, target_type, target_id, meta, ts) values ($1, 'tool.reuse_account', 'tool_server', 'x', '{"account":"compta@acme.fr"}', now() - interval '2 days')`, o)
		exec(`insert into calls (ts, org_id, env_id, tool_name, status) values (now() - interval '8 hours', $1, gen_random_uuid(), 'search_files', 'ok')`, o)
	}
	for _, o := range []string{gone.ID, recent.ID} {
		if err := st.SoftDeleteOrg(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	exec(`update orgs set deleted_at = now() - interval '31 days' where id = $1`, gone.ID)
	exec(`update orgs set deleted_at = now() - interval '5 days' where id = $1`, recent.ID)
	exec(`insert into job_runs (job, started_at, status) values ('rewrap', now() - interval '40 days', 'ok'), ('rewrap', now() - interval '35 days', 'ok'), ('usage', now() - interval '40 days', 'ok'), ('usage', now() - interval '1 minute', 'ok')`)
	if _, err := w.retention(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`select count(*) from audit_log where org_id = $1`, gone.ID) + count(`select count(*) from calls where org_id = $1`, gone.ID); n != 0 {
		t.Fatalf("a company deleted 31 days ago keeps %d log rows", n)
	}
	for name, o := range map[string]string{"live": live.ID, "deleted 5 days ago": recent.ID} {
		if a, c := count(`select count(*) from audit_log where org_id = $1`, o), count(`select count(*) from calls where org_id = $1`, o); a != 1 || c != 1 {
			t.Fatalf("%s: audit %d (the recent row only), calls %d", name, a, c)
		}
	}
	if n := count(`select count(*) from job_runs where job = 'rewrap'`); n != 1 {
		t.Fatalf("rewrap runs: %d (its latest stays)", n)
	}
	if n := count(`select count(*) from job_runs where job = 'usage' and started_at < now() - interval '30 days'`); n != 0 {
		t.Fatal("an old usage run stays")
	}
}
