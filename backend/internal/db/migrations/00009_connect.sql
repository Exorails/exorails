-- +goose Up

-- Exorails Connect: customer machines running the agent, the host:port routes
-- they may open, their attachment to environments, one-time enrolment tokens
-- and a bounded activity log.

create table machines (
  id            uuid primary key,
  org_id        uuid not null references orgs(id) on delete cascade,
  name          text not null,
  os            text not null default '',
  arch          text not null default '',
  version       text not null default '',
  token_hash    text not null unique,
  status        text not null default 'active', -- pending | active | disabled
  last_seen_at  timestamptz,
  created_by    uuid,
  created_at    timestamptz not null default now(),
  updated_at    timestamptz not null default now()
);
create index machines_org on machines (org_id, name);

create table machine_routes (
  id          uuid primary key,
  machine_id  uuid not null references machines(id) on delete cascade,
  name        text not null,
  host        text not null,
  port        integer not null check (port between 1 and 65535),
  created_at  timestamptz not null default now(),
  unique (machine_id, name)
);

create table machine_envs (
  machine_id  uuid not null references machines(id) on delete cascade,
  env_id      uuid not null references environments(id) on delete cascade,
  route_ids   text[] null, -- null = every route of the machine
  created_at  timestamptz not null default now(),
  primary key (machine_id, env_id)
);
create index machine_envs_env on machine_envs (env_id);

create table enroll_tokens (
  id          uuid primary key,
  org_id      uuid not null references orgs(id) on delete cascade,
  env_id      uuid null references environments(id) on delete cascade,
  token_hash  text not null unique,
  expires_at  timestamptz not null,
  used_at     timestamptz null,
  used_by     uuid null references machines(id) on delete set null,
  created_by  uuid,
  created_at  timestamptz not null default now()
);
create index enroll_tokens_expiry on enroll_tokens (expires_at);

create table machine_events (
  id          bigint generated always as identity primary key,
  machine_id  uuid not null references machines(id) on delete cascade,
  ts          timestamptz not null default now(),
  kind        text not null,
  meta        jsonb not null default '{}'
);
create index machine_events_machine on machine_events (machine_id, id desc);

alter table tool_servers
  add column machine_id uuid null references machines(id) on delete set null,
  add column route_id   uuid null references machine_routes(id) on delete set null;
create index tool_servers_machine on tool_servers (machine_id) where machine_id is not null;

-- +goose Down
drop index if exists tool_servers_machine;
alter table tool_servers drop column route_id, drop column machine_id;
drop table machine_events;
drop table enroll_tokens;
drop table machine_envs;
drop table machine_routes;
drop table machines;
