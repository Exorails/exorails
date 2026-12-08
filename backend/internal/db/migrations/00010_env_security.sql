-- +goose Up

-- Access policy of an environment URL: how agents may present the token.
--   url    → the token may sit in the URL (/e/<slug>/<token>), in a header, or OAuth
--   header → Authorization: Bearer <token> (or OAuth); a token in the URL is refused
--   oauth  → OAuth sign-in only; plain tokens are refused
alter table environments
  add column auth_policy text not null default 'url' check (auth_policy in ('url', 'header', 'oauth')),
  add column allowed_cidrs text[] not null default '{}',
  add column key_ttl_days integer not null default 90 check (key_ttl_days >= 0 and key_ttl_days <= 365);

-- Environment URLs now expire (90 days by default; 0 = never). Existing
-- URLs get a fresh 90-day window from now so nothing breaks on deploy.
alter table environment_keys add column expiry_notified_at timestamptz null;
update environment_keys set expires_at = now() + interval '90 days'
  where kind = 'url' and expires_at is null and revoked_at is null;

-- +goose Down
alter table environment_keys drop column expiry_notified_at;
alter table environments drop column auth_policy, drop column allowed_cidrs, drop column key_ttl_days;
