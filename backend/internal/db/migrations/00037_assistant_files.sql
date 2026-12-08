-- +goose Up
-- The files of the assistant's conversations: what a person attaches
-- (upload), what the assistant makes for them (created: a PDF, a Word or
-- Excel file, a CSV), and the versions of a spreadsheet it edits (edited,
-- parent_id the version it started from). A file is its person's alone and
-- lives and dies with its conversation (the conversations job purges
-- them); an upload not yet sent with a question has no conversation and
-- is dropped after a day.
create table assistant_files (
  id              uuid primary key,
  org_id          uuid not null references orgs(id) on delete cascade,
  env_id          uuid not null references environments(id) on delete cascade,
  user_id         uuid not null references users(id) on delete cascade,
  conversation_id uuid references conversations(id) on delete cascade,
  message_id      uuid references messages(id) on delete set null,
  parent_id       uuid references assistant_files(id) on delete set null,
  origin          text not null check (origin in ('upload', 'created', 'edited')),
  name            text not null,
  mime            text not null,
  size            integer not null,
  data            bytea not null,
  -- What the assistant reads of it: the source of a document it made, the
  -- text of an upload, the tables of a spreadsheet.
  doc             jsonb,
  created_at      timestamptz not null default now()
);
-- Office files and PDFs are compressed already: stored as they are.
alter table assistant_files alter column data set storage external;
create index assistant_files_conversation on assistant_files (conversation_id, created_at);
create index assistant_files_orphans on assistant_files (created_at) where conversation_id is null;

-- +goose Down
drop table assistant_files;
