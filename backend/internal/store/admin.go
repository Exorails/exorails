package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// ---- Users and orgs listings (admin) ----

// UserRow is a user with derived counters for admin listings.
type UserRow struct {
	model.User
	OrgCount int `db:"org_count" json:"orgCount"`
}

func (s *Store) SearchUsers(ctx context.Context, q string, staffOnly, suspendedOnly bool, cursor string, limit int) ([]UserRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	sql := `select ` + userCols + `, (select count(*) from memberships m where m.user_id = users.id) as org_count from users where deleted_at is null`
	args := []any{}
	n := 0
	if q = strings.TrimSpace(q); q != "" {
		n++
		args = append(args, "%"+strings.ToLower(q)+"%")
		sql += fmt.Sprintf(` and (lower(email) like $%d or lower(name) like $%d or id::text = $%d)`, n, n, n)
	}
	if staffOnly {
		sql += ` and is_staff`
	}
	if suspendedOnly {
		sql += ` and suspended_at is not null`
	}
	if cursor != "" {
		n++
		args = append(args, cursor)
		sql += fmt.Sprintf(` and id < $%d`, n)
	}
	n++
	args = append(args, limit)
	sql += fmt.Sprintf(` order by id desc limit $%d`, n)
	return many[UserRow](ctx, s.db, sql, args...)
}

// OrgRow is an org with derived counters for admin listings.
type OrgRow struct {
	model.Org
	Members int   `db:"members" json:"members"`
	Envs    int   `db:"envs" json:"envs"`
	Calls   int64 `db:"calls_month" json:"callsMonth"`
}

func (s *Store) SearchOrgs(ctx context.Context, q, plan, state, cursor string, limit int) ([]OrgRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	period := time.Now().UTC().Format("200601")
	sql := `select o.` + colsWithPrefix(orgCols, "o.") + `,
		(select count(*) from memberships m where m.org_id = o.id) as members,
		(select count(*) from environments e where e.org_id = o.id and e.deleted_at is null) as envs,
		coalesce((select u.calls from usage_periods u where u.org_id = o.id and u.period = $1), 0) as calls_month
		from orgs o where o.deleted_at is null`
	args := []any{period}
	n := 1
	if q = strings.TrimSpace(q); q != "" {
		n++
		args = append(args, "%"+strings.ToLower(q)+"%")
		sql += fmt.Sprintf(` and (lower(o.name) like $%d or o.id::text = $%d or o.stripe_customer_id = $%d or exists (select 1 from memberships m join users u on u.id = m.user_id where m.org_id = o.id and lower(u.email) like $%d))`, n, n, n, n)
	}
	if plan != "" {
		n++
		args = append(args, plan)
		sql += fmt.Sprintf(` and o.plan_code = $%d`, n)
	}
	if state != "" {
		n++
		args = append(args, state)
		sql += fmt.Sprintf(` and o.plan_state = $%d`, n)
	}
	if cursor != "" {
		n++
		args = append(args, cursor)
		sql += fmt.Sprintf(` and o.id < $%d`, n)
	}
	n++
	args = append(args, limit)
	sql += fmt.Sprintf(` order by o.id desc limit $%d`, n)
	return many[OrgRow](ctx, s.db, sql, args...)
}

// EnvAdminRow is an environment with its org for admin listings.
type EnvAdminRow struct {
	model.Environment
	OrgName    string `db:"org_name" json:"orgName"`
	ToolsCount int    `db:"tools_count" json:"toolsCount"`
}

