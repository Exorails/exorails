-- +goose Up

-- Isolated browser per gateway (docs/browser-connector-plan.md).
-- Pro stays $6/mo without Chrome and offers an optional $9/mo add-on;
-- Team ($49/mo) includes personal and shared isolated browsers.
alter table orgs add column browser_addon_status text not null default 'none';
alter table orgs add column browser_addon_subscription_id text;
alter table orgs add column browser_addon_period_end timestamptz;
alter table orgs add column browser_addon_cancel_at timestamptz;

-- Plan browser entitlements: boolean flags stay in features jsonb; numeric quotas & add-on price are typed columns.
alter table plan_definitions
  add column browser_addon_cents integer not null default 0,
  add column browser_minutes_monthly integer not null default 0,
  add column browser_max_concurrent integer not null default 0;

update plan_definitions set features = features || '{"browser":false,"browser_shared":false}'::jsonb, browser_addon_cents = 0, browser_minutes_monthly = 0, browser_max_concurrent = 0 where code = 'free';
update plan_definitions set features = features || '{"browser":false,"browser_shared":false}'::jsonb, browser_addon_cents = 900, browser_minutes_monthly = 1200, browser_max_concurrent = 1 where code = 'pro';
update plan_definitions set features = features || '{"browser":true,"browser_shared":true}'::jsonb, browser_addon_cents = 0, browser_minutes_monthly = 3600, browser_max_concurrent = 5 where code = 'team';
update plan_definitions set features = features || '{"browser":true,"browser_shared":true}'::jsonb, browser_addon_cents = 0, browser_minutes_monthly = -1, browser_max_concurrent = 20 where code = 'enterprise';

create table env_browser_settings (
    env_id               uuid primary key references environments(id) on delete cascade,
    enabled              boolean not null default false,
    mode                 text not null default 'personal' check (mode in ('personal', 'shared')),
    shared_viewer_access text not null default 'admins' check (shared_viewer_access in ('admins', 'members')),
    policy_mode          text not null default 'open' check (policy_mode in ('open', 'allowlist', 'blacklist')),
    policy_domains       text[] not null default '{}',
    updated_at           timestamptz not null default now()
);

create table browser_workers (
    id                        uuid primary key,
    name                      text not null,
    region                    text not null default 'eu',
    control_url               text not null unique,
    viewer_url                text not null,
    control_secret_ciphertext bytea not null,
    max_sessions              int not null default 16,
    enabled                   boolean not null default true,
    draining                  boolean not null default false,
    created_at                timestamptz not null default now(),
    updated_at                timestamptz not null default now()
);

create table browser_profiles (
    id              uuid primary key,
    org_id          uuid not null references orgs(id) on delete cascade,
    env_id          uuid not null references environments(id) on delete cascade,
    user_id         uuid references users(id) on delete cascade,
    mode            text not null check (mode in ('personal', 'shared')),
    storage_key     text not null,
    dek_ciphertext  bytea not null,
    dek_key_version int not null default 1,
    status          text not null default 'idle',
    worker_id       uuid references browser_workers(id) on delete set null,
    worker_url      text,
    archive_bytes   bigint not null default 0,
    last_active_at  timestamptz,
    created_at      timestamptz not null default now(),
    updated_at      timestamptz not null default now()
);

create unique index idx_browser_profiles_personal on browser_profiles (env_id, user_id) where user_id is not null;
create unique index idx_browser_profiles_shared on browser_profiles (env_id) where user_id is null;
create index idx_browser_profiles_org_user on browser_profiles (org_id, user_id);

create table browser_sessions (
    id             uuid primary key,
    profile_id     uuid not null references browser_profiles(id) on delete cascade,
    org_id         uuid not null references orgs(id) on delete cascade,
    env_id         uuid not null references environments(id) on delete cascade,
    started_by     uuid references users(id) on delete set null,
    started_at     timestamptz not null default now(),
    ended_at       timestamptz,
    active_seconds int not null default 0,
    end_reason     text
);

create index idx_browser_sessions_org_started on browser_sessions (org_id, started_at desc);
create index idx_browser_sessions_profile_open on browser_sessions (profile_id) where ended_at is null;

-- +goose Down
drop table if exists browser_sessions;
drop table if exists browser_profiles;
drop table if exists browser_workers;
drop table if exists env_browser_settings;
alter table orgs drop column if exists browser_addon_cancel_at;
alter table orgs drop column if exists browser_addon_period_end;
alter table orgs drop column if exists browser_addon_subscription_id;
alter table plan_definitions drop column if exists browser_max_concurrent;
alter table plan_definitions drop column if exists browser_minutes_monthly;
alter table plan_definitions drop column if exists browser_addon_cents;
alter table orgs drop column if exists browser_addon_status;
