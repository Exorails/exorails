-- +goose Up

-- An assistant reachable as a colleague in Slack or Microsoft Teams: one
-- install binds a workspace (Slack team) or a tenant (Teams) to one
-- assistant. The Slack bot token is sealed under the system key; Teams
-- speaks with the deployment's bot credentials.
create table bot_installs (
  id            uuid primary key,
  org_id        uuid not null references orgs(id) on delete cascade,
  env_id        uuid not null references environments(id) on delete cascade,
  provider      text not null check (provider in ('slack', 'teams')),
  external_id   text not null,            -- Slack team id | Teams tenant id
  name          text not null default '', -- workspace or tenant name
  bot_user_id   text not null default '',
  token_enc     bytea,
  installed_by  uuid references users(id) on delete set null,
  created_at    timestamptz not null default now(),
  updated_at    timestamptz not null default now(),
  unique (provider, external_id)
);
create index bot_installs_env_idx on bot_installs (env_id);

-- A chat thread (a Slack thread, a Teams reply chain or personal chat) is
-- one Clemali conversation per person.
create table bot_threads (
  install_id      uuid not null references bot_installs(id) on delete cascade,
  thread_key      text not null,
  user_id         uuid not null references users(id) on delete cascade,
  conversation_id uuid not null references conversations(id) on delete cascade,
  updated_at      timestamptz not null default now(),
  primary key (install_id, thread_key, user_id)
);

-- Who a chat user is, once resolved (the provider's profile lookup is
-- rate-limited and slow).
create table bot_identities (
  install_id       uuid not null references bot_installs(id) on delete cascade,
  external_user_id text not null,
  user_id          uuid not null references users(id) on delete cascade,
  updated_at       timestamptz not null default now(),
  primary key (install_id, external_user_id)
);

-- +goose Down
drop table bot_identities;
drop table bot_threads;
drop table bot_installs;
