package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

const userCols = `id, email, name, password_hash, email_verified_at, is_staff, totp_secret_enc, totp_enabled_at,
	suspended_at, suspended_reason, deleted_at, locale, created_at, updated_at,
	attribution_source, attribution_medium, attribution_campaign, attribution_content, attribution_term,
	attribution_twclid, attribution_landing_page, attribution_referrer, attribution_captured_at, 
	attribution_advertising_consent, attribution_advertising_consent_at, x_ads_opted_out_at`

// CreateUser inserts a user. Email uniqueness is case-insensitive.
func (s *Store) CreateUser(ctx context.Context, email, name string, passwordHash *string, verified bool, staff bool) (*model.User, error) {
	var verifiedAt *time.Time
	if verified {
		now := time.Now()
		verifiedAt = &now
	}
	return one[model.User](ctx, s.db, `insert into users (id, email, name, password_hash, email_verified_at, is_staff)
		values ($1, $2, $3, $4, $5, $6) returning `+userCols,
		ids.NewString(), strings.TrimSpace(email), strings.TrimSpace(name), passwordHash, verifiedAt, staff)
}

func (s *Store) UserByID(ctx context.Context, id string) (*model.User, error) {
	return one[model.User](ctx, s.db, `select `+userCols+` from users where id = $1 and deleted_at is null`, id)
}

func (s *Store) UserByEmail(ctx context.Context, email string) (*model.User, error) {
	return one[model.User](ctx, s.db, `select `+userCols+` from users where lower(email) = lower($1) and deleted_at is null`, strings.TrimSpace(email))
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from users where deleted_at is null`).Scan(&n)
	return n, wrap(err)
}

func (s *Store) UpdateUserProfile(ctx context.Context, id, name, email string) error {
	return execOne(ctx, s.db, `update users set name = $2, email = $3, updated_at = now() where id = $1 and deleted_at is null`, id, name, email)
}

// SetUserLocale records the language chosen in the settings; empty hands
// the choice back to the browser.
func (s *Store) SetUserLocale(ctx context.Context, id, locale string) error {
	return execOne(ctx, s.db, `update users set locale = $2, updated_at = now() where id = $1 and deleted_at is null`, id, locale)
}

func (s *Store) SetUserPassword(ctx context.Context, id, hash string) error {
	return execOne(ctx, s.db, `update users set password_hash = $2, updated_at = now() where id = $1`, id, hash)
}

func (s *Store) MarkEmailVerified(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update users set email_verified_at = coalesce(email_verified_at, now()), updated_at = now() where id = $1`, id)
}

func (s *Store) SetUserStaff(ctx context.Context, id string, staff bool) error {
	return execOne(ctx, s.db, `update users set is_staff = $2, updated_at = now() where id = $1`, id, staff)
}

// SetUserAttribution records marketing attribution data from the first visit.
func (s *Store) SetUserAttribution(ctx context.Context, id, source, medium, campaign, content, term, twclid, landingPage, referrer string, advertisingConsent bool, consentAt, capturedAt time.Time) error {
	var consentAtPtr *time.Time
	if advertisingConsent {
		consentAtPtr = &consentAt
	}
	return execOne(ctx, s.db, `update users set
		attribution_source = $2, attribution_medium = $3, attribution_campaign = $4,
		attribution_content = $5, attribution_term = $6, attribution_twclid = $7,
		attribution_landing_page = $8, attribution_referrer = $9,
		attribution_captured_at = $10, attribution_advertising_consent = $11,
		attribution_advertising_consent_at = $12,
		updated_at = now()
		where id = $1 and attribution_captured_at is null`,
		id, nullIfEmpty(source), nullIfEmpty(medium), nullIfEmpty(campaign),
		nullIfEmpty(content), nullIfEmpty(term), nullIfEmpty(twclid),
		nullIfEmpty(landingPage), nullIfEmpty(referrer), capturedAt, advertisingConsent, consentAtPtr)
}

