-- +goose Up

-- Knowledge: the documents of the folders an admin chose for an assistant's
-- shared document source (Google Drive; SharePoint and OneDrive on a shared
-- account), synced and indexed so that the source's own tools search
-- passages instead of reading the first 12,000 characters of a file.
--
-- knowledge_folders, knowledge_orgs and knowledge_usage are configuration or
-- counters and are backed up. Every kb_* table is derived from the provider:
-- the worker rebuilds it, backups leave its rows out (deploy/backup.sh), and
-- no durable table references it (answers keep their citations denormalized
-- in messages.parts).
--
-- A document is stored once per organization (kb_documents), whatever the
-- number of sources that reach it. Each source reaches documents through its
-- own links (kb_links), written only by its own sync with its own account.
-- What a source may serve is decided when reading, by one view (kb_visible):
-- the source's current generation, a folder currently chosen, a folder the
-- source still holds in its tree (an excluded sub-folder is not), seen by
-- the last complete listing, downloadable by the source's account, source
-- active.
--
-- The kb_* ids are bigint identities, not UUIDv7: they are internal,
-- high-volume, never a capability, and only shown to the admins of the
-- source (the calls table is the precedent).

create extension if not exists vector;    -- not trusted: the migrating role is a superuser (prod, CI, dev)
create extension if not exists unaccent;
create extension if not exists btree_gin;

-- French and English in one configuration: stop words of both languages
-- dropped, accents folded, no stemming. Vectors carry word forms; queries
-- add prefix matching.
create text search dictionary kb_fr_stop (template = pg_catalog.simple, stopwords = french, accept = false);
create text search dictionary kb_en_stop (template = pg_catalog.simple, stopwords = english, accept = false);
create text search configuration kb_text (copy = pg_catalog.simple);
alter text search configuration kb_text
  alter mapping for asciiword, word, numword, asciihword, hword, numhword, hword_asciipart, hword_part, hword_numpart
  with kb_fr_stop, kb_en_stop, unaccent, simple;

-- The searchable text of a passage: its heading path weighs more than its
-- body. Immutable, so it backs an expression index; the planner inlines it.
create function kb_tsv(heading text, body text) returns tsvector
  language sql immutable parallel safe
  return setweight(to_tsvector('kb_text'::regconfig, heading), 'A') || to_tsvector('kb_text'::regconfig, body);

-- What an admin chose for one source: folders, whole shared drives or
-- libraries, or all of My Drive (sub-folders and later files included), and
-- sub-folders of those to leave out (kind 'exclude'). ancestor_ids are the
-- folder's ancestors as resolved at save, nearest first: the picker shows
-- "included" and "replaces" with them, and the API checks nesting.
create table knowledge_folders (
  tool_server_id uuid not null references tool_servers(id) on delete cascade,
  folder_id      text not null check (folder_id <> '' and length(folder_id) <= 400),
  drive_id       text not null default '',
  kind           text not null default 'folder' check (kind in ('folder', 'drive', 'my_drive', 'exclude')),
  name           text not null,
  path           text not null default '',
  ancestor_ids   text[] not null default '{}',
  state          text not null default 'ok' check (state in ('ok', 'unavailable')),
  added_by       uuid references users(id) on delete set null,
  created_at     timestamptz not null default now(),
  primary key (tool_server_id, folder_id)
);

-- Embedding spaces ("gemini-embedding-2/768"): vectors of two spaces are
-- never compared; a new model re-embeds progressively.
create table kb_embed_models (
  id   smallint generated always as identity primary key,
  name text not null unique
);

