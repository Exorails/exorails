package store

import (
	"context"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// ---- Skills ----

const skillCols = `id, org_id, source, slug, name, description, body, repository_url, path, commit_sha, upstream_sha, upstream_body,
	stars, stars_fetched_at, verified, active, sort, created_by, created_at, updated_at, (logo is not null) as has_logo`

// skillOrder puts what we vouch for first: ours, then verified, then the
// popular, then the rest by name.
const skillOrder = ` order by (source = 'exorails') desc, verified desc, stars desc nulls last, sort, name`

// SkillsCatalog lists the public catalogue: no organization, active. A
// query searches names and descriptions; a source narrows it.
func (s *Store) SkillsCatalog(ctx context.Context, q, source string, limit, offset int) ([]model.Skill, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	if offset < 0 {
		offset = 0
	}
	q = strings.TrimSpace(q)
	return many[model.Skill](ctx, s.db, `select `+skillCols+` from skills
		where org_id is null and active
		  and ($1 = '' or search @@ plainto_tsquery('simple', $1) or name ilike '%' || $1 || '%' or slug ilike '%' || $1 || '%')
		  and ($2 = '' or source = $2)`+skillOrder+` limit $3 offset $4`, q, source, limit, offset)
}

// CountSkillsCatalog is the size of the list SkillsCatalog pages through.
func (s *Store) CountSkillsCatalog(ctx context.Context, q, source string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from skills
		where org_id is null and active
		  and ($1 = '' or search @@ plainto_tsquery('simple', $1) or name ilike '%' || $1 || '%' or slug ilike '%' || $1 || '%')
		  and ($2 = '' or source = $2)`, strings.TrimSpace(q), source).Scan(&n)
	return n, wrap(err)
}

// SkillsOfOrg lists the skills an organization wrote.
func (s *Store) SkillsOfOrg(ctx context.Context, orgID string) ([]model.Skill, error) {
	return many[model.Skill](ctx, s.db, `select `+skillCols+` from skills where org_id = $1 order by name`, orgID)
}

// SkillsAdminList is the staff view: everything, with optional search and
// source; "verified" and "updates" are virtual sources.
func (s *Store) SkillsAdminList(ctx context.Context, q, source string, limit int) ([]model.Skill, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return many[model.Skill](ctx, s.db, `select `+skillCols+` from skills
		where org_id is null
		  and ($1 = '' or search @@ plainto_tsquery('simple', $1) or name ilike '%' || $1 || '%' or slug ilike '%' || $1 || '%' or coalesce(repository_url, '') ilike '%' || $1 || '%')
		  and ($2 = '' or source = $2 or ($2 = 'verified' and verified) or ($2 = 'updates' and upstream_sha is not null and upstream_sha is distinct from commit_sha) or ($2 = 'inactive' and not active))`+
		skillOrder+` limit $3`, strings.TrimSpace(q), source, limit)
}

func (s *Store) SkillByID(ctx context.Context, id string) (*model.Skill, error) {
	return one[model.Skill](ctx, s.db, `select `+skillCols+` from skills where id = $1`, id)
}

// SkillBySlug finds a skill by slug in the catalogue (orgID nil) or in an
// organization's own.
func (s *Store) SkillBySlug(ctx context.Context, orgID *string, slug string) (*model.Skill, error) {
	if orgID == nil {
		return one[model.Skill](ctx, s.db, `select `+skillCols+` from skills where org_id is null and slug = $1`, slug)
	}
	return one[model.Skill](ctx, s.db, `select `+skillCols+` from skills where org_id = $1 and slug = $2`, *orgID, slug)
}

// CreateSkill inserts a skill; the id is minted here.
func (s *Store) CreateSkill(ctx context.Context, sk *model.Skill) error {
	sk.ID = ids.NewString()
	row, err := one[model.Skill](ctx, s.db, `insert into skills (id, org_id, source, slug, name, description, body, repository_url, path, commit_sha, stars, verified, active, sort, created_by)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) returning `+skillCols,
		sk.ID, sk.OrgID, sk.Source, sk.Slug, sk.Name, sk.Description, sk.Body, sk.RepositoryURL, sk.Path, sk.CommitSHA, sk.Stars, sk.Verified, sk.Active, sk.Sort, sk.CreatedBy)
	if err != nil {
		return err
	}
	*sk = *row
	return nil
}

// UpdateSkill writes the editable fields.
func (s *Store) UpdateSkill(ctx context.Context, sk *model.Skill) error {
	return execOne(ctx, s.db, `update skills set name = $2, description = $3, body = $4, verified = $5, active = $6, sort = $7, updated_at = now() where id = $1`,
		sk.ID, sk.Name, sk.Description, sk.Body, sk.Verified, sk.Active, sk.Sort)
}

func (s *Store) DeleteSkill(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `delete from skills where id = $1`, id)
}

// SkillsByEnv lists the skills attached to an environment, in the order the
// gateway registers them.
func (s *Store) SkillsByEnv(ctx context.Context, envID string) ([]model.EnvSkill, error) {
	return many[model.EnvSkill](ctx, s.db, `select `+skillCols+`, es.enabled, es.added_at from env_skills es join skills on skills.id = es.skill_id
		where es.env_id = $1 order by skills.slug`, envID)
}

// AttachSkill links a skill to an environment; attaching twice is a no-op.
func (s *Store) AttachSkill(ctx context.Context, envID, skillID string, by *string) error {
	_, err := exec(ctx, s.db, `insert into env_skills (env_id, skill_id, added_by) values ($1, $2, $3) on conflict (env_id, skill_id) do nothing`, envID, skillID, by)
	return err
}

func (s *Store) DetachSkill(ctx context.Context, envID, skillID string) error {
	return execOne(ctx, s.db, `delete from env_skills where env_id = $1 and skill_id = $2`, envID, skillID)
}

func (s *Store) SetEnvSkillEnabled(ctx context.Context, envID, skillID string, enabled bool) error {
	return execOne(ctx, s.db, `update env_skills set enabled = $3 where env_id = $1 and skill_id = $2`, envID, skillID, enabled)
}

func (s *Store) CountEnvSkills(ctx context.Context, envID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from env_skills where env_id = $1`, envID).Scan(&n)
	return n, wrap(err)
}

