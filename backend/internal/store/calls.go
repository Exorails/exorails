package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// InsertCalls bulk-inserts call log rows with COPY (routed to partitions).
func (s *Store) InsertCalls(ctx context.Context, rows []model.Call) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	src := pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
		c := rows[i]
		return []any{c.TS, c.OrgID, c.EnvID, c.KeyID, c.ToolServerID, c.ToolName, c.Agent, c.Status, c.LatencyMs, c.UpstreamMs, c.InBytes, c.OutBytes, c.ErrorCode, c.ErrorText}, nil
	})
	n, err := s.db.CopyFrom(ctx, pgx.Identifier{"calls"}, []string{"ts", "org_id", "env_id", "key_id", "tool_server_id", "tool_name", "agent", "status", "latency_ms", "upstream_ms", "in_bytes", "out_bytes", "error_code", "error_text"}, src)
	return n, wrap(err)
}

// CallFilter narrows a call log listing.
type CallFilter struct {
	EnvID    string
	OrgID    string
	Tool     string
	Status   string
	Agent    string
	Since    *time.Time
	Until    *time.Time
	CursorTS *time.Time
	CursorID int64
	Limit    int
}

const callCols = `id, ts, org_id, env_id, key_id, tool_server_id, tool_name, agent, status, latency_ms, upstream_ms, in_bytes, out_bytes, error_code, error_text`

// Calls lists call rows newest first with keyset pagination on (ts, id).
func (s *Store) Calls(ctx context.Context, f CallFilter) ([]model.Call, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	q := `select ` + callCols + ` from calls where 1=1`
	args := []any{}
	n := 0
	add := func(cond string, v any) {
		n++
		args = append(args, v)
		q += fmt.Sprintf(" and "+cond, n)
	}
	if f.EnvID != "" {
		add("env_id = $%d", f.EnvID)
	}
	if f.OrgID != "" {
		add("org_id = $%d", f.OrgID)
	}
	if f.Tool != "" {
		add("tool_name = $%d", f.Tool)
	}
	if f.Status != "" {
		add("status = $%d", f.Status)
	}
	if f.Agent != "" {
		add("agent = $%d", f.Agent)
	}
	if f.Since != nil {
		add("ts >= $%d", *f.Since)
	}
	if f.Until != nil {
		add("ts < $%d", *f.Until)
	}
	if f.CursorTS != nil {
		n += 2
		args = append(args, *f.CursorTS, f.CursorID)
		q += fmt.Sprintf(" and (ts, id) < ($%d, $%d)", n-1, n)
	}
	n++
	args = append(args, f.Limit)
	q += fmt.Sprintf(" order by ts desc, id desc limit $%d", n)
	return many[model.Call](ctx, s.db, q, args...)
}

// CallCounts returns totals for a window.
type CallCounts struct {
	Total  int64 `db:"total" json:"total"`
	Errors int64 `db:"errors" json:"errors"`
	P95    int   `db:"p95" json:"p95"`
}

func (s *Store) CallCountsSince(ctx context.Context, envID, orgID string, since time.Time) (*CallCounts, error) {
	q := `select count(*) as total, count(*) filter (where status <> 'ok') as errors, coalesce(percentile_cont(0.95) within group (order by latency_ms), 0)::int as p95 from calls where ts >= $1`
	args := []any{since}
	if envID != "" {
		q += ` and env_id = $2`
		args = append(args, envID)
	} else if orgID != "" {
		q += ` and org_id = $2`
		args = append(args, orgID)
	}
	return one[CallCounts](ctx, s.db, q, args...)
}

// ToolCallAgg is a per-tool aggregate.
type ToolCallAgg struct {
	ToolName string  `db:"tool_name" json:"toolName"`
	Calls    int64   `db:"calls" json:"calls"`
	Errors   int64   `db:"errors" json:"errors"`
	AvgMs    float64 `db:"avg_ms" json:"avgMs"`
}

func (s *Store) TopTools(ctx context.Context, envID, orgID string, since time.Time, limit int) ([]ToolCallAgg, error) {
	q := `select tool_name, count(*) as calls, count(*) filter (where status <> 'ok') as errors, coalesce(avg(latency_ms), 0)::float8 as avg_ms from calls where ts >= $1`
	args := []any{since}
	if envID != "" {
		q += ` and env_id = $2`
		args = append(args, envID)
	} else if orgID != "" {
		q += ` and org_id = $2`
		args = append(args, orgID)
	}
	q += fmt.Sprintf(` group by tool_name order by calls desc limit %d`, limit)
	return many[ToolCallAgg](ctx, s.db, q, args...)
}

