-- +goose Up

-- ---------------------------------------------------------------------------
-- Accounts
-- ---------------------------------------------------------------------------
create table users (
  id                uuid primary key,
  email             text not null,
  name              text not null default '',
  password_hash     text,
  email_verified_at timestamptz,
  is_staff          boolean not null default false,
  totp_secret_enc   bytea,
  totp_enabled_at   timestamptz,
  suspended_at      timestamptz,
  suspended_reason  text,
  deleted_at        timestamptz,
  created_at        timestamptz not null default now(),
  updated_at        timestamptz not null default now()
);
create unique index users_email_lower_idx on users (lower(email)) where deleted_at is null;

create table oauth_identities (
  id           uuid primary key,
  user_id      uuid not null references users(id) on delete cascade,
  provider     text not null,
  provider_uid text not null,
  email        text,
  created_at   timestamptz not null default now(),
  unique (provider, provider_uid)
);
create index oauth_identities_user_idx on oauth_identities (user_id);

create table sessions (
  id               text primary key,
  user_id          uuid not null references users(id) on delete cascade,
  expires_at       timestamptz not null,
  ip               text,
  ua               text,
  last_seen_at     timestamptz not null default now(),
  totp_verified_at timestamptz,
  sudo_until       timestamptz,
  created_at       timestamptz not null default now()
);
create index sessions_user_idx on sessions (user_id);
create index sessions_expires_idx on sessions (expires_at);

create table email_tokens (
  id         uuid primary key,
  user_id    uuid references users(id) on delete cascade,
  email      text not null,
  purpose    text not null,
  token_hash text not null unique,
  meta       jsonb not null default '{}'::jsonb,
  expires_at timestamptz not null,
  used_at    timestamptz,
  created_at timestamptz not null default now()
);
create index email_tokens_user_idx on email_tokens (user_id);

-- ---------------------------------------------------------------------------
-- Plans and organizations
-- ---------------------------------------------------------------------------
create table plan_definitions (
  code                     text primary key,
  name                     text not null,
  tagline                  text not null default '',
  base_cents_monthly       integer not null default 0,
  base_cents_yearly        integer not null default 0,
  included_calls           bigint not null default 0,
  block_size               integer not null default 100000,
  block_cents              integer not null default 0,
  included_seats           integer not null default 1,
  extra_seat_cents         integer not null default 0,
  max_envs                 integer,
  max_tools_per_env        integer,
  call_log_retention_hours integer not null default 24,
  audit_retention_days     integer not null default 0,
  features                 jsonb not null default '{}'::jsonb,
  stripe_price_ids         jsonb not null default '{}'::jsonb,
  public                   boolean not null default true,
  sort                     integer not null default 0,
  updated_at               timestamptz not null default now()
);

create table orgs (
  id                 uuid primary key,
  name               text not null,
  kind               text not null default 'personal',
  plan_code          text not null default 'free' references plan_definitions(code),
  plan_state         text not null default 'active',
  billing_interval   text not null default 'month',
  spend_cap_cents    bigint,
  sso_policy         jsonb not null default '{}'::jsonb,
  stripe_customer_id text unique,
  created_by         uuid references users(id) on delete set null,
  created_at         timestamptz not null default now(),
  updated_at         timestamptz not null default now(),
  deleted_at         timestamptz
);
create index orgs_plan_idx on orgs (plan_code) where deleted_at is null;

create table memberships (
  org_id     uuid not null references orgs(id) on delete cascade,
  user_id    uuid not null references users(id) on delete cascade,
  role       text not null default 'member',
  created_at timestamptz not null default now(),
  primary key (org_id, user_id)
);
create index memberships_user_idx on memberships (user_id);

create table invites (
  id          uuid primary key,
  org_id      uuid not null references orgs(id) on delete cascade,
  email       text not null,
  role        text not null default 'member',
  token_hash  text not null unique,
  invited_by  uuid references users(id) on delete set null,
  expires_at  timestamptz not null,
  accepted_at timestamptz,
  created_at  timestamptz not null default now()
);
create index invites_org_idx on invites (org_id);

create table org_limit_overrides (
  id         uuid primary key,
  org_id     uuid not null references orgs(id) on delete cascade,
  field      text not null,
  value_int  bigint,
  value_text text,
  reason     text not null default '',
  expires_at timestamptz,
  set_by     uuid references users(id) on delete set null,
  created_at timestamptz not null default now(),
  unique (org_id, field)
);