func (s *Store) CountSkillAttachments(ctx context.Context, skillID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from env_skills where skill_id = $1`, skillID).Scan(&n)
	return n, wrap(err)
}

// EnvsUsingSkill lists the environments to refresh after a skill changed.
func (s *Store) EnvsUsingSkill(ctx context.Context, skillID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `select env_id from env_skills where skill_id = $1`, skillID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out, nil
}

// UpsertExorailsSkills writes the skills shipped with the code: text and
// name follow the code, the row keeps its id so attachments survive.
func (s *Store) UpsertExorailsSkills(ctx context.Context, list []model.Skill) (int, error) {
	n := 0
	for _, sk := range list {
		_, err := exec(ctx, s.db, `insert into skills (id, org_id, source, slug, name, description, body, verified, active, sort)
			values ($1, null, 'exorails', $2, $3, $4, $5, true, true, $6)
			on conflict (slug) where org_id is null do update set
				name = excluded.name, description = excluded.description, body = excluded.body, source = 'exorails', verified = true, updated_at = now()`,
			ids.NewString(), sk.Slug, sk.Name, sk.Description, sk.Body, sk.Sort)
		if err != nil {
			return n, wrap(err)
		}
		n++
	}
	return n, nil
}

// UpsertGitHubSkill records a discovered skill. A new origin is inserted
// with its text pinned. A known origin keeps its served text and its admin
// decisions: a different file at the origin lands in the upstream columns
// for an admin to review.
func (s *Store) UpsertGitHubSkill(ctx context.Context, sk *model.Skill) (inserted bool, err error) {
	err = s.db.QueryRow(ctx, `insert into skills (id, org_id, source, slug, name, description, body, repository_url, path, commit_sha, stars, stars_fetched_at, verified, active, sort)
		values ($1, null, 'github', $2, $3, $4, $5, $6, $7, $8, $9, case when $9::int is null then null else now() end, false, true, 100)
		on conflict (repository_url, path) where source = 'github' do update set
			stars = coalesce(excluded.stars, skills.stars), stars_fetched_at = case when excluded.stars is null then skills.stars_fetched_at else now() end,
			upstream_sha  = case when skills.commit_sha is distinct from excluded.commit_sha then excluded.commit_sha else skills.upstream_sha end,
			upstream_body = case when skills.commit_sha is distinct from excluded.commit_sha then excluded.body else skills.upstream_body end,
			updated_at = now()
		returning (xmax = 0)`,
		ids.NewString(), sk.Slug, sk.Name, sk.Description, sk.Body, sk.RepositoryURL, sk.Path, sk.CommitSHA, sk.Stars).Scan(&inserted)
	return inserted, wrap(err)
}

// SkillSlugTaken reports whether a catalogue slug is used by another origin.
func (s *Store) SkillSlugTaken(ctx context.Context, slug, repoURL, path string) (bool, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from skills where org_id is null and slug = $1 and (repository_url is distinct from $2 or path is distinct from $3)`, slug, repoURL, path).Scan(&n)
	return n > 0, wrap(err)
}

// SkillsDueForStars lists GitHub skills whose star count is older than age.
func (s *Store) SkillsDueForStars(ctx context.Context, age time.Duration, limit int) ([]model.Skill, error) {
	return many[model.Skill](ctx, s.db, `select `+skillCols+` from skills where source = 'github' and active and repository_url is not null
		and (stars_fetched_at is null or stars_fetched_at < now() - $1::interval) order by stars_fetched_at nulls first limit $2`, age.String(), limit)
}