-- Sync state of one source. tool_server_id deliberately has no foreign key:
-- removing a server (or an assistant, which hard-deletes its servers) stays
-- instant, and the worker deletes the orphaned rows in batches. Nothing reads
-- them meanwhile: every read path starts from a live tool server.
-- Column ownership: generation, selection_version, walk_requested (set) and
-- sync_requested_at are written by the API; clean_generation, scoped_version
-- and purged_at by the cleanup and GC (each batch locks the row first); the
-- rest by the lease holder.
-- walk_selection_version is the selection a walk started from: a walk whose
-- selection changed is abandoned, never finished.
-- hidden_since is since when rows of the source wait for deletion: set when
-- a selection change, a stop or a generation bump hides rows (and when the
-- cleanup first finds an orphaned source), cleared once the cleanup caught
-- up. It measures late purges; it decides nothing about what is served.
create table kb_sources (
  tool_server_id         uuid primary key,
  org_id                 uuid not null references orgs(id) on delete cascade,
  env_id                 uuid not null references environments(id) on delete cascade,
  provider               text not null,
  generation             integer not null default 1,
  clean_generation       integer not null default 1,
  selection_version      integer not null default 1,
  scoped_version         integer not null default 0,
  walked_version         integer not null default 0,
  walk_selection_version integer not null default 0,
  walk_id                bigint not null default 0,
  walk_complete          boolean not null default true,
  walk_requested         boolean not null default true,
  walk_started_at        timestamptz,
  walked_at              timestamptz,
  account_id             text not null default '',
  account_email          text not null default '',
  state                  text not null default 'active' check (state in ('active', 'paused')),
  pause_reason           text not null default '' check (pause_reason in ('', 'needs_auth', 'plan')),
  paused_at              timestamptz,
  purge_warned_at        timestamptz,
  purged_at              timestamptz,
  hidden_since           timestamptz,
  notice                 text not null default '' check (notice in ('', 'limit', 'limit_size', 'capacity', 'budget', 'quota', 'too_large', 'embedding')),
  last_error             text not null default '',
  failures               integer not null default 0,
  next_sync_at           timestamptz not null default now(),
  sync_requested_at      timestamptz,
  last_run_at            timestamptz,
  last_synced_at         timestamptz,
  lease_owner            text,
  lease_until            timestamptz,
  docs_linked            integer not null default 0,
  docs_indexed           integer not null default 0,
  docs_pending           integer not null default 0,
  docs_skipped           integer not null default 0,
  docs_failed            integer not null default 0,
  docs_limit             integer not null default 0,
  chunks                 integer not null default 0,
  vectors_pending        integer not null default 0,
  created_at             timestamptz not null default now(),
  updated_at             timestamptz not null default now()
) with (fillfactor = 80);
create index kb_sources_due on kb_sources (next_sync_at);
create index kb_sources_org on kb_sources (org_id);

-- Change cursors, one per space: '' is the account's own feed (Drive), then
-- one per shared drive holding a chosen folder, one per Graph drive.
create table kb_cursors (
  tool_server_id uuid not null references kb_sources(tool_server_id) on delete cascade,
  space_id       text not null,
  cursor         text not null,
  updated_at     timestamptz not null default now(),
  primary key (tool_server_id, space_id)
);

-- The folder tree under the chosen folders, as this source's account sees
-- it: the scope test for changes, the paths shown in citations, the frontier
-- of a walk (listed_walk behind seen_walk). An excluded sub-folder and its
-- descendants are never stored, so their links leave kb_visible at once.
create table kb_folders (
  tool_server_id uuid not null references kb_sources(tool_server_id) on delete cascade,
  folder_id      text not null,
  drive_id       text not null default '',
  parent_id      text not null default '',
  root_id        text not null,
  name           text not null,
  path           text not null,
  seen_walk      bigint not null default 0,
  listed_walk    bigint not null default 0,
  primary key (tool_server_id, folder_id)
);
create index kb_folders_parent on kb_folders (tool_server_id, parent_id);
create index kb_folders_root on kb_folders (tool_server_id, root_id);
create index kb_folders_frontier on kb_folders (tool_server_id, seen_walk, listed_walk);

-- One row per file per organization, whichever sources reach it: its text
-- is fetched, extracted and embedded once. A document "holds" passages when
-- chunks > 0: that is what plan limits count.
create table kb_documents (
  id              bigint generated always as identity primary key,
  org_id          uuid not null references orgs(id) on delete cascade,
  provider        text not null,
  external_id     text not null,
  drive_id        text not null default '',
  name            text not null,
  mime            text not null default '',
  kind            text not null default 'other',
  url             text not null default '',
  size            bigint not null default 0,
  modified_at     timestamptz,
  version         text not null default '',
  indexed_version text not null default '',
  content_hash    bytea,
  state           text not null default 'pending' check (state in ('pending', 'indexed', 'skipped', 'failed', 'limit')),
  reason          text not null default '',
  attempts        smallint not null default 0,
  next_try_at     timestamptz not null default now(),
  lease_owner     text,
  lease_until     timestamptz,
  chunks          integer not null default 0,
  text_chars      integer not null default 0,
  indexed_at      timestamptz,
  created_at      timestamptz not null default now(),
  updated_at      timestamptz not null default now(),
  unique (org_id, provider, external_id)
) with (fillfactor = 85);
create index kb_documents_due on kb_documents (org_id, next_try_at) where state in ('pending', 'limit');
create index kb_documents_holding on kb_documents (org_id) include (chunks) where chunks > 0;
create index kb_documents_names on kb_documents using gin (org_id, to_tsvector('kb_text', name));