-- ---------------------------------------------------------------------------
-- Billing
-- ---------------------------------------------------------------------------
create table subscriptions (
  id                     uuid primary key,
  org_id                 uuid not null unique references orgs(id) on delete cascade,
  stripe_subscription_id text unique,
  plan_code              text not null references plan_definitions(code),
  interval               text not null default 'month',
  seats                  integer not null default 1,
  status                 text not null default 'active',
  current_period_start   timestamptz,
  current_period_end     timestamptz,
  cancel_at              timestamptz,
  canceled_at            timestamptz,
  created_at             timestamptz not null default now(),
  updated_at             timestamptz not null default now()
);

create table usage_periods (
  org_id          uuid not null references orgs(id) on delete cascade,
  period          text not null,
  calls           bigint not null default 0,
  included        bigint not null default 0,
  blocks_billed   integer not null default 0,
  projected_cents bigint not null default 0,
  closed_at       timestamptz,
  updated_at      timestamptz not null default now(),
  primary key (org_id, period)
);

create table overage_charges (
  id                     uuid primary key,
  org_id                 uuid not null references orgs(id) on delete cascade,
  period                 text not null,
  block_index            integer not null,
  amount_cents           integer not null,
  stripe_invoice_item_id text,
  stripe_invoice_id      text,
  created_at             timestamptz not null default now(),
  unique (org_id, period, block_index)
);

create table stripe_events (
  id           text primary key,
  type         text not null,
  payload      jsonb not null,
  received_at  timestamptz not null default now(),
  processed_at timestamptz,
  error        text
);
create index stripe_events_received_idx on stripe_events (received_at desc);

-- ---------------------------------------------------------------------------
-- Environments, tools, secrets
-- ---------------------------------------------------------------------------
create table environments (
  id               uuid primary key,
  org_id           uuid not null references orgs(id) on delete cascade,
  name             text not null,
  slug             text not null,
  dek_wrapped      bytea not null,
  key_version      integer not null default 1,
  tool_prefix_mode text not null default 'auto',
  call_timeout_ms  integer not null default 120000,
  log_arguments    boolean not null default false,
  config_version   bigint not null default 1,
  suspended_at     timestamptz,
  suspended_reason text,
  deleted_at       timestamptz,
  created_at       timestamptz not null default now(),
  updated_at       timestamptz not null default now()
);
create unique index environments_org_slug_idx on environments (org_id, slug) where deleted_at is null;
create index environments_org_idx on environments (org_id) where deleted_at is null;

create table environment_keys (
  id                 uuid primary key,
  env_id             uuid not null references environments(id) on delete cascade,
  user_id            uuid references users(id) on delete cascade,
  kind               text not null default 'url',
  token_hash         text not null unique,
  token_prefix       text not null,
  label              text not null default '',
  oauth_client_id    text,
  refresh_token_hash text unique,
  expires_at         timestamptz,
  last_used_at       timestamptz,
  revoked_at         timestamptz,
  created_at         timestamptz not null default now()
);
create index environment_keys_env_idx on environment_keys (env_id) where revoked_at is null;
create index environment_keys_user_idx on environment_keys (user_id) where revoked_at is null;

create table catalog_entries (
  id          text primary key,
  name        text not null,
  description text not null default '',
  url         text not null default '',
  transport   text not null default 'http',
  auth_mode   text not null default 'none',
  secret_name text,
  secret_hint text,
  icon        text,
  mono        text not null default '',
  docs_url    text,
  verified    boolean not null default false,
  active      boolean not null default true,
  sort        integer not null default 0,
  created_at  timestamptz not null default now(),
  updated_at  timestamptz not null default now()
);

create table secrets (
  id           uuid primary key,
  env_id       uuid not null references environments(id) on delete cascade,
  name         text not null,
  ciphertext   bytea not null,
  created_by   uuid references users(id) on delete set null,
  created_at   timestamptz not null default now(),
  rotated_at   timestamptz,
  last_used_at timestamptz,
  unique (env_id, name)
);

