package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestLastJobRunsUsesAnIndex: the latest run of each job is read by index
// probes, never by sorting the whole table (a year of runs every minute is
// a million rows); PurgeJobRuns keeps it whatever its age.
func TestLastJobRunsUsesAnIndex(t *testing.T) {
	pool, st := testutil.DB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `insert into job_runs (job, started_at, status)
		select 'job_' || (i % 20), now() - make_interval(mins => 2 * i), 'ok' from generate_series(1, 40000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `analyze job_runs`); err != nil {
		t.Fatal(err)
	}
	var plan []string
	rows, err := pool.Query(ctx, `explain `+store.LastJobRunsSQL)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		plan = append(plan, line)
	}
	rows.Close()
	text := strings.Join(plan, "\n")
	if !strings.Contains(text, "job_runs_job_idx") || strings.Contains(text, "Sort") || strings.Contains(text, "Seq Scan") {
		t.Fatalf("plan:\n%s", text)
	}
	last, err := st.LastJobRuns(ctx)
	if err != nil || len(last) != 20 || last[0].Job != "job_0" || last[19].Job != "job_9" {
		t.Fatalf("last runs: %d %v", len(last), err)
	}
	for _, r := range last {
		if time.Since(r.StartedAt) > 45*time.Minute {
			t.Fatalf("%s: latest started %v ago", r.Job, time.Since(r.StartedAt))
		}
	}

	// Runs past 30 days go, in batches, but a job's latest run stays.
	if _, err := pool.Exec(ctx, `insert into job_runs (job, started_at, status) values ('yearly', now() - interval '400 days', 'ok')`); err != nil {
		t.Fatal(err)
	}
	n, err := st.PurgeJobRuns(ctx, time.Now().Add(-30*24*time.Hour), 1000)
	var left, old int
	_ = pool.QueryRow(ctx, `select count(*), count(*) filter (where started_at < now() - interval '30 days') from job_runs`).Scan(&left, &old)
	// Runs every 2 minutes over 55 days: those past 30 days (i >= 21,600,
	// the one on the boundary depending on the second) go; the yearly
	// job's only run stays.
	if err != nil || n < 18400 || n > 18401 || left != 40001-int(n) || old != 1 {
		t.Fatalf("purge: deleted %d %v, left %d, of which past 30 days %d", n, err, left, old)
	}
	if _, err := st.LastJobRuns(ctx); err != nil {
		t.Fatal(err)
	}
}
