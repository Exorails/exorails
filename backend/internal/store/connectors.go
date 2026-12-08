package store

import (
	"context"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// ConnectorTypeStat aggregates the connectors of one type across all orgs
// for the admin monitoring page. Call figures are for the last 24 h.
type ConnectorTypeStat struct {
	Connector   string  `db:"connector" json:"connector"`
	Instances   int64   `db:"instances" json:"instances"`
	Orgs        int64   `db:"orgs" json:"orgs"`
	OK          int64   `db:"ok" json:"ok"`
	NeedsAuth   int64   `db:"needs_auth" json:"needsAuth"`
	Unreachable int64   `db:"unreachable" json:"unreachable"`
	Calls24h    int64   `db:"calls_24h" json:"calls24h"`
	Errors24h   int64   `db:"errors_24h" json:"errors24h"`
	AvgMs       float64 `db:"avg_ms" json:"avgMs"`
	P95Ms       int64   `db:"p95_ms" json:"p95Ms"`
}

// ConnectorTypeStats returns one row per connector type in use.
func (s *Store) ConnectorTypeStats(ctx context.Context) ([]ConnectorTypeStat, error) {
	return many[ConnectorTypeStat](ctx, s.db, `
		with inst as (
			select connector,
				count(*) as instances,
				count(distinct e.org_id) as orgs,
				count(*) filter (where t.status = 'ok') as ok,
				count(*) filter (where t.status = 'needs_auth') as needs_auth,
				count(*) filter (where t.status = 'unreachable') as unreachable
			from tool_servers t join environments e on e.id = t.env_id
			where t.kind = 'connector' and t.connector is not null and e.deleted_at is null
			group by connector
		),
		calls as (
			select t.connector,
				count(*) as calls_24h,
				count(*) filter (where c.status <> 'ok') as errors_24h,
				coalesce(avg(c.latency_ms), 0)::float8 as avg_ms,
				coalesce(percentile_disc(0.95) within group (order by c.latency_ms), 0)::bigint as p95_ms
			from calls c join tool_servers t on t.id = c.tool_server_id
			where c.ts >= now() - interval '24 hours' and t.kind = 'connector' and t.connector is not null
			group by t.connector
		)
		select i.connector, i.instances, i.orgs, i.ok, i.needs_auth, i.unreachable,
			coalesce(c.calls_24h, 0) as calls_24h, coalesce(c.errors_24h, 0) as errors_24h,
			coalesce(c.avg_ms, 0) as avg_ms, coalesce(c.p95_ms, 0) as p95_ms
		from inst i left join calls c on c.connector = i.connector
		order by i.instances desc, i.connector`)
}

// ConnectorInstance is one connector server, for the admin drill-down.
type ConnectorInstance struct {
	ID           string     `db:"id" json:"id"`
	OrgID        string     `db:"org_id" json:"orgId"`
	OrgName      string     `db:"org_name" json:"orgName"`
	EnvID        string     `db:"env_id" json:"envId"`
	EnvSlug      string     `db:"env_slug" json:"envSlug"`
	Connector    string     `db:"connector" json:"connector"`
	Alias        string     `db:"alias" json:"alias"`
	Status       string     `db:"status" json:"status"`
	StatusReason string     `db:"status_reason" json:"statusReason"`
	LastProbeAt  *time.Time `db:"last_probe_at" json:"lastProbeAt"`
	Calls24h     int64      `db:"calls_24h" json:"calls24h"`
	Errors24h    int64      `db:"errors_24h" json:"errors24h"`
	CreatedAt    time.Time  `db:"created_at" json:"createdAt"`
}

// ConnectorInstanceFilter narrows the instance list.
type ConnectorInstanceFilter struct {
	Connector string
	Status    string // "", "issues" (not ok), or a specific status
	Limit     int
}

// ConnectorInstances lists connector servers across orgs, optionally filtered
// to a type or to the ones with a problem, worst first.
func (s *Store) ConnectorInstances(ctx context.Context, f ConnectorInstanceFilter) ([]ConnectorInstance, error) {
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return many[ConnectorInstance](ctx, s.db, `
		select t.id, e.org_id, o.name as org_name, t.env_id, e.slug as env_slug, t.connector, t.alias, t.status, t.status_reason, t.last_probe_at,
			coalesce((select count(*) from calls c where c.tool_server_id = t.id and c.ts >= now() - interval '24 hours'), 0) as calls_24h,
			coalesce((select count(*) from calls c where c.tool_server_id = t.id and c.ts >= now() - interval '24 hours' and c.status <> 'ok'), 0) as errors_24h,
			t.created_at
		from tool_servers t
		join environments e on e.id = t.env_id
		join orgs o on o.id = e.org_id
		where t.kind = 'connector' and t.connector is not null and e.deleted_at is null
			and ($1 = '' or t.connector = $1)
			and ($2 = '' or ($2 = 'issues' and t.status <> 'ok') or t.status = $2)
		order by (t.status <> 'ok') desc, t.last_probe_at desc nulls last
		limit $3`, f.Connector, f.Status, limit)
}

var _ = model.KindConnector
