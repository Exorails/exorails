-- +goose Up

-- GitHub star count per catalogue entry, so the dashboard can rank servers by
-- popularity. null = unknown / not fetched yet. Refreshed by the worker.
alter table catalog_entries
  add column stars            integer,
  add column stars_fetched_at timestamptz;

create index catalog_entries_stars on catalog_entries (stars desc nulls last) where active;

-- +goose Down
drop index if exists catalog_entries_stars;
alter table catalog_entries drop column stars, drop column stars_fetched_at;