// StatusAgg is a per-status aggregate.
type StatusAgg struct {
	Status string `db:"status" json:"status"`
	Calls  int64  `db:"calls" json:"calls"`
}

func (s *Store) CallsByStatus(ctx context.Context, since time.Time) ([]StatusAgg, error) {
	return many[StatusAgg](ctx, s.db, `select status, count(*) as calls from calls where ts >= $1 group by status order by calls desc`, since)
}

// DaySeries is a per-day count.
type DaySeries struct {
	Day   time.Time `db:"day" json:"day"`
	Count int64     `db:"count" json:"count"`
}

func (s *Store) CallsPerDay(ctx context.Context, since time.Time) ([]DaySeries, error) {
	return many[DaySeries](ctx, s.db, `select date_trunc('day', ts)::date as day, count(*) as count from calls where ts >= $1 group by 1 order by 1`, since)
}

// OrgCallAgg is a per-org aggregate (admin).
type OrgCallAgg struct {
	OrgID  string `db:"org_id" json:"orgId"`
	Calls  int64  `db:"calls" json:"calls"`
	Errors int64  `db:"errors" json:"errors"`
}

func (s *Store) TopOrgsByCalls(ctx context.Context, since time.Time, limit int) ([]OrgCallAgg, error) {
	return many[OrgCallAgg](ctx, s.db, fmt.Sprintf(`select org_id, count(*) as calls, count(*) filter (where status <> 'ok') as errors from calls where ts >= $1 group by org_id order by calls desc limit %d`, limit), since)
}

// KeyRateAgg finds keys with the highest call rates (abuse detection).
type KeyRateAgg struct {
	KeyID string `db:"key_id" json:"keyId"`
	EnvID string `db:"env_id" json:"envId"`
	Calls int64  `db:"calls" json:"calls"`
}

func (s *Store) TopKeysByCalls(ctx context.Context, since time.Time, limit int) ([]KeyRateAgg, error) {
	return many[KeyRateAgg](ctx, s.db, fmt.Sprintf(`select key_id, env_id, count(*) as calls from calls where ts >= $1 and key_id is not null group by key_id, env_id order by calls desc limit %d`, limit), since)
}

// ---- Partitions and retention ----

// EnsureCallPartitions creates daily partitions from today to today+ahead.
func (s *Store) EnsureCallPartitions(ctx context.Context, ahead int) error {
	day := time.Now().UTC().Truncate(24 * time.Hour)
	for i := -1; i <= ahead; i++ {
		d := day.AddDate(0, 0, i)
		name := "calls_" + d.Format("20060102")
		_, err := s.db.Exec(ctx, fmt.Sprintf(`create table if not exists %s partition of calls for values from ('%s') to ('%s')`,
			name, d.Format("2006-01-02"), d.AddDate(0, 0, 1).Format("2006-01-02")))
		if err != nil {
			return wrap(err)
		}
	}
	return nil
}

