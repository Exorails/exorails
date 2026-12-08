package store

import (
	"context"
)

// ---- Someone leaves: their account deleted, or removed from a company ----

// DeleteUserPersonalData deletes what a person connected for themselves, in
// one transaction, when their account is deleted: their own authorizations
// (personal grants), their sign-in identities, their place on the access
// lists of environments, and their pending email links.
// It returns the environments whose grants it deleted, for the gateway
// caches. Shared grants they authorized are the company's: see
// SharedGrantsOfLeavers.
func (s *Store) DeleteUserPersonalData(ctx context.Context, userID string) ([]string, error) {
	var envs []string
	err := s.Tx(ctx, func(tx *Store) error {
		rows, err := tx.db.Query(ctx, `delete from oauth_grants where user_id = $1 returning env_id`, userID)
		if err != nil {
			return wrap(err)
		}
		seen := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if !seen[id] {
				seen[id] = true
				envs = append(envs, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, q := range []string{
			`delete from oauth_identities where user_id = $1`,
			`delete from environment_members where user_id = $1`,
			`delete from email_tokens where user_id = $1`,
		} {
			if _, err := exec(ctx, tx.db, q, userID); err != nil {
				return err
			}
		}
		return nil
	})
	return envs, err
}

// DeleteIdentity forgets one sign-in identity.
func (s *Store) DeleteIdentity(ctx context.Context, id string) error {
	_, err := exec(ctx, s.db, `delete from oauth_identities where id = $1`, id)
	return err
}

// RemoveEnvMemberships takes a person off every access list of an
// organization they left: someone who joins again does not find a reserved
// environment open to them.
func (s *Store) RemoveEnvMemberships(ctx context.Context, orgID, userID string) error {
	_, err := exec(ctx, s.db, `delete from environment_members em using environments e
		where e.id = em.env_id and e.org_id = $1 and em.user_id = $2`, orgID, userID)
	return err
}

// LeaverGrant is a working shared authorization whose authorizer no longer
// belongs to the organization of its environment.
type LeaverGrant struct {
	GrantID      string `db:"grant_id"`
	ToolServerID string `db:"tool_server_id"`
	EnvID        string `db:"env_id"`
	OrgID        string `db:"org_id"`
	EnvName      string `db:"env_name"`
	EnvSlug      string `db:"env_slug"`
	Alias        string `db:"alias"`
	Label        string `db:"label"`
	Account      string `db:"account"`
	ActorID      string `db:"actor_id"`
}

// SharedGrantsOfLeavers lists the working shared grants whose authorizer
// (client_metadata.actor) is not a member of the organization of the
// grant's environment: removed from it, or their account deleted. orgID and
// userID, when set, narrow it to one person leaving one organization.
// Account is the address of the account the grant reads, as best known:
// what the probe or the authorization reported ("" when nothing did).
func (s *Store) SharedGrantsOfLeavers(ctx context.Context, orgID, userID string) ([]LeaverGrant, error) {
	return many[LeaverGrant](ctx, s.db, `select g.id as grant_id, g.tool_server_id, g.env_id, e.org_id, e.name as env_name, e.slug as env_slug,
			t.alias, t.label,
			coalesce(nullif(t.connector_config->>'account', ''), nullif(g.client_metadata->>'account', ''), '') as account,
			g.client_metadata->>'actor' as actor_id
		from oauth_grants g
		join environments e on e.id = g.env_id and e.deleted_at is null
		join tool_servers t on t.id = g.tool_server_id
		where g.user_id is null and g.status = 'active' and coalesce(g.client_metadata->>'actor', '') <> ''
		  and ($1 = '' or e.org_id::text = $1) and ($2 = '' or g.client_metadata->>'actor' = $2)
		  and not exists (select 1 from memberships m join users u on u.id = m.user_id and u.deleted_at is null
		                  where m.org_id = e.org_id and m.user_id::text = g.client_metadata->>'actor')
		order by e.org_id, e.name, t.alias`, orgID, userID)
}

// ExpireLeaverGrant stops a shared grant whose authorizer left: its tokens
// are dropped and it reads as expired with reason, so nothing uses it
// until someone in the company authorizes the source again. It reports
// whether the grant was still working.
func (s *Store) ExpireLeaverGrant(ctx context.Context, grantID, reason string) (bool, error) {
	n, err := exec(ctx, s.db, `update oauth_grants set status = 'expired', access_token_enc = null, refresh_token_enc = null, expires_at = null,
			last_error = $2, state_hash = null, pkce_verifier_enc = null, client_metadata = client_metadata - 'pending_actor', updated_at = now()
		where id = $1 and status = 'active'`, grantID, reason)
	return n > 0, err
}

// TransferLeaverGrant makes toActor the authorizer of a working shared
// grant whose authorizer, fromActor, left the company, when the account it
// reads is not theirs: the grant keeps working. It reports whether the
// grant was still working and still theirs.
func (s *Store) TransferLeaverGrant(ctx context.Context, grantID, fromActor, toActor string) (bool, error) {
	n, err := exec(ctx, s.db, `update oauth_grants set client_metadata = client_metadata || jsonb_build_object('actor', $3::text), updated_at = now()
		where id = $1 and status = 'active' and client_metadata->>'actor' = $2`, grantID, fromActor, toActor)
	return n > 0, err
}

// ClearFlowsStartedBy ends the authorizations a person started and did not
// complete on the shared grants of an organization's environments (they
// left it).
func (s *Store) ClearFlowsStartedBy(ctx context.Context, orgID, userID string) error {
	_, err := exec(ctx, s.db, `update oauth_grants g set state_hash = null, pkce_verifier_enc = null, client_metadata = g.client_metadata - 'pending_actor', updated_at = now()
		from environments e
		where e.id = g.env_id and e.org_id = $1 and g.user_id is null and g.client_metadata->>'pending_actor' = $2`, orgID, userID)
	return err
}