-- Which documents one source reaches, through which chosen folder.
create table kb_links (
  tool_server_id uuid not null references kb_sources(tool_server_id) on delete cascade,
  document_id    bigint not null references kb_documents(id) on delete cascade,
  generation     integer not null,
  root_id        text not null,
  folder_id      text not null,
  path           text not null default '',
  readable       boolean not null default true,
  seen_walk      bigint not null default 0,
  missing_since  timestamptz,
  created_at     timestamptz not null default now(),
  primary key (tool_server_id, document_id)
) with (fillfactor = 85);
create index kb_links_document on kb_links (document_id);
create index kb_links_root on kb_links (tool_server_id, root_id);
create index kb_links_folder on kb_links (tool_server_id, folder_id);

-- Passages. A document's passages are replaced in one transaction: readers
-- see the old set or the new one, never a mix.
create table kb_chunks (
  id          bigint generated always as identity primary key,
  document_id bigint not null references kb_documents(id) on delete cascade,
  org_id      uuid not null,
  ord         integer not null,
  heading     text not null default '',
  locator     text not null default '',
  body        text not null,
  text_hash   bytea not null
) with (autovacuum_vacuum_scale_factor = 0.05);
alter table kb_chunks alter column body set compression lz4;
create index kb_chunks_doc on kb_chunks (document_id, ord);
create index kb_chunks_hash on kb_chunks (org_id, text_hash);
create index kb_chunks_fts on kb_chunks using gin (org_id, kb_tsv(heading, body));

-- Vectors apart from text: an exact scan reads about five rows per page, and
-- embedding later is an insert, never an update of a wide row.
create table kb_vectors (
  chunk_id    bigint primary key references kb_chunks(id) on delete cascade,
  document_id bigint not null,
  model_id    smallint not null references kb_embed_models(id),
  embedding   halfvec(768) not null
) with (autovacuum_vacuum_scale_factor = 0.05);
alter table kb_vectors alter column embedding set storage plain;
create index kb_vectors_doc on kb_vectors (document_id, model_id);

-- The one definition of what a source may serve. Every read path (search,
-- listing, reading a document) goes through it.
create view kb_visible as
  select l.tool_server_id, l.document_id, l.root_id, l.folder_id, l.path
    from kb_links l
    join kb_sources s on s.tool_server_id = l.tool_server_id
    join knowledge_folders f on f.tool_server_id = l.tool_server_id and f.folder_id = l.root_id and f.kind <> 'exclude'
    join kb_folders t on t.tool_server_id = l.tool_server_id and t.folder_id = l.folder_id
   where l.generation = s.generation and s.state = 'active' and l.readable and l.missing_since is null;

-- Per organization: since when it holds more than its plan allows (a
-- downgrade is trimmed only after a grace period). No content.
create table knowledge_orgs (
  org_id           uuid primary key references orgs(id) on delete cascade,
  over_limit_since timestamptz,
  updated_at       timestamptz not null default now()
);

-- Embedding spend and indexing per organization and day (no content; kept
-- in backups for the cost follow-up).
create table knowledge_usage (
  org_id       uuid not null references orgs(id) on delete cascade,
  day          date not null,
  embed_tokens bigint not null default 0,
  embed_calls  integer not null default 0,
  docs_indexed integer not null default 0,
  primary key (org_id, day)
);

-- Plans: documents and passages an organization may hold in its index
-- (null: no plan ceiling; 0: not included; the default, so a plan created
-- later is never unlimited by accident) and how often a source looks for
-- changes (null: the deployment default). Shipped dark: every plan at 0;
-- beta organizations get an override, general availability is set in
-- Admin → Plans.
alter table plan_definitions
  add column max_knowledge_docs integer default 0,
  add column max_knowledge_chunks integer default 0,
  add column knowledge_sync_minutes integer;

-- +goose Down
alter table plan_definitions drop column max_knowledge_docs, drop column max_knowledge_chunks, drop column knowledge_sync_minutes;
drop table knowledge_usage;
drop table knowledge_orgs;
drop view kb_visible;
drop table kb_vectors;
drop table kb_chunks;
drop table kb_links;
drop table kb_documents;
drop table kb_folders;
drop table kb_cursors;
drop table kb_sources;
drop table kb_embed_models;
drop table knowledge_folders;
drop function kb_tsv(text, text);
drop text search configuration kb_text;
drop text search dictionary kb_en_stop;
drop text search dictionary kb_fr_stop;
-- The extensions stay: dropping vector needs every dependent object gone,
-- and unaccent/btree_gin are harmless.
