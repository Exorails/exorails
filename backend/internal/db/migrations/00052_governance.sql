-- +goose Up

-- DLP (Data Loss Prevention) settings per gateway environment: redacts or
-- blocks sensitive material in MCP tool responses before reaching the agent.
alter table environments
  add column if not exists dlp_enabled boolean not null default false,
  add column if not exists dlp_config  jsonb   not null default '{}'::jsonb;

-- Human-in-the-loop approvals per tool server: upstream tool names listed in
-- approval_tools (or "*" for every tool on the server) pause execution until
-- an organization admin or owner approves or denies the call.
alter table tool_servers
  add column if not exists approval_tools           text[]  not null default '{}',
  add column if not exists approval_timeout_seconds integer not null default 300;

-- Organization-scoped outbound webhooks for audit and security alerts
-- (Slack, Discord, or generic HMAC-SHA256 signed JSON).
create table if not exists org_webhooks (
  id           uuid primary key,
  org_id       uuid not null references orgs(id) on delete cascade,
  name         text not null,
  kind         text not null default 'generic', -- generic | slack | discord
  url          text not null,
  secret_enc   bytea,
  events       text[] not null default '{}',
  enabled      boolean not null default true,
  last_status  integer,
  last_error   text not null default '',
  last_sent_at timestamptz,
  created_at   timestamptz not null default now(),
  updated_at   timestamptz not null default now()
);
create index if not exists idx_org_webhooks_org on org_webhooks (org_id, created_at desc);

-- Pending and historical human approval requests triggered by MCP tool calls.
create table if not exists tool_approvals (
  id                 uuid primary key,
  org_id             uuid not null references orgs(id) on delete cascade,
  env_id             uuid not null references environments(id) on delete cascade,
  tool_server_id     uuid not null references tool_servers(id) on delete cascade,
  tool_name          text not null,
  exposed_name       text not null default '',
  server_alias       text not null default '',
  arguments_redacted jsonb not null default '{}'::jsonb,
  requested_by       uuid references users(id) on delete set null,
  requested_by_label text not null default '',
  agent              text not null default '',
  status             text not null default 'pending', -- pending | approved | denied | expired | canceled
  decided_by         uuid references users(id) on delete set null,
  decision_note      text not null default '',
  expires_at         timestamptz not null,
  decided_at         timestamptz,
  created_at         timestamptz not null default now()
);
create index if not exists idx_tool_approvals_org_status on tool_approvals (org_id, status, created_at desc);
create index if not exists idx_tool_approvals_env on tool_approvals (env_id, created_at desc);

-- +goose Down
drop table if exists tool_approvals;
drop table if exists org_webhooks;
alter table tool_servers
  drop column if exists approval_timeout_seconds,
  drop column if exists approval_tools;
alter table environments
  drop column if exists dlp_config,
  drop column if exists dlp_enabled;