func (s *Store) SearchEnvironments(ctx context.Context, q, cursor string, limit int) ([]EnvAdminRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	sql := `select e.` + colsWithPrefix(envCols, "e.") + `, o.name as org_name, (select count(*) from tool_servers t where t.env_id = e.id) as tools_count
		from environments e join orgs o on o.id = e.org_id where e.deleted_at is null`
	args := []any{}
	n := 0
	if q = strings.TrimSpace(q); q != "" {
		n++
		args = append(args, "%"+strings.ToLower(q)+"%")
		sql += fmt.Sprintf(` and (lower(e.slug) like $%d or lower(e.name) like $%d or e.id::text = $%d or e.org_id::text = $%d or exists (select 1 from environment_keys k where k.env_id = e.id and k.token_prefix like $%d))`, n, n, n, n, n)
	}
	if cursor != "" {
		n++
		args = append(args, cursor)
		sql += fmt.Sprintf(` and e.id < $%d`, n)
	}
	n++
	args = append(args, limit)
	sql += fmt.Sprintf(` order by e.id desc limit $%d`, n)
	return many[EnvAdminRow](ctx, s.db, sql, args...)
}

// EnvironmentByIDAdmin returns an environment regardless of org (admin).
func (s *Store) EnvironmentByIDAdmin(ctx context.Context, id string) (*model.Environment, error) {
	return one[model.Environment](ctx, s.db, `select `+envCols+` from environments where id = $1`, id)
}

// ---- Overview counters ----

type OverviewCounts struct {
	Signups24h  int64 `db:"signups_24h" json:"signups24h"`
	Signups7d   int64 `db:"signups_7d" json:"signups7d"`
	Signups30d  int64 `db:"signups_30d" json:"signups30d"`
	Users       int64 `db:"users" json:"users"`
	Orgs        int64 `db:"orgs" json:"orgs"`
	PaidOrgs    int64 `db:"paid_orgs" json:"paidOrgs"`
	Envs        int64 `db:"envs" json:"envs"`
	ToolServers int64 `db:"tool_servers" json:"toolServers"`
	Unreachable int64 `db:"unreachable" json:"unreachable"`
	NeedsAuth   int64 `db:"needs_auth" json:"needsAuth"`
}

func (s *Store) OverviewCounts(ctx context.Context) (*OverviewCounts, error) {
	return one[OverviewCounts](ctx, s.db, `select
		(select count(*) from users where created_at >= now() - interval '24 hours' and deleted_at is null) as signups_24h,
		(select count(*) from users where created_at >= now() - interval '7 days' and deleted_at is null) as signups_7d,
		(select count(*) from users where created_at >= now() - interval '30 days' and deleted_at is null) as signups_30d,
		(select count(*) from users where deleted_at is null) as users,
		(select count(*) from orgs where deleted_at is null) as orgs,
		(select count(*) from orgs where deleted_at is null and plan_code <> 'free') as paid_orgs,
		(select count(*) from environments where deleted_at is null) as envs,
		(select count(*) from tool_servers) as tool_servers,
		(select count(*) from tool_servers where status = 'unreachable') as unreachable,
		(select count(*) from tool_servers where status = 'needs_auth') as needs_auth`)
}

func (s *Store) SignupsPerDay(ctx context.Context, since time.Time) ([]DaySeries, error) {
	return many[DaySeries](ctx, s.db, `select date_trunc('day', created_at)::date as day, count(*) as count from users where created_at >= $1 and deleted_at is null group by 1 order by 1`, since)
}

func (s *Store) RecentUsers(ctx context.Context, limit int) ([]model.User, error) {
	return many[model.User](ctx, s.db, fmt.Sprintf(`select `+userCols+` from users where deleted_at is null order by created_at desc limit %d`, limit))
}

// UpstreamHostAgg aggregates tool servers by host.
type UpstreamHostAgg struct {
	Host        string     `db:"host" json:"host"`
	Servers     int        `db:"servers" json:"servers"`
	OK          int        `db:"ok" json:"ok"`
	Unreachable int        `db:"unreachable" json:"unreachable"`
	NeedsAuth   int        `db:"needs_auth" json:"needsAuth"`
	LastProbe   *time.Time `db:"last_probe" json:"lastProbe"`
}

