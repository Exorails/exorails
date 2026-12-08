-- +goose Up

-- Connectors: MCP tools the gateway runs itself against the customer's own
-- systems (PostgreSQL, Redis, SSH). No upstream URL; the credential is a
-- secret of the environment and the options live in connector_config.
alter table tool_servers
  add column kind             text not null default 'remote',   -- remote | connector
  add column connector        text,
  add column connector_config jsonb not null default '{}'::jsonb;

alter table catalog_entries
  add column kind      text not null default 'remote',           -- remote | connector
  add column connector text;

create index tool_servers_kind on tool_servers (kind) where kind <> 'remote';

update catalog_entries set
  kind = 'connector', connector = 'postgres', name = 'PostgreSQL',
  description = 'Query, inspect and explain your database from the agent. Paste a connection string: the gateway connects for you, nothing to install.',
  url = '', auth_mode = 'connector', secret_name = 'POSTGRES_DSN', secret_hint = 'postgres://user:password@host:5432/dbname?sslmode=require',
  icon = 'postgresql', mono = 'Pg', docs_url = 'https://exorails.net/docs/connectors#postgresql', website_url = 'https://www.postgresql.org',
  verified = true, active = true, sort = 0, auth_locked = true, logo_tried_at = null, updated_at = now()
where id = 'postgres';

insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked)
values
  ('redis', 'Redis', 'Read keys, scan, inspect hashes and lists, run allow-listed commands on your Redis or Valkey. Paste the URL: the gateway connects for you.',
   '', 'http', 'connector', 'REDIS_URL', 'rediss://default:password@host:6379/0', 'redis', 'Re', 'https://exorails.net/docs/connectors#redis', 'https://redis.io', true, true, 1, 'connector', 'redis', true),
  ('ssh', 'SSH', 'Run commands and read files on a server over SSH, with a command allow-list. The gateway holds the key; the agent never sees it.',
   '', 'http', 'connector', 'SSH_CREDENTIALS', 'Private key (OpenSSH or PEM) or a password', 'openssh', 'Sh', 'https://exorails.net/docs/connectors#ssh', 'https://www.openssh.com', true, true, 2, 'connector', 'ssh', true)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = 'connector',
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = coalesce(catalog_entries.website_url, excluded.website_url), verified = true, active = true, sort = excluded.sort, auth_locked = true, updated_at = now();

-- +goose Down
delete from catalog_entries where id in ('redis', 'ssh') and kind = 'connector';
update catalog_entries set kind = 'remote', connector = null, auth_mode = 'url', name = 'PostgreSQL (self-hosted server)', sort = 100 where id = 'postgres';
drop index if exists tool_servers_kind;
alter table catalog_entries drop column connector, drop column kind;
alter table tool_servers drop column connector_config, drop column connector, drop column kind;
