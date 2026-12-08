-- +goose Up

-- A skill is a procedure an agent loads on demand: the name and description
-- it sees in the tool list, the body it reads when it calls the tool. Three
-- sources share the table: ours, shipped with the code; public GitHub files,
-- imported and pinned to the git object id they were read at; and the ones
-- a customer writes, private to the organization. The body is not a secret:
-- it travels through every cache on purpose.
create table skills (
  id               uuid primary key,
  org_id           uuid references orgs(id) on delete cascade,
  source           text not null check (source in ('exorails', 'github', 'custom')),
  slug             text not null check (slug ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
  name             text not null,
  description      text not null default '',
  body             text not null default '',
  repository_url   text,
  path             text,
  commit_sha       text,
  upstream_sha     text,
  upstream_body    text,
  stars            integer,
  stars_fetched_at timestamptz,
  verified         boolean not null default false,
  active           boolean not null default true,
  sort             integer not null default 100,
  created_by       uuid references users(id) on delete set null,
  created_at       timestamptz not null default now(),
  updated_at       timestamptz not null default now(),
  search           tsvector generated always as (to_tsvector('simple', coalesce(name, '') || ' ' || coalesce(description, ''))) stored
);
create unique index skills_catalog_slug_key on skills (slug) where org_id is null;
create unique index skills_org_slug_key on skills (org_id, slug) where org_id is not null;
create unique index skills_github_origin_key on skills (repository_url, path) where source = 'github';
create index skills_search_idx on skills using gin (search);
create index skills_catalog_idx on skills (stars desc nulls last, sort, name) where org_id is null and active;

create table env_skills (
  env_id   uuid not null references environments(id) on delete cascade,
  skill_id uuid not null references skills(id) on delete cascade,
  enabled  boolean not null default true,
  added_by uuid references users(id) on delete set null,
  added_at timestamptz not null default now(),
  primary key (env_id, skill_id)
);
create index env_skills_skill_idx on env_skills (skill_id);

-- Skills have their own ceiling per environment; they do not consume tool
-- slots. Null is unlimited.
alter table plan_definitions add column max_skills_per_env integer;
update plan_definitions set max_skills_per_env = 5,  updated_at = now() where code = 'free';
update plan_definitions set max_skills_per_env = 15, updated_at = now() where code = 'pro';

-- +goose Down
alter table plan_definitions drop column max_skills_per_env;
drop table env_skills;
drop table skills;