// SetUserXAdsOptOut records X Ads withdrawal and erases attribution data.
func (s *Store) SetUserXAdsOptOut(ctx context.Context, id string, optedOut bool) error {
	if optedOut {
		return execOne(ctx, s.db, `update users set
			x_ads_opted_out_at = now(),
			attribution_twclid = null,
			attribution_source = null,
			attribution_medium = null,
			attribution_campaign = null,
			attribution_content = null,
			attribution_term = null,
			updated_at = now()
			where id = $1`, id)
	}
	return execOne(ctx, s.db, `update users set x_ads_opted_out_at = null, updated_at = now() where id = $1`, id)
}

func (s *Store) SetUserTOTP(ctx context.Context, id string, secretEnc []byte, enabled bool) error {
	if enabled {
		return execOne(ctx, s.db, `update users set totp_secret_enc = $2, totp_enabled_at = now(), updated_at = now() where id = $1`, id, secretEnc)
	}
	return execOne(ctx, s.db, `update users set totp_secret_enc = $2, totp_enabled_at = null, updated_at = now() where id = $1`, id, secretEnc)
}

func (s *Store) SuspendUser(ctx context.Context, id string, reason string, suspend bool) error {
	if suspend {
		return execOne(ctx, s.db, `update users set suspended_at = now(), suspended_reason = $2, updated_at = now() where id = $1`, id, reason)
	}
	return execOne(ctx, s.db, `update users set suspended_at = null, suspended_reason = null, updated_at = now() where id = $1`, id)
}