create table tool_servers (
  id             uuid primary key,
  env_id         uuid not null references environments(id) on delete cascade,
  catalog_id     text references catalog_entries(id) on delete set null,
  alias          text not null,
  label          text not null default '',
  url            text not null,
  transport      text not null default 'http',
  auth_mode      text not null default 'none',
  header_name    text not null default 'Authorization',
  secret_id      uuid references secrets(id) on delete restrict,
  headers        jsonb not null default '[]'::jsonb,
  status         text not null default 'unknown',
  status_reason  text not null default '',
  last_probe_at  timestamptz,
  tools_snapshot jsonb not null default '[]'::jsonb,
  tool_filter    jsonb not null default '{}'::jsonb,
  timeout_ms     integer,
  created_at     timestamptz not null default now(),
  updated_at     timestamptz not null default now(),
  unique (env_id, alias)
);
create index tool_servers_env_idx on tool_servers (env_id);
create index tool_servers_secret_idx on tool_servers (secret_id);

create table oauth_grants (
  id                   uuid primary key,
  tool_server_id       uuid not null unique references tool_servers(id) on delete cascade,
  env_id               uuid not null references environments(id) on delete cascade,
  resource             text not null default '',
  authorization_server text not null default '',
  client_id            text not null default '',
  client_secret_enc    bytea,
  client_metadata      jsonb not null default '{}'::jsonb,
  access_token_enc     bytea,
  refresh_token_enc    bytea,
  expires_at           timestamptz,
  scopes               text not null default '',
  status               text not null default 'pending',
  state_hash           text unique,
  pkce_verifier_enc    bytea,
  last_error           text not null default '',
  created_at           timestamptz not null default now(),
  updated_at           timestamptz not null default now()
);

-- ---------------------------------------------------------------------------
-- Call log (partitioned by day) and rollups
-- ---------------------------------------------------------------------------
create table calls (
  id             bigint generated always as identity,
  ts             timestamptz not null,
  org_id         uuid not null,
  env_id         uuid not null,
  key_id         uuid,
  tool_server_id uuid,
  tool_name      text not null,
  agent          text not null default '',
  status         text not null,
  latency_ms     integer not null default 0,
  upstream_ms    integer not null default 0,
  in_bytes       integer not null default 0,
  out_bytes      integer not null default 0,
  error_code     text,
  error_text     text,
  primary key (ts, id)
) partition by range (ts);
create index calls_env_ts_idx on calls (env_id, ts desc);
create index calls_org_ts_idx on calls (org_id, ts desc);
create table calls_default partition of calls default;

create table env_daily_stats (
  env_id      uuid not null references environments(id) on delete cascade,
  day         date not null,
  calls       bigint not null default 0,
  errors      bigint not null default 0,
  latency_sum bigint not null default 0,
  latency_p95 integer not null default 0,
  primary key (env_id, day)
);

-- ---------------------------------------------------------------------------
-- Account tooling, audit, admin content
-- ---------------------------------------------------------------------------
create table api_tokens (
  id           uuid primary key,
  user_id      uuid not null references users(id) on delete cascade,
  org_id       uuid not null references orgs(id) on delete cascade,
  name         text not null default '',
  token_hash   text not null unique,
  prefix       text not null,
  scopes       text[] not null default '{}',
  last_used_at timestamptz,
  revoked_at   timestamptz,
  created_at   timestamptz not null default now()
);
create index api_tokens_user_idx on api_tokens (user_id);

create table audit_log (
  id          bigint generated always as identity primary key,
  org_id      uuid not null,
  actor_id    uuid,
  action      text not null,
  target_type text not null default '',
  target_id   text not null default '',
  meta        jsonb not null default '{}'::jsonb,
  ip          text,
  ts          timestamptz not null default now()
);
create index audit_log_org_ts_idx on audit_log (org_id, ts desc);

create table admin_audit_log (
  id          bigint generated always as identity primary key,
  actor_id    uuid,
  action      text not null,
  target_type text not null default '',
  target_id   text not null default '',
  before      jsonb,
  after       jsonb,
  ip          text,
  ts          timestamptz not null default now()
);
create index admin_audit_log_ts_idx on admin_audit_log (ts desc);

create table feature_flags (
  key         text primary key,
  enabled     boolean not null default false,
  org_ids     jsonb not null default '[]'::jsonb,
  rollout_pct integer not null default 0,
  description text not null default '',
  updated_by  uuid,
  updated_at  timestamptz not null default now()
);