func (s *Store) UpstreamHosts(ctx context.Context) ([]UpstreamHostAgg, error) {
	return many[UpstreamHostAgg](ctx, s.db, `select substring(url from '^[a-z]+://([^/]+)') as host, count(*) as servers,
		count(*) filter (where status = 'ok') as ok, count(*) filter (where status = 'unreachable') as unreachable, count(*) filter (where status = 'needs_auth') as needs_auth, max(last_probe_at) as last_probe
		from tool_servers group by 1 order by servers desc`)
}

// ---- Feature flags ----

func (s *Store) FeatureFlags(ctx context.Context) ([]model.FeatureFlag, error) {
	return many[model.FeatureFlag](ctx, s.db, `select key, enabled, org_ids, rollout_pct, description, updated_by, updated_at from feature_flags order by key`)
}

func (s *Store) UpsertFeatureFlag(ctx context.Context, f *model.FeatureFlag) error {
	if len(f.OrgIDs) == 0 {
		f.OrgIDs = json.RawMessage("[]")
	}
	_, err := exec(ctx, s.db, `insert into feature_flags (key, enabled, org_ids, rollout_pct, description, updated_by) values ($1,$2,$3,$4,$5,$6)
		on conflict (key) do update set enabled = excluded.enabled, org_ids = excluded.org_ids, rollout_pct = excluded.rollout_pct, description = excluded.description, updated_by = excluded.updated_by, updated_at = now()`,
		f.Key, f.Enabled, f.OrgIDs, f.RolloutPct, f.Description, f.UpdatedBy)
	return err
}

func (s *Store) DeleteFeatureFlag(ctx context.Context, key string) error {
	return execOne(ctx, s.db, `delete from feature_flags where key = $1`, key)
}

// ---- Announcements ----

func (s *Store) ActiveAnnouncements(ctx context.Context) ([]model.Announcement, error) {
	return many[model.Announcement](ctx, s.db, `select id, kind, text, audience, starts_at, ends_at, created_by, created_at from announcements where starts_at <= now() and (ends_at is null or ends_at > now()) order by starts_at desc`)
}

func (s *Store) Announcements(ctx context.Context) ([]model.Announcement, error) {
	return many[model.Announcement](ctx, s.db, `select id, kind, text, audience, starts_at, ends_at, created_by, created_at from announcements order by starts_at desc limit 100`)
}

func (s *Store) CreateAnnouncement(ctx context.Context, kind, text, audience string, startsAt time.Time, endsAt *time.Time, createdBy string) (*model.Announcement, error) {
	return one[model.Announcement](ctx, s.db, `insert into announcements (id, kind, text, audience, starts_at, ends_at, created_by) values ($1,$2,$3,$4,$5,$6,$7) returning id, kind, text, audience, starts_at, ends_at, created_by, created_at`,
		ids.NewString(), kind, text, audience, startsAt, endsAt, createdBy)
}

func (s *Store) DeleteAnnouncement(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `delete from announcements where id = $1`, id)
}

// ---- Support notes ----

func (s *Store) Notes(ctx context.Context, orgID string) ([]model.SupportNote, error) {
	return many[model.SupportNote](ctx, s.db, `select id, org_id, user_id, author_id, body, created_at from support_notes where org_id = $1 order by created_at desc`, orgID)
}

func (s *Store) AddNote(ctx context.Context, orgID *string, userID *string, authorID, body string) (*model.SupportNote, error) {
	return one[model.SupportNote](ctx, s.db, `insert into support_notes (id, org_id, user_id, author_id, body) values ($1,$2,$3,$4,$5) returning id, org_id, user_id, author_id, body, created_at`, ids.NewString(), orgID, userID, authorID, body)
}

// ---- Enterprise leads ----

const leadCols = `id, name, email, company, volume, needs, message, status, owner_id, spam_score, spam_reasons, created_at, updated_at`

// NewLead is one Enterprise form submission, already scored.
type NewLead struct {
	Name, Email, Company, Volume, Message string
	Needs                                 any
	Status                                string
	SpamScore                             int
	SpamReasons                           string
}

