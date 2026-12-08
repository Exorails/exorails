-- +goose Up

-- Computer agents (docs/agents-design.md): one OVHcloud VPS rented monthly
-- by an organization, Claude Code and Codex preinstalled, its gateways
-- preconfigured.

-- The grid lives here like plan_definitions: admin-editable, never in the
-- code. Prices include taxes and are the same number in dollars and in
-- euros; billing.EnsureAgentPrices creates the Stripe price of each plan.
create table agent_plans (
  code            text primary key,
  name            text not null,
  ovh_plan_code   text not null,
  vcores          integer not null,
  ram_gb          integer not null,
  disk_gb         integer not null,
  price_cents     integer not null check (price_cents >= 0),
  stripe_price_id text,
  public          boolean not null default true,
  sort            integer not null default 0,
  created_at      timestamptz not null default now(),
  updated_at      timestamptz not null default now()
);

insert into agent_plans (code, name, ovh_plan_code, vcores, ram_gb, disk_gb, price_cents, public, sort) values
  ('s', 'Agent S', 'vps-2027-model1', 2, 4, 40, 999, true, 0),
  ('m', 'Agent M', 'vps-2027-model2', 4, 8, 75, 1999, true, 1),
  ('l', 'Agent L', 'vps-2027-model3', 6, 12, 100, 2999, true, 2),
  ('xl', 'Agent XL', 'vps-2027-model4', 8, 24, 200, 3999, true, 3)
on conflict (code) do nothing;

-- One row per agent, and per VPS: a VPS whose customer left keeps its row
-- (org_id null, status pooled) while OVH time remains paid. The worker
-- owns a row through a lease taken with FOR UPDATE SKIP LOCKED.
create table agents (
  id                     uuid primary key,
  org_id                 uuid references orgs(id) on delete set null,
  created_by             uuid references users(id) on delete set null,
  plan_code              text not null references agent_plans(code),
  name                   text not null default '',
  status                 text not null default 'pending_payment' check (status in (
    'pending_payment', 'allocating', 'waiting_stock', 'ordering', 'delivering', 'provisioning',
    'ready', 'suspended', 'terminating', 'terminated', 'pooled', 'needs_attention')),
  status_detail          text not null default '',
  region                 text not null default 'eu' check (region in ('eu', 'ca')),
  datacenter             text,
  ovh_cart_id            text,
  ovh_order_id           bigint,
  ovh_service_name       text,
  ovh_service_id         bigint,
  ipv4                   text,
  ipv6                   text,
  hostname               text,
  bootstrap_token_hash   text unique,
  bootstrap_expires_at   timestamptz,
  agent_token_hash       text unique,
  config_version         integer not null default 1,
  last_seen_at           timestamptz,
  claude_state           text not null default 'none' check (claude_state in ('none', 'pending', 'connected', 'error')),
  codex_state            text not null default 'none' check (codex_state in ('none', 'pending', 'connected', 'error')),
  claude_remote_url      text,
  stripe_subscription_id text unique,
  currency               text not null default 'eur' check (currency in ('usd', 'eur')),
  current_period_end     timestamptz,
  cancel_at              timestamptz,
  ovh_expiration         timestamptz,
  created_at             timestamptz not null default now(),
  ready_at               timestamptz,
  terminated_at          timestamptz,
  updated_at             timestamptz not null default now(),

  -- Worker bookkeeping (not part of the console's view).
  status_changed_at      timestamptz not null default now(),
  resume_status          text,          -- the step a needs_attention row goes back to on retry
  attempts               integer not null default 0,
  next_attempt_at        timestamptz,
  lease_until            timestamptz,
  ovh_checkout_at        timestamptz,   -- written before the checkout call, never retried blindly
  ovh_task_id            bigint,        -- the rebuild task
  bootstrap_fetched_at   timestamptz,   -- the bootstrap script is served once
  enrolled_at            timestamptz,   -- the enroll token is consumed once
  agent_token_prev_hash  text,          -- a rotated token, valid until the new one is used or 10 min
  agent_token_prev_until timestamptz,
  agent_version          text,
  report                 jsonb not null default '{}'::jsonb, -- the daemon's last status (services, metrics, accounts)
  suspended_at           timestamptz,
  alerted_at             timestamptz,   -- last staff alert in the current status (offline, slow delivery, no stock)
  wipe_task_id           bigint,        -- the erase at the end of the rental (a rebuild without bootstrap)
  wiped_at               timestamptz    -- the VPS was erased at the end of the rental
);
create index agents_org_idx on agents (org_id, created_at desc) where org_id is not null;
create index agents_status_idx on agents (status, next_attempt_at);
create unique index agents_ovh_service_live_idx on agents (ovh_service_name)
  where ovh_service_name is not null and status <> 'terminated';
create unique index agents_ovh_order_idx on agents (ovh_order_id) where ovh_order_id is not null;

-- Every transition and every OVH call result; the console shows the
-- console-safe kinds only.
create table agent_events (
  id       uuid primary key,
  agent_id uuid not null references agents(id) on delete cascade,
  at       timestamptz not null default now(),
  kind     text not null,
  detail   jsonb not null default '{}'::jsonb
);
create index agent_events_agent_idx on agent_events (agent_id, at desc);

-- The gateways preconfigured on an agent, each with its own key (kind
-- agent), revoked when the agent stops using the gateway or ends.
create table agent_gateways (
  agent_id   uuid not null references agents(id) on delete cascade,
  env_id     uuid not null references environments(id) on delete cascade,
  key_id     uuid not null references environment_keys(id) on delete cascade,
  created_at timestamptz not null default now(),
  primary key (agent_id, env_id)
);
create index agent_gateways_env_idx on agent_gateways (env_id);

-- Actions for the VPS daemon, served in the desired state until it reports
-- them done.
create table agent_actions (
  id         uuid primary key,
  agent_id   uuid not null references agents(id) on delete cascade,
  kind       text not null check (kind in ('wipe', 'stop', 'start', 'restart_remote', 'rotate_token')),
  created_at timestamptz not null default now(),
  done_at    timestamptz
);
create index agent_actions_pending_idx on agent_actions (agent_id) where done_at is null;

-- OVH stock per plan and region, refreshed by the agent_stock job.
create table agent_stock (
  plan_code   text not null references agent_plans(code) on delete cascade,
  region      text not null check (region in ('eu', 'ca')),
  datacenters text[] not null default '{}',
  checked_at  timestamptz not null default now(),
  primary key (plan_code, region)
);

-- Environment keys: a member's URL, an OAuth access token, or an agent's key.
alter table environment_keys add constraint environment_keys_kind_check check (kind in ('url', 'oauth', 'agent'));

-- +goose Down
alter table environment_keys drop constraint if exists environment_keys_kind_check;
drop table if exists agent_stock;
drop table if exists agent_actions;
drop table if exists agent_gateways;
drop table if exists agent_events;
drop table if exists agents;
drop table if exists agent_plans;
