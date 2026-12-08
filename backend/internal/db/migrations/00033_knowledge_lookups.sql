-- +goose Up

-- read_file by link (SharePoint and OneDrive, whose models often pass a
-- document's link instead of its id) looked the link up among every
-- document the source serves: 0.3 to 0.8 s at 100k to 200k files. A hash
-- index, not a btree: a provider link can pass the size a btree entry may
-- have (about 2.7 KB), and the lookup is by equality only.
create index kb_documents_url on kb_documents using hash (url);

-- The words of a file name leave out its extension. Split at dots, the
-- extension of "Facture 0042.pdf" became the word "pdf" of its title, so
-- that a question naming a file type found every file of that type by
-- title. The type filter of the tools covers file types.
drop index kb_documents_names;
create or replace function kb_name(name text) returns text
  language sql immutable parallel safe
  return regexp_replace(
    regexp_replace(name, '\.(pdf|docx?|docm|xlsx?|xlsm|pptx?|od[tsp]|rtf|txt|md|csv|tsv|html?|json|xml|jpe?g|png|gif|zip)\s*$', '', 'i'),
    '[._/\\-]+', ' ', 'g');
create index kb_documents_names on kb_documents using gin (org_id, to_tsvector('kb_text'::regconfig, kb_name(name)));

-- list_recent and list_files read a page of a source's documents in their
-- order (store.KBRecent): newest first, or by name. Sorting every file a
-- source lists (200,000 on a large plan, most often without passages) at
-- each call cost as much as the source was large; through these indexes a
-- page reads about as many documents as it holds. The name is keyed on its
-- first 200 characters, lower-cased: a btree entry has a size limit that a
-- whole file name could pass.
create index kb_documents_recent on kb_documents (org_id, provider, modified_at desc nulls last, id desc);
create index kb_documents_by_name on kb_documents (org_id, provider, lower(left(name, 200)), id);

-- +goose Down
drop index kb_documents_by_name;
drop index kb_documents_recent;
drop index kb_documents_names;
create or replace function kb_name(name text) returns text
  language sql immutable parallel safe
  return regexp_replace(name, '[._/\\-]+', ' ', 'g');
create index kb_documents_names on kb_documents using gin (org_id, to_tsvector('kb_text'::regconfig, kb_name(name)));
drop index kb_documents_url;