create table announcements (
  id         uuid primary key,
  kind       text not null default 'banner',
  text       text not null,
  audience   text not null default 'all',
  starts_at  timestamptz not null default now(),
  ends_at    timestamptz,
  created_by uuid,
  created_at timestamptz not null default now()
);

create table support_notes (
  id         uuid primary key,
  org_id     uuid references orgs(id) on delete cascade,
  user_id    uuid references users(id) on delete cascade,
  author_id  uuid,
  body       text not null,
  created_at timestamptz not null default now()
);
create index support_notes_org_idx on support_notes (org_id);

create table enterprise_leads (
  id         uuid primary key,
  name       text not null,
  email      text not null,
  company    text not null default '',
  volume     text not null default '',
  needs      jsonb not null default '{}'::jsonb,
  message    text not null default '',
  status     text not null default 'new',
  owner_id   uuid,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);

create table changelog_entries (
  id           uuid primary key,
  slug         text not null unique,
  title        text not null,
  body_md      text not null default '',
  tags         text[] not null default '{}',
  published_at timestamptz,
  created_by   uuid,
  created_at   timestamptz not null default now(),
  updated_at   timestamptz not null default now()
);

create table incidents (
  id          uuid primary key,
  title       text not null,
  status      text not null default 'investigating',
  components  text[] not null default '{}',
  updates     jsonb not null default '[]'::jsonb,
  started_at  timestamptz not null default now(),
  resolved_at timestamptz,
  created_at  timestamptz not null default now(),
  updated_at  timestamptz not null default now()
);

create table job_runs (
  id           bigint generated always as identity primary key,
  job          text not null,
  started_at   timestamptz not null default now(),
  finished_at  timestamptz,
  status       text not null default 'running',
  stats        jsonb not null default '{}'::jsonb,
  error        text,
  triggered_by text not null default 'schedule'
);
create index job_runs_job_idx on job_runs (job, started_at desc);

-- Gateway OAuth (inbound): registered MCP clients and authorization codes.
create table oauth_clients (
  id            text primary key,
  name          text not null default '',
  kind          text not null default 'dcr',
  redirect_uris jsonb not null default '[]'::jsonb,
  metadata      jsonb not null default '{}'::jsonb,
  created_at    timestamptz not null default now()
);

create table oauth_codes (
  code_hash      text primary key,
  client_id      text not null,
  user_id        uuid not null references users(id) on delete cascade,
  env_id         uuid not null references environments(id) on delete cascade,
  redirect_uri   text not null,
  code_challenge text not null,
  scope          text not null default '',
  expires_at     timestamptz not null,
  used_at        timestamptz
);

-- ---------------------------------------------------------------------------
-- Seed: plans (designer placeholders, editable in the admin) and catalogue
-- ---------------------------------------------------------------------------
insert into plan_definitions (code, name, tagline, base_cents_monthly, base_cents_yearly, included_calls, block_size, block_cents, included_seats, extra_seat_cents, max_envs, max_tools_per_env, call_log_retention_hours, audit_retention_days, features, public, sort) values
  ('free', 'Free', 'Trying it out, or one side project.', 0, 0, 10000, 100000, 0, 1, 0, 2, 10, 24, 0,
   '{"spend_cap":false,"shared_envs":false,"sso":false,"access_review":false,"email_support":false,"overage":false}', true, 0),
  ('pro', 'Pro', 'Several projects, several agents, one person.', 1200, 12000, 100000, 100000, 500, 1, 0, null, null, 720, 0,
   '{"spend_cap":true,"shared_envs":false,"sso":false,"access_review":false,"email_support":true,"overage":true}', true, 1),
  ('team', 'Team', 'A team sharing environments.', 4900, 49000, 500000, 100000, 400, 5, 800, null, null, 2160, 90,
   '{"spend_cap":true,"shared_envs":true,"sso":true,"access_review":true,"email_support":true,"overage":true}', true, 2),
  ('enterprise', 'Enterprise', 'Your infrastructure, or a gateway reserved for you.', 150000, 1500000, 0, 100000, 0, 0, 0, null, null, 8760, 365,
   '{"spend_cap":false,"shared_envs":true,"sso":true,"access_review":true,"email_support":true,"overage":false,"unlimited_calls":true,"self_hosted":true,"saml":true,"sla":true}', true, 3);

insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, sort) values
  ('github', 'GitHub', 'Repositories, issues, pull requests, code search.', 'https://api.githubcopilot.com/mcp/', 'http', 'token', 'GITHUB_TOKEN', 'ghp_… personal access token', 'github', 'Gh', 0),
  ('linear', 'Linear', 'Issues, projects, cycles.', 'https://mcp.linear.app/mcp', 'http', 'oauth', null, null, 'linear', 'Li', 1),
  ('notion', 'Notion', 'Pages, databases, search.', 'https://mcp.notion.com/mcp', 'http', 'oauth', null, null, 'notion', 'No', 2),
  ('sentry', 'Sentry', 'Issues, events, releases.', 'https://mcp.sentry.dev/mcp', 'http', 'oauth', null, null, 'sentry', 'Se', 3),
  ('vercel', 'Vercel', 'Deployments, logs, projects.', 'https://mcp.vercel.com', 'http', 'oauth', null, null, 'vercel', 'Ve', 4),
  ('figma', 'Figma', 'Files, nodes, design context.', 'https://mcp.figma.com/mcp', 'http', 'oauth', null, null, 'figma', 'Fi', 5),
  ('atlassian', 'Atlassian', 'Jira issues, Confluence pages.', 'https://mcp.atlassian.com/v1/mcp', 'http', 'oauth', null, null, 'jira', 'At', 6),
  ('cloudflare', 'Cloudflare', 'Workers, KV, D1, R2.', 'https://bindings.mcp.cloudflare.com/mcp', 'http', 'oauth', null, null, 'cloudflare', 'Cf', 7),
  ('stripe', 'Stripe', 'Customers, payments, subscriptions.', 'https://mcp.stripe.com', 'http', 'token', 'STRIPE_SECRET_KEY', 'rk_… restricted key', 'stripe', 'St', 8),
  ('supabase', 'Supabase', 'Projects, SQL, edge functions.', 'https://mcp.supabase.com/mcp', 'http', 'token', 'SUPABASE_ACCESS_TOKEN', 'sbp_… personal access token', 'supabase', 'Su', 9),
  ('slack', 'Slack', 'Channels, messages, search.', 'https://mcp.slack.com/mcp', 'http', 'token', 'SLACK_BOT_TOKEN', 'xoxb-… bot token', 'slack', 'Sl', 10),
  ('huggingface', 'Hugging Face', 'Models, datasets, Spaces.', 'https://huggingface.co/mcp', 'http', 'token', 'HF_TOKEN', 'hf_… access token', 'huggingface', 'Hf', 11),
  ('netlify', 'Netlify', 'Sites, deploys, forms.', 'https://netlify-mcp.netlify.app/mcp', 'http', 'oauth', null, null, 'netlify', 'Ne', 12),
  ('zapier', 'Zapier', '8,000+ apps through Zaps.', 'https://mcp.zapier.com/api/mcp/mcp', 'http', 'token', 'ZAPIER_MCP_TOKEN', 'MCP server token', 'zapier', 'Za', 13),
  ('context7', 'Context7', 'Up-to-date library docs for any package.', 'https://mcp.context7.com/mcp', 'http', 'none', null, null, null, 'C7', 14),
  ('postgres', 'PostgreSQL', 'Your own server. Query, schema, explain.', '', 'http', 'url', 'POSTGRES_URL', 'postgres://… connection string', 'postgresql', 'Pg', 15),
  ('playwright', 'Playwright', 'Your own server. Browser automation.', '', 'http', 'url', null, null, null, 'Pw', 16);

-- +goose Down
drop table if exists oauth_codes, oauth_clients, job_runs, incidents, changelog_entries, enterprise_leads,
  support_notes, announcements, feature_flags, admin_audit_log, audit_log, api_tokens, env_daily_stats,
  calls_default, calls, oauth_grants, tool_servers, secrets, catalog_entries, environment_keys, environments,
  stripe_events, overage_charges, usage_periods, subscriptions, org_limit_overrides, invites, memberships,
  orgs, plan_definitions, email_tokens, sessions, oauth_identities, users cascade;
