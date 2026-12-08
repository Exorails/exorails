package store

import (
	"context"
)

// ---- Who may use an environment, and the keys of those who no longer may ----
//
// One rule, written once here and read by the API, the gateway and the
// chat bots: a person may use an environment when they belong to its
// company and are one of its owners or admins, or the environment is open to
// the whole company, or they are on its list (environment_members). A
// deleted person, a deleted environment or another company's environment never
// qualifies. The revocations below apply the same rule inside their UPDATE,
// so a concurrent change of role or list is read where it is decided.

// mayUsePredicate is the SQL condition "the person whose id is the
// expression user may use the environment e", for a query that has the
// alias e on environments. Its own aliases (may_m, may_u, may_em) are
// spelled so that no caller's alias is shadowed: user is read in the
// scope of the caller's query, and "m.user_id" inside it would otherwise
// compare the membership with itself.
func mayUsePredicate(user string) string {
	return `exists (select 1 from memberships may_m join users may_u on may_u.id = may_m.user_id and may_u.deleted_at is null
		where may_m.org_id = e.org_id and may_m.user_id = ` + user + `
		  and (may_m.role in ('owner', 'admin') or e.open_to_all
		       or exists (select 1 from environment_members may_em where may_em.env_id = e.id and may_em.user_id = may_m.user_id)))`
}

// MayUseEnv reports whether a person may use an environment of an
// organization: an owner or admin of the company, anyone in it when the
// environment is open to all, else only the people on its list.
func (s *Store) MayUseEnv(ctx context.Context, orgID, envID, userID string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `select exists (select 1 from environments e
		where e.id = $2::uuid and e.org_id = $1::uuid and e.deleted_at is null and `+mayUsePredicate("$3::uuid")+`)`, orgID, envID, userID).Scan(&ok)
	return ok, wrap(err)
}

// CountEnvAudience counts the people who may use an environment, by the
// rule MayUseEnv applies: its company's owners and admins, everyone in it
// when the environment is open to all, else the people on its list who are
// still in the company.
func (s *Store) CountEnvAudience(ctx context.Context, orgID, envID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from memberships who join environments e on e.id = $2::uuid and e.org_id = who.org_id
		where who.org_id = $1::uuid and e.deleted_at is null and `+mayUsePredicate("who.user_id"), orgID, envID).Scan(&n)
	return n, wrap(err)
}

// RevokeEnvKeysForUserInEnv revokes every live key a person holds on one
// environment (their URL, the tokens their OAuth clients received, an
// answer's short-lived key) and returns the token hashes, for the gateway
// caches. The caller decides that the person lost access.
func (s *Store) RevokeEnvKeysForUserInEnv(ctx context.Context, envID, userID string) ([]string, error) {
	return s.revokedHashes(ctx, `update environment_keys set revoked_at = now()
		where env_id = $1 and user_id = $2 and revoked_at is null returning token_hash`, envID, userID)
}

// RevokeEnvKeysOfNonUsers revokes the live keys on an environment of every
// person who may no longer use it, as the environment stands when the
// statement runs (closed to its list: everyone neither listed nor an admin;
// open: whoever left the company). A key without a person is refused on an
// environment reserved to a list, so it is revoked there too.
func (s *Store) RevokeEnvKeysOfNonUsers(ctx context.Context, envID, orgID string) ([]string, error) {
	return s.revokedHashes(ctx, `update environment_keys k set revoked_at = now()
		from environments e
		where k.env_id = $1 and e.id = k.env_id and e.org_id = $2 and k.revoked_at is null
		  and ((k.user_id is null and not e.open_to_all)
		       or (k.user_id is not null and not `+mayUsePredicate("k.user_id")+`))
		returning k.token_hash`, envID, orgID)
}

// RevokeRestrictedKeysOfUser revokes a person's live keys on the
// environments of an organization they may no longer use: the ones reserved
// to a list they are not on, once they are no longer an owner or admin (a
// demotion). While they are still an admin nothing is revoked.
func (s *Store) RevokeRestrictedKeysOfUser(ctx context.Context, orgID, userID string) ([]string, error) {
	return s.revokedHashes(ctx, `update environment_keys k set revoked_at = now()
		from environments e
		where e.id = k.env_id and e.org_id = $1 and k.user_id = $2 and k.revoked_at is null
		  and not `+mayUsePredicate("k.user_id")+`
		returning k.token_hash`, orgID, userID)
}

// EnvIDsUsableBy lists the live environments of an organization a person
// may use: MayUseEnv for all of them in one query.
func (s *Store) EnvIDsUsableBy(ctx context.Context, orgID, userID string) ([]string, error) {
	return s.envIDs(ctx, `select e.id from environments e
		where e.org_id = $1 and e.deleted_at is null and `+mayUsePredicate("$2::uuid")+` order by e.id`, orgID, userID)
}

// EnvIDsNotUsableBy lists the live environments of an organization a person
// may not use (to forget what they connected there after a demotion).
func (s *Store) EnvIDsNotUsableBy(ctx context.Context, orgID, userID string) ([]string, error) {
	return s.envIDs(ctx, `select e.id from environments e
		where e.org_id = $1 and e.deleted_at is null and not `+mayUsePredicate("$2::uuid")+` order by e.id`, orgID, userID)
}

func (s *Store) envIDs(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, wrap(err)
		}
		out = append(out, id)
	}
	return out, wrap(rows.Err())
}

// revokedHashes runs an UPDATE … RETURNING token_hash.
func (s *Store) revokedHashes(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, wrap(err)
		}
		hashes = append(hashes, h)
	}
	return hashes, wrap(rows.Err())
}
