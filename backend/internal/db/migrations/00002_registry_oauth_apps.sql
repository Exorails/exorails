-- +goose Up

-- Catalogue: entries imported from the official MCP Registry live next to the
-- curated ones. Registry fields are refreshed by the worker; the manual
-- fields (verified, sort, icon, docs) are never touched by a sync.
alter table catalog_entries
  add column source          text not null default 'manual',   -- manual | registry
  add column registry_name   text,                             -- io.github.owner/repo
  add column registry_version text,
  add column registry_status text,                             -- active | deprecated | deleted
  add column registry_seen_at timestamptz,
  add column website_url     text,
  add column repository_url  text,
  add column icon_url        text,                             -- icon advertised by the registry
  add column header_name     text,                             -- for auth_mode = header
  add column header_hints    jsonb,                            -- registry header descriptions
  add column logo            bytea,
  add column logo_type       text,
  add column logo_tried_at   timestamptz,
  add column probe_status    text,                             -- ok | auth | unreachable | error
  add column probe_reason    text,
  add column probe_tools     integer,
  add column probed_at       timestamptz,
  add column oauth_issuer    text,                             -- discovered authorization server
  add column oauth_dcr       boolean,                          -- issuer supports dynamic registration
  add column auth_locked     boolean not null default false,   -- admin-set auth mode, probes keep it
  add column search          tsvector generated always as
    (to_tsvector('simple', coalesce(name, '') || ' ' || coalesce(description, '') || ' ' || coalesce(registry_name, ''))) stored;

update catalog_entries set auth_locked = true;

create unique index catalog_entries_registry_name on catalog_entries (registry_name) where registry_name is not null;
create index catalog_entries_search on catalog_entries using gin (search);
create index catalog_entries_source on catalog_entries (source, active, verified);
create index catalog_entries_probe_due on catalog_entries (probed_at nulls first) where source = 'registry' and active;
create index catalog_entries_logo_due on catalog_entries (logo_tried_at nulls first) where logo is null and active;
create index catalog_entries_url on catalog_entries (url);

-- Pre-registered OAuth apps for providers without dynamic client registration
-- (GitHub, Slack…). The secret is sealed under the system key; matched on the
-- authorization server issuer discovered from the MCP endpoint.
create table oauth_apps (
  id                text primary key,
  issuer            text not null unique,
  name              text not null,
  client_id         text not null,
  client_secret_enc bytea,
  token_auth        text not null default 'post',   -- post | basic | none
  scopes            text not null default '',
  notes             text not null default '',
  created_by        text,
  created_at        timestamptz not null default now(),
  updated_at        timestamptz not null default now()
);

-- +goose Down
drop table oauth_apps;
drop index if exists catalog_entries_url;
drop index if exists catalog_entries_logo_due;
drop index if exists catalog_entries_probe_due;
drop index if exists catalog_entries_source;
drop index if exists catalog_entries_search;
drop index if exists catalog_entries_registry_name;
alter table catalog_entries
  drop column search, drop column auth_locked, drop column oauth_dcr, drop column oauth_issuer, drop column probed_at, drop column probe_tools,
  drop column probe_reason, drop column probe_status, drop column logo_tried_at, drop column logo_type, drop column logo, drop column header_hints,
  drop column header_name, drop column icon_url, drop column repository_url, drop column website_url, drop column registry_seen_at,
  drop column registry_status, drop column registry_version, drop column registry_name, drop column source;
