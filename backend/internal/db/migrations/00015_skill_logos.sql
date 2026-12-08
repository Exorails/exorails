-- +goose Up

-- A skill shows with the face of its publisher, like a catalogue entry does:
-- the GitHub avatar of the repository's owner, fetched through the guard and
-- kept as bytes so nothing is hotlinked. Our own skills borrow the logo of
-- the connector they teach.
alter table skills
  add column logo          bytea,
  add column logo_type     text,
  add column logo_tried_at timestamptz;

-- +goose Down
alter table skills drop column logo, drop column logo_type, drop column logo_tried_at;