// DropCallPartitionsBefore drops daily partitions entirely older than cutoff
// and returns their names.
func (s *Store) DropCallPartitionsBefore(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := s.db.Query(ctx, `select c.relname from pg_inherits i join pg_class c on c.oid = i.inhrelid join pg_class p on p.oid = i.inhparent where p.relname = 'calls' and c.relname like 'calls_2%' order by c.relname`)
	if err != nil {
		return nil, wrap(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	var dropped []string
	for _, n := range names {
		d, err := time.Parse("20060102", n[len("calls_"):])
		if err != nil {
			continue
		}
		if d.AddDate(0, 0, 1).Before(cutoff) {
			if _, err := s.db.Exec(ctx, `drop table if exists `+n); err != nil {
				return dropped, wrap(err)
			}
			dropped = append(dropped, n)
		}
	}
	return dropped, nil
}

// DeleteCallsForOrgBefore applies per-plan retention inside partitions that
// are still alive (row-level).
func (s *Store) DeleteCallsForOrgBefore(ctx context.Context, orgID string, cutoff time.Time) (int64, error) {
	return exec(ctx, s.db, `delete from calls where org_id = $1 and ts < $2`, orgID, cutoff)
}

// ---- Daily stats ----

// RollupDay recomputes env_daily_stats for one day from the call log.
func (s *Store) RollupDay(ctx context.Context, day time.Time) (int64, error) {
	d := day.UTC().Truncate(24 * time.Hour)
	return exec(ctx, s.db, `insert into env_daily_stats (env_id, day, calls, errors, latency_sum, latency_p95)
		select env_id, $1::date, count(*), count(*) filter (where status <> 'ok'), sum(latency_ms), coalesce(percentile_cont(0.95) within group (order by latency_ms), 0)::int
		from calls where ts >= $1 and ts < $2 group by env_id
		on conflict (env_id, day) do update set calls = excluded.calls, errors = excluded.errors, latency_sum = excluded.latency_sum, latency_p95 = excluded.latency_p95`, d, d.AddDate(0, 0, 1))
}

// EnvDailyStats returns an environment's daily rollups of the last days,
// oldest first. $2 is cast: left untyped, Postgres reads current_date - $2
// as date - date, an integer, and refuses the comparison with day.
func (s *Store) EnvDailyStats(ctx context.Context, envID string, days int) ([]model.EnvDailyStat, error) {
	return many[model.EnvDailyStat](ctx, s.db, `select env_id, day, calls, errors, latency_sum, latency_p95 from env_daily_stats where env_id = $1 and day >= current_date - $2::int order by day`, envID, days)
}

// ---- Usage periods ----

const usageCols = `org_id, period, calls, included, blocks_billed, projected_cents, closed_at, updated_at`

func (s *Store) UpsertUsage(ctx context.Context, orgID, period string, calls, included int64, blocksBilled int, projected int64) error {
	_, err := exec(ctx, s.db, `insert into usage_periods (org_id, period, calls, included, blocks_billed, projected_cents) values ($1,$2,$3,$4,$5,$6)
		on conflict (org_id, period) do update set calls = greatest(usage_periods.calls, excluded.calls), included = excluded.included, blocks_billed = greatest(usage_periods.blocks_billed, excluded.blocks_billed),
		projected_cents = excluded.projected_cents, updated_at = now()`, orgID, period, calls, included, blocksBilled, projected)
	return err
}

func (s *Store) Usage(ctx context.Context, orgID, period string) (*model.UsagePeriod, error) {
	return one[model.UsagePeriod](ctx, s.db, `select `+usageCols+` from usage_periods where org_id = $1 and period = $2`, orgID, period)
}

func (s *Store) UsageHistory(ctx context.Context, orgID string, limit int) ([]model.UsagePeriod, error) {
	return many[model.UsagePeriod](ctx, s.db, fmt.Sprintf(`select `+usageCols+` from usage_periods where org_id = $1 order by period desc limit %d`, limit), orgID)
}

func (s *Store) CloseUsagePeriod(ctx context.Context, orgID, period string) error {
	_, err := exec(ctx, s.db, `update usage_periods set closed_at = now() where org_id = $1 and period = $2 and closed_at is null`, orgID, period)
	return err
}

func (s *Store) UsagePeriodsOpen(ctx context.Context, period string) ([]model.UsagePeriod, error) {
	return many[model.UsagePeriod](ctx, s.db, `select `+usageCols+` from usage_periods where period = $1 and closed_at is null`, period)
}

// ---- Overage charges ----

func (s *Store) OverageCharges(ctx context.Context, orgID, period string) ([]model.OverageCharge, error) {
	return many[model.OverageCharge](ctx, s.db, `select id, org_id, period, block_index, amount_cents, stripe_invoice_item_id, stripe_invoice_id, created_at from overage_charges where org_id = $1 and period = $2 order by block_index`, orgID, period)
}

func (s *Store) RecentOverageCharges(ctx context.Context, since time.Time) ([]model.OverageCharge, error) {
	return many[model.OverageCharge](ctx, s.db, `select id, org_id, period, block_index, amount_cents, stripe_invoice_item_id, stripe_invoice_id, created_at from overage_charges where created_at >= $1 order by created_at desc limit 500`, since)
}

// CreateOverageCharge inserts a charge; returns ErrConflict if that block was
// already billed (idempotence).
func (s *Store) CreateOverageCharge(ctx context.Context, orgID, period string, blockIndex, amountCents int, invoiceItemID, invoiceID *string) error {
	_, err := exec(ctx, s.db, `insert into overage_charges (id, org_id, period, block_index, amount_cents, stripe_invoice_item_id, stripe_invoice_id) values ($1,$2,$3,$4,$5,$6,$7)`,
		ids.NewString(), orgID, period, blockIndex, amountCents, invoiceItemID, invoiceID)
	return err
}

func (s *Store) SetOverageInvoice(ctx context.Context, orgID, period, invoiceID string) error {
	_, err := exec(ctx, s.db, `update overage_charges set stripe_invoice_id = $3 where org_id = $1 and period = $2 and stripe_invoice_id is null`, orgID, period, invoiceID)
	return err
}
