package store

import (
	"context"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// ExpiringKey is an environment URL about to expire, with who holds it.
type ExpiringKey struct {
	model.EnvironmentKey
	UserEmail string `db:"user_email"`
	UserName  string `db:"user_name"`
	EnvName   string `db:"env_name"`
	EnvSlug   string `db:"env_slug"`
}

// URLKeysToRemind lists live url keys whose holder should be emailed. A key
// gets at most two reminders: one when it enters the first window (`first`,
// e.g. 14 days out) never having been notified, and one more once it enters
// the second window (`second`, e.g. 3 days out). The second reminder fires
// only when the previous one predates the second window (so a key is never
// reminded twice from inside it) and is at least a day old (so windows set
// close together cannot fire back to back).
func (s *Store) URLKeysToRemind(ctx context.Context, first, second time.Duration, limit int) ([]ExpiringKey, error) {
	return many[ExpiringKey](ctx, s.db, `select k.id, k.env_id, k.user_id, k.kind, k.token_hash, k.token_prefix, k.label, k.oauth_client_id, k.refresh_token_hash,
			k.expires_at, k.expiry_notified_at, k.last_used_at, k.revoked_at, k.created_at,
			u.email as user_email, coalesce(u.name, '') as user_name, e.name as env_name, e.slug as env_slug
		from environment_keys k
		join environments e on e.id = k.env_id
		join users u on u.id = k.user_id
		where k.kind = 'url' and k.revoked_at is null and e.deleted_at is null
		  and k.expires_at is not null and k.expires_at > now() and k.expires_at <= now() + $1
		  and (k.expiry_notified_at is null
		       or (k.expires_at <= now() + $2
		           and k.expiry_notified_at < k.expires_at - $2
		           and k.expiry_notified_at < now() - interval '24 hours'))
		order by k.expires_at limit $3`, first, second, limit)
}

// MarkKeyExpiryNotified records that the holder was emailed.
func (s *Store) MarkKeyExpiryNotified(ctx context.Context, id string) error {
	_, err := exec(ctx, s.db, `update environment_keys set expiry_notified_at = now() where id = $1`, id)
	return err
}

// RetimeGrace is how long a URL keeps working when a shorter lifetime
// would already have expired it. Shortening the lifetime must not cut every
// running agent the instant the setting is saved: the grace leaves the
// holders a day, and the reminder job (which skips expired keys) has time to
// email them. Rotating the URL is the way to cut access immediately.
const RetimeGrace = 24 * time.Hour

// RetimeURLKeys applies a new lifetime to the live url keys of an
// environment (expires_at = created_at + ttl, never before now + RetimeGrace;
// never at all when ttl is 0) and returns their token hashes so the gateway
// caches can be refreshed. A day is 24 hours, as for a new key (KeyFor):
// days of the session's calendar would make a key re-timed across a
// daylight saving change expire an hour early or late, wherever the
// database's time zone has one.
func (s *Store) RetimeURLKeys(ctx context.Context, envID string, ttlDays int) ([]string, error) {
	// Only keys that still work are re-timed. A key left to expire is not
	// revoked, it just stops resolving, so without this an admin changing
	// the lifetime would push every discarded URL back into the future —
	// and a lifetime of "never" would resurrect them for good.
	rows, err := s.db.Query(ctx, `update environment_keys
		set expires_at = case when $2 > 0 then greatest(created_at + make_interval(hours => 24 * $2), now() + $3::interval) else null end, expiry_notified_at = null
		where env_id = $1 and kind = 'url' and revoked_at is null and (expires_at is null or expires_at > now())
		returning token_hash`, envID, ttlDays, RetimeGrace)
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

// SetEnvKeyExpiry sets when a key stops working (nil = never).
func (s *Store) SetEnvKeyExpiry(ctx context.Context, id string, at *time.Time) error {
	return execOne(ctx, s.db, `update environment_keys set expires_at = $2 where id = $1`, id, at)
}
