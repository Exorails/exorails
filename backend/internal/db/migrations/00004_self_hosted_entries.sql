-- +goose Up

-- "Your own server" entries describe a self-hosted MCP server: the address
-- is that server's, and the optional secret is what the server expects, not
-- a database connection string.
update catalog_entries set
  name = 'PostgreSQL (self-hosted server)',
  description = 'Query, schema, explain — on a Postgres MCP server you run. For a hosted database, Neon and Supabase have their own entries.',
  secret_hint = 'Bearer token your MCP server expects, if any',
  secret_name = 'POSTGRES_MCP_TOKEN',
  updated_at = now()
where id = 'postgres' and source = 'manual';

update catalog_entries set
  name = 'Playwright (self-hosted server)',
  description = 'Browser automation on a Playwright MCP server you run over https.',
  secret_hint = 'Bearer token your MCP server expects, if any',
  secret_name = 'PLAYWRIGHT_MCP_TOKEN',
  updated_at = now()
where id = 'playwright' and source = 'manual';

-- +goose Down
update catalog_entries set name = 'PostgreSQL', description = 'Your own server. Query, schema, explain.', secret_hint = 'postgres://… connection string', secret_name = 'POSTGRES_URL' where id = 'postgres';
update catalog_entries set name = 'Playwright', description = 'Your own server. Browser automation.', secret_hint = null, secret_name = null where id = 'playwright';
