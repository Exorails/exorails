-- +goose Up

-- Clemali: the environment becomes an assistant employees talk to. It keeps
-- everything it had for agents (tools, secrets, keys, calls) and gains what
-- people need: who it is for, how it looks, how it behaves, who may use it.
alter table environments
  add column audience     text    not null default '',
  add column avatar       text    not null default 'cube',
  add column instructions text    not null default '',
  add column starters     text    not null default '',
  add column behaviour    jsonb   not null default '{"cite":true,"act":true,"redirect":true,"strict":false}'::jsonb,
  add column open_to_all  boolean not null default true;

-- A server is read by the assistant (source), used to act (action), or both.
-- Actions are proposed to the person and run only after a confirmation.
alter table tool_servers add column usage text not null default 'both';
update tool_servers set usage = 'source' where kind = 'connector';

-- Who may talk to an assistant when it is not open to the whole company.
create table environment_members (
  env_id     uuid not null references environments(id) on delete cascade,
  user_id    uuid not null references users(id) on delete cascade,
  role       text not null default 'member',
  created_at timestamptz not null default now(),
  primary key (env_id, user_id)
);
create index environment_members_user_idx on environment_members (user_id);

-- Conversations belong to one person and one assistant. The text of the
-- questions is the person's; the activity log keeps only tool names.
create table conversations (
  id         uuid primary key,
  org_id     uuid not null references orgs(id) on delete cascade,
  env_id     uuid not null references environments(id) on delete cascade,
  user_id    uuid not null references users(id) on delete cascade,
  title      text not null default '',
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  deleted_at timestamptz
);
create index conversations_user_idx on conversations (env_id, user_id, updated_at desc) where deleted_at is null;
create index conversations_org_idx on conversations (org_id, created_at desc);

create table messages (
  id              uuid primary key,
  conversation_id uuid not null references conversations(id) on delete cascade,
  role            text not null,                -- user | assistant
  content         text not null default '',
  parts           jsonb not null default '{}'::jsonb, -- steps, sources, table, attachments
  status          text not null default 'done', -- done | working | error
  feedback        text,                         -- up | down
  model           text not null default '',
  input_tokens    integer not null default 0,
  output_tokens   integer not null default 0,
  created_at      timestamptz not null default now()
);
create index messages_conversation_idx on messages (conversation_id, created_at);

-- An action the assistant proposed: a tool call held until the person
-- confirms it. The gateway runs it under the person's own key.
create table assistant_actions (
  id              uuid primary key,
  org_id          uuid not null references orgs(id) on delete cascade,
  env_id          uuid not null references environments(id) on delete cascade,
  conversation_id uuid not null references conversations(id) on delete cascade,
  message_id      uuid not null references messages(id) on delete cascade,
  user_id         uuid not null references users(id) on delete cascade,
  tool_name       text not null,
  arguments       jsonb not null default '{}'::jsonb,
  label           text not null default '',
  text            text not null default '',
  status          text not null default 'pending', -- pending | done | failed | skipped
  result          text not null default '',
  created_at      timestamptz not null default now(),
  decided_at      timestamptz
);
create index assistant_actions_conv_idx on assistant_actions (conversation_id, created_at);
create index assistant_actions_env_idx on assistant_actions (env_id, created_at desc);

-- Questions the assistant could not source: each one is a document to
-- connect or an instruction to write. Grouped by text on the overview.
create table assistant_gaps (
  id         uuid primary key,
  org_id     uuid not null references orgs(id) on delete cascade,
  env_id     uuid not null references environments(id) on delete cascade,
  question   text not null,
  created_at timestamptz not null default now()
);
create index assistant_gaps_env_idx on assistant_gaps (env_id, created_at desc);

-- Company settings: how long conversations are kept, and the email domain
-- whose holders may join on their own.
alter table orgs
  add column conversation_retention_days integer not null default 90,
  add column join_domain text not null default '';
create index orgs_join_domain_idx on orgs (join_domain) where join_domain <> '' and deleted_at is null;

-- Plans are priced per active person, in euros, without credits. Free
-- covers five people, one assistant and two sources; Team bills every
-- member; Enterprise starts at fifty. The developer plan stays for the
-- person alone, off the public grid. Stripe prices are recreated in the new
-- currency by billing.EnsurePrices, hence the cleared ids.
update plan_definitions set
  name = 'Free', tagline = 'Trying it with a small team.',
  base_cents_monthly = 0, base_cents_yearly = 0, included_seats = 5, extra_seat_cents = 0,
  max_envs = 1, max_tools_per_env = 2, call_log_retention_hours = 168, audit_retention_days = 0,
  features = '{"spend_cap":false,"shared_envs":false,"sso":false,"access_review":false,"email_support":false,"overage":false,"actions":false}'::jsonb,
  stripe_price_ids = '{}'::jsonb, public = true, sort = 0, updated_at = now()
where code = 'free';

update plan_definitions set
  name = 'Team', tagline = 'A company that wants every team covered.',
  base_cents_monthly = 0, base_cents_yearly = 0, included_calls = 0, block_cents = 0, included_seats = 0, extra_seat_cents = 2500,
  max_envs = null, max_tools_per_env = null, max_skills_per_env = null, call_log_retention_hours = 2160, audit_retention_days = 90,
  features = '{"spend_cap":false,"shared_envs":true,"sso":true,"access_review":true,"email_support":true,"overage":false,"unlimited_calls":true,"actions":true}'::jsonb,
  stripe_price_ids = '{}'::jsonb, public = true, sort = 2, updated_at = now()
where code = 'team';

update plan_definitions set
  name = 'Enterprise', tagline = 'Regulated, or your own datacentre.',
  base_cents_monthly = 0, base_cents_yearly = 0, included_calls = 0, included_seats = 50, extra_seat_cents = 0,
  features = '{"unlimited_calls":true,"self_hosted":true,"saml":true,"sla":true,"shared_envs":true,"sso":true,"access_review":true,"actions":true}'::jsonb,
  stripe_price_ids = '{}'::jsonb, public = true, sort = 3, updated_at = now()
where code = 'enterprise';

update plan_definitions set
  tagline = 'Developer environments for one person.',
  stripe_price_ids = '{}'::jsonb, public = false, sort = 1, updated_at = now()
where code = 'pro';

-- +goose Down
update plan_definitions set stripe_price_ids = '{}'::jsonb, public = true, updated_at = now() where code = 'pro';
drop index orgs_join_domain_idx;
alter table orgs drop column conversation_retention_days, drop column join_domain;
drop table assistant_gaps;
drop table assistant_actions;
drop table messages;
drop table conversations;
drop table environment_members;
alter table tool_servers drop column usage;
alter table environments drop column audience, drop column avatar, drop column instructions, drop column starters, drop column behaviour, drop column open_to_all;
