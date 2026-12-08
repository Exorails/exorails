-- +goose Up

-- Exorails again (October 2026): an MCP gateway, without the assistant of
-- Clemali. Its conversations, chat bots and document index go, with the
-- columns that described an assistant. The production database of
-- Exorails is a fresh one, which runs every migration from 00001: what
-- 00019 to 00037 created is dropped here, the rest of their work (the
-- access list of an environment, personal grants, the user's locale) stays.
--
-- The extensions 00028 created (vector, unaccent, btree_gin) stay: the
-- image ships pgvector, and dropping an extension buys nothing.

-- The document index: its view, then its tables (dropped together, so the
-- foreign keys between them are no obstacle), its functions, its text
-- search configuration and dictionaries.
drop view if exists kb_visible;
drop table if exists kb_denials, kb_vectors, kb_chunks, kb_links, kb_folders, kb_cursors, kb_documents, kb_sources, kb_embed_models,
  knowledge_folders, knowledge_orgs, knowledge_usage;
drop function if exists kb_name(text);
drop function if exists kb_tsv(text, text);
drop text search configuration if exists kb_text;
drop text search dictionary if exists kb_fr_stop;
drop text search dictionary if exists kb_en_stop;

-- The assistant in Slack and Teams, then the conversations.
drop table if exists bot_threads, bot_identities, bot_installs;
drop table if exists assistant_files, assistant_actions, assistant_gaps, messages, conversations;

-- What described an assistant: who it is for, its avatar, its
-- instructions, starters and behaviour; whether a server was read or acted
-- in; how long conversations were kept; the domain whose people joined
-- through the chat bots.
alter table environments
  drop column if exists audience,
  drop column if exists avatar,
  drop column if exists instructions,
  drop column if exists starters,
  drop column if exists behaviour;
alter table tool_servers drop column if exists usage;
drop index if exists orgs_join_domain_idx;
alter table orgs
  drop column if exists conversation_retention_days,
  drop column if exists join_domain;

-- The knowledge limits of the plans, and the overrides that set them.
alter table plan_definitions
  drop column if exists max_knowledge_docs,
  drop column if exists max_knowledge_chunks,
  drop column if exists knowledge_sync_minutes;
delete from org_limit_overrides where field in ('max_knowledge_docs', 'max_knowledge_chunks', 'knowledge_sync_minutes');

-- "scoped" limited a document source to the folders of its index: no
-- connector reads it any more, and none may carry it.
update tool_servers set connector_config = connector_config - 'scoped', updated_at = now()
where connector_config ? 'scoped';

-- +goose Down
-- The tables of Clemali and what they held cannot come back from here:
-- restore a dump taken on the clemali branch instead.
do $$ begin raise exception 'irreversible: the Clemali tables were dropped'; end $$;
