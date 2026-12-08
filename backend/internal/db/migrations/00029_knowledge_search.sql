-- +goose Up

-- Knowledge search at volume.
--
-- A passage's searchable text is computed once, when the passage is
-- written, instead of by every search. kb_tsv costs about 0.2 ms per
-- passage (unaccent and the stop-word dictionaries): a plan that did not
-- start from the full-text index re-tokenized every passage of the scope
-- (seconds at 100k passages), and ranking re-tokenized each candidate,
-- which capped ranking at a few hundred matches taken in scan order. With
-- the stored column every match of a search can be ranked.
--
-- Storage main keeps the column in the row, compressed (about 1.8 KB for a
-- 1,200-character passage), and moves the body out of line instead:
-- ranking reads the column of every match, while the body is read for the
-- few passages a search returns. Out of line, each match cost a TOAST
-- lookup, and ranking twice as long.
alter table kb_chunks add column tsv tsvector storage main compression lz4 not null generated always as (kb_tsv(heading, body)) stored;
drop index kb_chunks_fts;
create index kb_chunks_fts on kb_chunks using gin (org_id, tsv);

-- The words of the headings (weight A): when a search matches more passages
-- than it ranks, the passages whose heading matches are ranked first, as
-- they rank highest. No org_id: a small index led by org_id is a cheap way
-- to read a whole organization, which the planner then prefers to the
-- full-text index. The scope's document ids narrow it instead.
create index kb_chunks_headings on kb_chunks using gin (ts_filter(tsv, '{a}'));

-- The words of a file name. The parser reads "Grille-salaires-2026.xlsx",
-- "Contrat_cadre_Acme.pdf" or "procedure.achats.pdf" as one file token,
-- so only a prefix of its first word could find it by title. Dots,
-- underscores, slashes, backslashes and hyphens separate words here.
create function kb_name(name text) returns text
  language sql immutable parallel safe
  return regexp_replace(name, '[._/\\-]+', ' ', 'g');
drop index kb_documents_names;
create index kb_documents_names on kb_documents using gin (org_id, to_tsvector('kb_text'::regconfig, kb_name(name)));

-- +goose Down
drop index kb_documents_names;
create index kb_documents_names on kb_documents using gin (org_id, to_tsvector('kb_text', name));
drop function kb_name(text);
drop index kb_chunks_headings;
drop index kb_chunks_fts;
alter table kb_chunks drop column tsv;
create index kb_chunks_fts on kb_chunks using gin (org_id, kb_tsv(heading, body));