// SoftDeleteUser anonymizes and marks the user deleted; sessions and tokens go
// with it through cascades on hard delete later.
func (s *Store) SoftDeleteUser(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update users set deleted_at = now(), email = 'deleted+' || id || '@exorails.invalid', name = '', password_hash = null,
		totp_secret_enc = null, updated_at = now() where id = $1 and deleted_at is null`, id)
}

// ---- OAuth identities ----

func (s *Store) IdentityByProvider(ctx context.Context, provider, uid string) (*model.OAuthIdentity, error) {
	return one[model.OAuthIdentity](ctx, s.db, `select id, user_id, provider, provider_uid, email, created_at from oauth_identities where provider = $1 and provider_uid = $2`, provider, uid)
}

func (s *Store) CreateIdentity(ctx context.Context, userID, provider, uid string, email *string) error {
	_, err := exec(ctx, s.db, `insert into oauth_identities (id, user_id, provider, provider_uid, email) values ($1, $2, $3, $4, $5)`, ids.NewString(), userID, provider, uid, email)
	return err
}

func (s *Store) IdentitiesByUser(ctx context.Context, userID string) ([]model.OAuthIdentity, error) {
	return many[model.OAuthIdentity](ctx, s.db, `select id, user_id, provider, provider_uid, email, created_at from oauth_identities where user_id = $1 order by created_at`, userID)
}

// ---- Sessions ----

const sessionCols = `id, user_id, expires_at, ip, ua, last_seen_at, totp_verified_at, sudo_until, created_at`

func (s *Store) CreateSession(ctx context.Context, tokenHash, userID string, ttl time.Duration, ip, ua string, totpVerified bool) (*model.Session, error) {
	var tv *time.Time
	if totpVerified {
		now := time.Now()
		tv = &now
	}
	return one[model.Session](ctx, s.db, `insert into sessions (id, user_id, expires_at, ip, ua, totp_verified_at) values ($1, $2, $3, $4, $5, $6) returning `+sessionCols,
		tokenHash, userID, time.Now().Add(ttl), nullIfEmpty(ip), nullIfEmpty(ua), tv)
}

func (s *Store) SessionByHash(ctx context.Context, hash string) (*model.Session, error) {
	return one[model.Session](ctx, s.db, `select `+sessionCols+` from sessions where id = $1 and expires_at > now()`, hash)
}

func (s *Store) TouchSession(ctx context.Context, hash string) error {
	_, err := exec(ctx, s.db, `update sessions set last_seen_at = now() where id = $1 and last_seen_at < now() - interval '1 minute'`, hash)
	return err
}

func (s *Store) MarkSessionTOTP(ctx context.Context, hash string) error {
	return execOne(ctx, s.db, `update sessions set totp_verified_at = now() where id = $1`, hash)
}

func (s *Store) SetSessionSudo(ctx context.Context, hash string, until time.Time) error {
	return execOne(ctx, s.db, `update sessions set sudo_until = $2 where id = $1`, hash, until)
}

func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := exec(ctx, s.db, `delete from sessions where id = $1`, hash)
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID string, keepHash string) (int64, error) {
	return exec(ctx, s.db, `delete from sessions where user_id = $1 and id <> $2`, userID, keepHash)
}

func (s *Store) SessionsByUser(ctx context.Context, userID string) ([]model.Session, error) {
	return many[model.Session](ctx, s.db, `select `+sessionCols+` from sessions where user_id = $1 and expires_at > now() order by last_seen_at desc`, userID)
}

func (s *Store) PurgeExpiredSessions(ctx context.Context) (int64, error) {
	return exec(ctx, s.db, `delete from sessions where expires_at < now()`)
}

// ---- Email tokens (magic links, verification, resets, invites) ----

func (s *Store) CreateEmailToken(ctx context.Context, userID *string, email, purpose, tokenHash string, ttl time.Duration, meta any) error {
	m, _ := json.Marshal(meta)
	if meta == nil {
		m = []byte("{}")
	}
	_, err := exec(ctx, s.db, `insert into email_tokens (id, user_id, email, purpose, token_hash, meta, expires_at) values ($1, $2, $3, $4, $5, $6, $7)`,
		ids.NewString(), userID, email, purpose, tokenHash, m, time.Now().Add(ttl))
	return err
}

// ConsumeEmailToken atomically marks a live token used and returns it.
func (s *Store) ConsumeEmailToken(ctx context.Context, tokenHash, purpose string) (*model.EmailToken, error) {
	return one[model.EmailToken](ctx, s.db, `update email_tokens set used_at = now() where token_hash = $1 and purpose = $2 and used_at is null and expires_at > now()
		returning id, user_id, email, purpose, token_hash, meta, expires_at, used_at, created_at`, tokenHash, purpose)
}

func (s *Store) PurgeEmailTokens(ctx context.Context) (int64, error) {
	return exec(ctx, s.db, `delete from email_tokens where expires_at < now() - interval '7 days'`)
}

// ---- Personal API tokens ----

const apiTokenCols = `id, user_id, org_id, name, token_hash, prefix, scopes, last_used_at, revoked_at, created_at`

func (s *Store) CreateAPIToken(ctx context.Context, userID, orgID, name, tokenHash, prefix string, scopes []string) (*model.APIToken, error) {
	return one[model.APIToken](ctx, s.db, `insert into api_tokens (id, user_id, org_id, name, token_hash, prefix, scopes) values ($1, $2, $3, $4, $5, $6, $7) returning `+apiTokenCols,
		ids.NewString(), userID, orgID, name, tokenHash, prefix, scopes)
}

func (s *Store) APITokenByHash(ctx context.Context, hash string) (*model.APIToken, error) {
	return one[model.APIToken](ctx, s.db, `select `+apiTokenCols+` from api_tokens where token_hash = $1 and revoked_at is null`, hash)
}

func (s *Store) TouchAPIToken(ctx context.Context, id string) {
	_, _ = exec(ctx, s.db, `update api_tokens set last_used_at = now() where id = $1`, id)
}

func (s *Store) APITokensByUser(ctx context.Context, userID string) ([]model.APIToken, error) {
	return many[model.APIToken](ctx, s.db, `select `+apiTokenCols+` from api_tokens where user_id = $1 and revoked_at is null order by created_at desc`, userID)
}

func (s *Store) RevokeAPIToken(ctx context.Context, userID, id string) error {
	return execOne(ctx, s.db, `update api_tokens set revoked_at = now() where id = $1 and user_id = $2 and revoked_at is null`, id, userID)
}

func (s *Store) RevokeAllAPITokens(ctx context.Context, userID string) (int64, error) {
	return exec(ctx, s.db, `update api_tokens set revoked_at = now() where user_id = $1 and revoked_at is null`, userID)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
