-- +goose Up

-- Knowledge sync fixes.

-- A download refused to a source's own account. The refusal is the
-- source's, on its link: another source whose account may download the
-- file still indexes and serves it. A denied link stays unreadable
-- whatever a later listing says (Graph listings call every file
-- downloadable, Drive's too for some refusals), until a download with this
-- source's account succeeds: only then may it serve the document's
-- passages, which may have been written through another source. recheck
-- asks for that download: set by a listing that says the file is
-- downloadable, or by Retry; the claim consumes it, one download per
-- request.
alter table kb_links add column denied boolean not null default false,
  add column recheck boolean not null default false;
create index kb_links_recheck on kb_links (tool_server_id) where recheck;

-- The listing in flight: the batch of folders a walk is listing and the
-- provider's cursor of its next page, written with each page. A batch that
-- takes longer than a run to list (a flat library of 100k items, a
-- provider throttling after a few pages) resumes where it stopped instead
-- of starting again from its first page at every run. Cleared with the
-- batch's last page, and by a new walk.
alter table kb_sources add column walk_batch text[] not null default '{}',
  add column walk_cursor text not null default '';

-- Runs in a row whose listing of a folder failed (a 5xx that outlived the
-- retries, an incomplete search). A batch with such a folder lists it
-- alone; after three, a walk carries the subtree of a folder an earlier
-- walk listed over as that walk left it, and completes, instead of failing
-- at every run. Reset when the folder is listed.
alter table kb_folders add column list_failures smallint not null default 0;

-- The passages without a vector of the current model (the backlog and
-- the count at the end of every run) are an anti-join on kb_vectors, whose
-- primary key is chunk_id alone: each probe read the heap for model_id, and
-- at volume the planner hashed the whole table instead. With both columns
-- the probe is index-only.
create index kb_vectors_chunk_model on kb_vectors (chunk_id, model_id);

-- +goose Down
drop index kb_vectors_chunk_model;
alter table kb_folders drop column list_failures;
alter table kb_sources drop column walk_cursor, drop column walk_batch;
drop index kb_links_recheck;
alter table kb_links drop column recheck, drop column denied;