func (s *Store) CreateLead(ctx context.Context, in NewLead) (*model.EnterpriseLead, error) {
	b, _ := json.Marshal(in.Needs)
	if in.Needs == nil {
		b = []byte("{}")
	}
	if in.Status == "" {
		in.Status = "new"
	}
	return one[model.EnterpriseLead](ctx, s.db, `insert into enterprise_leads (id, name, email, company, volume, needs, message, status, spam_score, spam_reasons)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) returning `+leadCols,
		ids.NewString(), in.Name, in.Email, in.Company, in.Volume, b, in.Message, in.Status, in.SpamScore, in.SpamReasons)
}

// Leads lists the submissions, newest first. Without a status the ones
// filed as spam are left out: the list is for the ones worth answering.
func (s *Store) Leads(ctx context.Context, status string) ([]model.EnterpriseLead, error) {
	if status != "" {
		return many[model.EnterpriseLead](ctx, s.db, `select `+leadCols+` from enterprise_leads where status = $1 order by created_at desc limit 200`, status)
	}
	return many[model.EnterpriseLead](ctx, s.db, `select `+leadCols+` from enterprise_leads where status <> 'spam' order by created_at desc limit 200`)
}

func (s *Store) UpdateLead(ctx context.Context, id, status string, ownerID *string) error {
	return execOne(ctx, s.db, `update enterprise_leads set status = $2, owner_id = $3, updated_at = now() where id = $1`, id, status, ownerID)
}

// ---- Changelog ----

const changelogCols = `id, slug, title, body_md, tags, published_at, created_by, created_at, updated_at`

func (s *Store) Changelog(ctx context.Context, publishedOnly bool) ([]model.ChangelogEntry, error) {
	if publishedOnly {
		return many[model.ChangelogEntry](ctx, s.db, `select `+changelogCols+` from changelog_entries where published_at is not null and published_at <= now() order by published_at desc limit 100`)
	}
	return many[model.ChangelogEntry](ctx, s.db, `select `+changelogCols+` from changelog_entries order by coalesce(published_at, created_at) desc limit 200`)
}

func (s *Store) ChangelogEntry(ctx context.Context, id string) (*model.ChangelogEntry, error) {
	return one[model.ChangelogEntry](ctx, s.db, `select `+changelogCols+` from changelog_entries where id = $1 or slug = $1`, id)
}

func (s *Store) UpsertChangelog(ctx context.Context, e *model.ChangelogEntry) error {
	if e.ID == "" {
		e.ID = ids.NewString()
	}
	if e.Tags == nil {
		e.Tags = []string{}
	}
	_, err := exec(ctx, s.db, `insert into changelog_entries (id, slug, title, body_md, tags, published_at, created_by) values ($1,$2,$3,$4,$5,$6,$7)
		on conflict (id) do update set slug = excluded.slug, title = excluded.title, body_md = excluded.body_md, tags = excluded.tags, published_at = excluded.published_at, updated_at = now()`,
		e.ID, e.Slug, e.Title, e.BodyMD, e.Tags, e.PublishedAt, e.CreatedBy)
	return err
}

func (s *Store) DeleteChangelog(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `delete from changelog_entries where id = $1`, id)
}

// ---- Incidents ----

const incidentCols = `id, title, status, components, updates, started_at, resolved_at, created_at, updated_at`

func (s *Store) Incidents(ctx context.Context, openOnly bool) ([]model.Incident, error) {
	if openOnly {
		return many[model.Incident](ctx, s.db, `select `+incidentCols+` from incidents where resolved_at is null order by started_at desc`)
	}
	return many[model.Incident](ctx, s.db, `select `+incidentCols+` from incidents order by started_at desc limit 100`)
}

func (s *Store) Incident(ctx context.Context, id string) (*model.Incident, error) {
	return one[model.Incident](ctx, s.db, `select `+incidentCols+` from incidents where id = $1`, id)
}