func (s *Store) SetSkillStars(ctx context.Context, id string, stars *int) error {
	return execOne(ctx, s.db, `update skills set stars = $2, stars_fetched_at = now() where id = $1`, id, stars)
}

// SkillsDueForRefresh lists GitHub skills whose origin was not checked for
// age, attached ones first: they are the ones a change matters to.
func (s *Store) SkillsDueForRefresh(ctx context.Context, age time.Duration, limit int) ([]model.Skill, error) {
	return many[model.Skill](ctx, s.db, `select `+skillCols+` from skills where source = 'github' and active and repository_url is not null
		and updated_at < now() - $1::interval
		order by (select count(*) from env_skills where skill_id = skills.id) desc, updated_at limit $2`, age.String(), limit)
}

// SetSkillUpstream records a newer upstream version, or clears the pending
// one when the origin is back to what is served.
func (s *Store) SetSkillUpstream(ctx context.Context, id, sha, body string) error {
	return execOne(ctx, s.db, `update skills set upstream_sha = nullif($2, ''), upstream_body = nullif($3, ''), updated_at = now() where id = $1`, id, sha, body)
}

// TouchSkill marks a skill checked without changes.
func (s *Store) TouchSkill(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update skills set updated_at = now() where id = $1`, id)
}

// ApplySkillUpstream makes the pending upstream version the served one.
func (s *Store) ApplySkillUpstream(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update skills set body = coalesce(upstream_body, body), commit_sha = coalesce(upstream_sha, commit_sha),
		upstream_sha = null, upstream_body = null, updated_at = now() where id = $1 and upstream_sha is not null`, id)
}

// SkillStats is what the admin sees at a glance.
type SkillStats struct {
	Exorails    int `json:"exorails"`
	GitHub      int `json:"github"`
	Custom      int `json:"custom"`
	Verified    int `json:"verified"`
	Updates     int `json:"updates"`
	Attachments int `json:"attachments"`
}

func (s *Store) SkillStats(ctx context.Context) (*SkillStats, error) {
	var st SkillStats
	err := s.db.QueryRow(ctx, `select
		count(*) filter (where source = 'exorails'),
		count(*) filter (where source = 'github' and active),
		count(*) filter (where source = 'custom'),
		count(*) filter (where verified and org_id is null),
		count(*) filter (where upstream_sha is not null and upstream_sha is distinct from commit_sha),
		(select count(*) from env_skills)
		from skills`).Scan(&st.Exorails, &st.GitHub, &st.Custom, &st.Verified, &st.Updates, &st.Attachments)
	return &st, wrap(err)
}

// SkillAdoption counts the environments each skill is attached to.
func (s *Store) SkillAdoption(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `select skill_id, count(*) from env_skills group by skill_id`)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if rows.Scan(&id, &n) == nil {
			out[id] = n
		}
	}
	return out, nil
}

// ---- Logos ----

// SkillsDueForLogo lists GitHub skills with no logo, never tried or tried
// before retryAge, the most starred first.
func (s *Store) SkillsDueForLogo(ctx context.Context, retryAge time.Duration, limit int) ([]model.Skill, error) {
	return many[model.Skill](ctx, s.db, `select `+skillCols+` from skills where source = 'github' and active and logo is null and repository_url is not null
		and (logo_tried_at is null or logo_tried_at < now() - $1::interval) order by stars desc nulls last, name limit $2`, retryAge.String(), limit)
}

func (s *Store) SetSkillLogo(ctx context.Context, id string, logo []byte, contentType string) error {
	return execOne(ctx, s.db, `update skills set logo = $2, logo_type = nullif($3, ''), logo_tried_at = now() where id = $1`, id, logo, contentType)
}

func (s *Store) SkillLogo(ctx context.Context, id string) (data []byte, contentType string, updatedAt time.Time, err error) {
	var ct *string
	err = s.db.QueryRow(ctx, `select logo, logo_type, coalesce(logo_tried_at, updated_at) from skills where id = $1 and logo is not null`, id).Scan(&data, &ct, &updatedAt)
	if ct != nil {
		contentType = *ct
	}
	return data, contentType, updatedAt, wrap(err)
}

// ConnectorLogoIDs maps a connector type to the catalogue entry carrying its
// logo: our own skills show the face of the system they teach.
func (s *Store) ConnectorLogoIDs(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.Query(ctx, `select connector, id from catalog_entries where kind = 'connector' and connector is not null and logo is not null and active order by verified desc, sort`)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var c, id string
		if rows.Scan(&c, &id) == nil {
			if _, dup := out[c]; !dup {
				out[c] = id
			}
		}
	}
	return out, nil
}
