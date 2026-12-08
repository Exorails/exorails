-- +goose Up

-- A download refused to a source's own account, kept apart from its link.
-- The refusal was kept on the link row only (kb_links.denied), and every
-- path that deletes the row forgot it: a folder removed or left out and
-- chosen again, a file moved out and back, a walk's second pass. The link
-- written again took readable from the listing, which Graph always sets and
-- Drive sets for refusals made at download, so the source served the
-- passages another source's account wrote, with no download by its own
-- (sec-3). A link written for a document refused to its source now starts
-- refused (kb_links.denied mirrors this table), and asks for one download
-- to check again when the listing says the file is downloadable. A refusal
-- goes when that source's account downloads the document, or with the
-- document or the source; a new generation keeps it (the same account may
-- read the folders again). Like every kb_* table, derived: backups leave
-- its rows out.
create table kb_denials (
  tool_server_id uuid not null references kb_sources(tool_server_id) on delete cascade,
  document_id    bigint not null references kb_documents(id) on delete cascade,
  created_at     timestamptz not null default now(),
  primary key (tool_server_id, document_id)
);
-- The GC deletes documents: each finds its refusals through this index.
create index kb_denials_document on kb_denials (document_id);

insert into kb_denials (tool_server_id, document_id)
select tool_server_id, document_id from kb_links where denied
on conflict do nothing;

-- +goose Down
drop table kb_denials;