func (s *Store) UpsertIncident(ctx context.Context, in *model.Incident) error {
	if in.ID == "" {
		in.ID = ids.NewString()
	}
	if in.Components == nil {
		in.Components = []string{}
	}
	if len(in.Updates) == 0 {
		in.Updates = json.RawMessage("[]")
	}
	_, err := exec(ctx, s.db, `insert into incidents (id, title, status, components, updates, started_at, resolved_at) values ($1,$2,$3,$4,$5,$6,$7)
		on conflict (id) do update set title = excluded.title, status = excluded.status, components = excluded.components, updates = excluded.updates, resolved_at = excluded.resolved_at, updated_at = now()`,
		in.ID, in.Title, in.Status, in.Components, in.Updates, in.StartedAt, in.ResolvedAt)
	return err
}

// ---- Job runs ----

func (s *Store) StartJobRun(ctx context.Context, job, triggeredBy string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `insert into job_runs (job, triggered_by) values ($1, $2) returning id`, job, triggeredBy).Scan(&id)
	return id, wrap(err)
}

func (s *Store) FinishJobRun(ctx context.Context, id int64, stats any, runErr error) error {
	b, _ := json.Marshal(stats)
	if stats == nil {
		b = []byte("{}")
	}
	status := "ok"
	var e *string
	if runErr != nil {
		status = "failed"
		msg := runErr.Error()
		e = &msg
	}
	_, err := exec(ctx, s.db, `update job_runs set finished_at = now(), status = $2, stats = $3, error = $4 where id = $1`, id, status, b, e)
	return err
}

