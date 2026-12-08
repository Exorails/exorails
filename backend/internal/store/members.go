package store

import (
	"context"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// ---- The access list of an environment ----

// EnvMemberRow is a person on an environment's access list, joined with
// the person.
type EnvMemberRow struct {
	model.EnvMember
	Email   string `db:"email" json:"email"`
	Name    string `db:"name" json:"name"`
	OrgRole string `db:"org_role" json:"orgRole"`
}

// EnvMembers lists the people on an environment's access list.
func (s *Store) EnvMembers(ctx context.Context, envID string) ([]EnvMemberRow, error) {
	return many[EnvMemberRow](ctx, s.db, `select em.env_id, em.user_id, em.role, em.created_at, u.email, u.name, coalesce(m.role, '') as org_role
		from environment_members em join users u on u.id = em.user_id join environments e on e.id = em.env_id left join memberships m on m.org_id = e.org_id and m.user_id = em.user_id
		where em.env_id = $1 and u.deleted_at is null order by em.created_at`, envID)
}

// OrgMembersOf lists every member of the organization, for an environment
// open to everyone.
func (s *Store) OrgMembersOf(ctx context.Context, orgID, envID string) ([]EnvMemberRow, error) {
	return many[EnvMemberRow](ctx, s.db, `select $2::uuid as env_id, m.user_id, 'member' as role, m.created_at, u.email, u.name, m.role as org_role
		from memberships m join users u on u.id = m.user_id where m.org_id = $1 and u.deleted_at is null order by m.role = 'owner' desc, m.created_at`, orgID, envID)
}

func (s *Store) AddEnvMember(ctx context.Context, envID, userID, role string) error {
	_, err := exec(ctx, s.db, `insert into environment_members (env_id, user_id, role) values ($1, $2, $3) on conflict (env_id, user_id) do update set role = excluded.role`, envID, userID, role)
	return err
}

func (s *Store) RemoveEnvMember(ctx context.Context, envID, userID string) error {
	return execOne(ctx, s.db, `delete from environment_members where env_id = $1 and user_id = $2`, envID, userID)
}

func (s *Store) IsEnvMember(ctx context.Context, envID, userID string) (bool, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from environment_members where env_id = $1 and user_id = $2`, envID, userID).Scan(&n)
	return n > 0, wrap(err)
}

// EnvCountsByUser counts, per member of the organization, the environments
// they may use: the open ones plus the ones whose list names them.
func (s *Store) EnvCountsByUser(ctx context.Context, orgID string) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `select user_id, count(*) from (
		select m.user_id, e.id as env_id from memberships m join environments e on e.org_id = m.org_id where m.org_id = $1 and e.open_to_all and e.deleted_at is null
		union
		select em.user_id, em.env_id from environment_members em join environments e on e.id = em.env_id where e.org_id = $1 and e.deleted_at is null
	) x group by user_id`, orgID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, wrap(err)
		}
		out[id] = n
	}
	return out, wrap(rows.Err())
}

// EnvIDsForMember lists the environments whose access list names a member.
func (s *Store) EnvIDsForMember(ctx context.Context, orgID, userID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `select em.env_id from environment_members em join environments e on e.id = em.env_id where e.org_id = $1 and em.user_id = $2 and e.deleted_at is null`, orgID, userID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---- Activity of an organization ----

// OrgWeek is what the organization's gateways did over a window, from the
// daily rollups (env_daily_stats).
type OrgWeek struct {
	Calls  int64 `db:"calls" json:"calls"`
	Errors int64 `db:"errors" json:"errors"`
	// Envs are the environments that served at least one call.
	Envs int64 `db:"envs" json:"envs"`
}

// OrgCallsSince sums an organization's daily rollups from a day on.
func (s *Store) OrgCallsSince(ctx context.Context, orgID string, since time.Time) (*OrgWeek, error) {
	return one[OrgWeek](ctx, s.db, `select coalesce(sum(d.calls), 0)::bigint as calls, coalesce(sum(d.errors), 0)::bigint as errors,
			count(distinct d.env_id) filter (where d.calls > 0) as envs
		from env_daily_stats d join environments e on e.id = d.env_id
		where e.org_id = $1 and d.day >= $2::date`, orgID, since.UTC())
}

// DayCount is the calls of one day.
type DayCount struct {
	Day   time.Time `db:"day" json:"day"`
	Count int64     `db:"n" json:"n"`
}

// OrgCallsPerDay counts an organization's calls per day over the last days,
// oldest first, from the daily rollups; a day without calls counts zero.
func (s *Store) OrgCallsPerDay(ctx context.Context, orgID string, days int) ([]DayCount, error) {
	return many[DayCount](ctx, s.db, `select g::date as day, coalesce((select sum(d.calls) from env_daily_stats d join environments e on e.id = d.env_id
			where e.org_id = $1 and d.day = g::date), 0)::bigint as n
		from generate_series(current_date - ($2::int - 1), current_date, interval '1 day') g order by g`, orgID, days)
}
