-- +goose Up

-- Search must not match every "io.github.*" server on "github": index the
-- registry name without its namespace prefix, dots and slashes as spaces.
alter table catalog_entries drop column search;
alter table catalog_entries add column search tsvector generated always as (
  to_tsvector('simple',
    coalesce(name, '') || ' ' || coalesce(description, '') || ' ' ||
    replace(replace(regexp_replace(coalesce(registry_name, ''), '^(io\.github\.|io\.gitlab\.|com\.|io\.|dev\.|app\.|ai\.|net\.|org\.|co\.|me\.|sh\.|xyz\.)', ''), '.', ' '), '/', ' '))
) stored;
create index catalog_entries_search on catalog_entries using gin (search);

-- Curated entries are probed too (OAuth discovery feeds the dashboard).
drop index if exists catalog_entries_probe_due;
create index catalog_entries_probe_due on catalog_entries (probed_at nulls first) where active and url <> '';

-- +goose Down
drop index if exists catalog_entries_probe_due;
create index catalog_entries_probe_due on catalog_entries (probed_at nulls first) where source = 'registry' and active;
drop index if exists catalog_entries_search;
alter table catalog_entries drop column search;
alter table catalog_entries add column search tsvector generated always as
  (to_tsvector('simple', coalesce(name, '') || ' ' || coalesce(description, '') || ' ' || coalesce(registry_name, ''))) stored;
create index catalog_entries_search on catalog_entries using gin (search);