// FailedStreak counts the failed runs of a job since its last success,
// looking at its latest runs only (at most limit).
func (s *Store) FailedStreak(ctx context.Context, job string, limit int) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from (
		select bool_and(status = 'failed') over (order by started_at desc rows unbounded preceding) as streak
		from (select status, started_at from job_runs where job = $1 and status <> 'running' order by started_at desc limit $2) latest
	) r where streak`, job, limit).Scan(&n)
	return n, wrap(err)
}

func (s *Store) JobRuns(ctx context.Context, limit int) ([]model.JobRun, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return many[model.JobRun](ctx, s.db, `select id, job, started_at, finished_at, status, stats, error, triggered_by from job_runs order by id desc limit $1`, limit)
}

// lastJobRunsSQL selects the latest run of each job by skipping from one
// job name to the next on job_runs_job_idx (job, started_at desc), one
// index probe per job, instead of sorting the whole table: the jobs that
// run every minute add 2,880 rows a day.
const lastJobRunsSQL = `with recursive jobs as (
		(select job from job_runs order by job limit 1)
		union all
		select (select j.job from job_runs j where j.job > jobs.job order by j.job limit 1) from jobs where jobs.job is not null
	)
	select r.id, r.job, r.started_at, r.finished_at, r.status, r.stats, r.error, r.triggered_by
	from jobs cross join lateral (select * from job_runs x where x.job = jobs.job order by x.started_at desc limit 1) r
	where jobs.job is not null`

// LastJobRuns returns the latest run per job, by job name.
func (s *Store) LastJobRuns(ctx context.Context) ([]model.JobRun, error) {
	runs, err := many[model.JobRun](ctx, s.db, lastJobRunsSQL)
	sort.Slice(runs, func(i, j int) bool { return runs[i].Job < runs[j].Job })
	return runs, err
}

// PurgeJobRuns deletes, in batches, the runs started before cutoff except
// the latest run of each job (Admin → System shows it however old).
func (s *Store) PurgeJobRuns(ctx context.Context, cutoff time.Time, batch int) (int64, error) {
	var total int64
	for {
		n, err := exec(ctx, s.db, `delete from job_runs where id in (
			select id from job_runs where started_at < $1 and id not in (select id from (`+lastJobRunsSQL+`) latest) limit $2)`, cutoff, batch)
		total += n
		if err != nil || n < int64(batch) {
			return total, err
		}
	}
}

// ---- Gateway OAuth clients & codes ----

func (s *Store) OAuthClient(ctx context.Context, id string) (*model.OAuthClient, error) {
	return one[model.OAuthClient](ctx, s.db, `select id, name, kind, redirect_uris, metadata, created_at from oauth_clients where id = $1`, id)
}

func (s *Store) UpsertOAuthClient(ctx context.Context, c *model.OAuthClient) error {
	if len(c.RedirectURIs) == 0 {
		c.RedirectURIs = json.RawMessage("[]")
	}
	if len(c.Metadata) == 0 {
		c.Metadata = json.RawMessage("{}")
	}
	_, err := exec(ctx, s.db, `insert into oauth_clients (id, name, kind, redirect_uris, metadata) values ($1,$2,$3,$4,$5)
		on conflict (id) do update set name = excluded.name, kind = excluded.kind, redirect_uris = excluded.redirect_uris, metadata = excluded.metadata`, c.ID, c.Name, c.Kind, c.RedirectURIs, c.Metadata)
	return err
}

func (s *Store) CreateOAuthCode(ctx context.Context, c *model.OAuthCode) error {
	_, err := exec(ctx, s.db, `insert into oauth_codes (code_hash, client_id, user_id, env_id, redirect_uri, code_challenge, scope, expires_at) values ($1,$2,$3,$4,$5,$6,$7,$8)`,
		c.CodeHash, c.ClientID, c.UserID, c.EnvID, c.RedirectURI, c.CodeChallenge, c.Scope, c.ExpiresAt)
	return err
}

func (s *Store) ConsumeOAuthCode(ctx context.Context, codeHash string) (*model.OAuthCode, error) {
	return one[model.OAuthCode](ctx, s.db, `update oauth_codes set used_at = now() where code_hash = $1 and used_at is null and expires_at > now()
		returning code_hash, client_id, user_id, env_id, redirect_uri, code_challenge, scope, expires_at, used_at`, codeHash)
}

func (s *Store) PurgeOAuthCodes(ctx context.Context) (int64, error) {
	return exec(ctx, s.db, `delete from oauth_codes where expires_at < now() - interval '1 day'`)
}

// ---- Environments needing retention / downgrade ----

// OrgsWithPlan lists org ids on a plan (retention job).
func (s *Store) OrgsByPlan(ctx context.Context, planCode string) ([]model.Org, error) {
	return many[model.Org](ctx, s.db, `select `+orgCols+` from orgs where plan_code = $1 and deleted_at is null`, planCode)
}

func (s *Store) AllOrgs(ctx context.Context) ([]model.Org, error) {
	return many[model.Org](ctx, s.db, `select `+orgCols+` from orgs where deleted_at is null`)
}

// AllOrgsForRetention lists the organizations the retention job applies
// to: the live ones, and the deleted ones that still have an audit or call
// log (deleted in full 30 days after the company, DeleteOrgLogs).
func (s *Store) AllOrgsForRetention(ctx context.Context) ([]model.Org, error) {
	return many[model.Org](ctx, s.db, `select `+orgCols+` from orgs o where o.deleted_at is null
		or exists (select 1 from audit_log a where a.org_id = o.id) or exists (select 1 from calls c where c.org_id = o.id)`)
}

// DeleteOrgLogs deletes the whole audit log and call log of a company.
func (s *Store) DeleteOrgLogs(ctx context.Context, orgID string) (int64, error) {
	var total int64
	for _, q := range []string{`delete from audit_log where org_id = $1`, `delete from calls where org_id = $1`} {
		n, err := exec(ctx, s.db, q, orgID)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// EnvironmentsToPurge lists environments suspended for downgrade longer than cutoff.
func (s *Store) EnvironmentsSuspendedBefore(ctx context.Context, reason string, cutoff time.Time) ([]model.Environment, error) {
	return many[model.Environment](ctx, s.db, `select `+envCols+` from environments where deleted_at is null and suspended_reason = $1 and suspended_at < $2`, reason, cutoff)
}
