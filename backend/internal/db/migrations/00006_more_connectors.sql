-- +goose Up

-- Seed the catalogue entries for the new gateway connectors. The tools and
-- the setup form come from the connector's Spec() in Go; these rows make the
-- connectors show up in the catalogue and carry the icon and docs.
insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked)
values
  ('mysql', 'MySQL', 'Query, inspect and explain your MySQL or MariaDB. Paste a connection string: the gateway connects for you, nothing to install.',
   '', 'http', 'connector', 'MYSQL_DSN', 'mysql://user:password@host:3306/dbname', 'mysql', 'My', 'https://exorails.net/docs/connectors#mysql', 'https://www.mysql.com', true, true, 3, 'connector', 'mysql', true),
  ('mongodb', 'MongoDB', 'Query collections, inspect the schema and aggregate on your MongoDB. Paste the connection string: the gateway connects for you.',
   '', 'http', 'connector', 'MONGODB_URL', 'mongodb+srv://user:password@cluster.example.net/', 'mongodb', 'Mo', 'https://exorails.net/docs/connectors#mongodb', 'https://www.mongodb.com', true, true, 4, 'connector', 'mongodb', true),
  ('s3', 'Object storage (S3)', 'List buckets and objects, read and write objects on Amazon S3 or any S3-compatible store (MinIO, R2, Spaces). The gateway signs the requests for you.',
   '', 'http', 'connector', 'S3_CREDENTIALS', 'AKIA…:secret  (Amazon S3, MinIO, Cloudflare R2, Spaces)', 'amazons3', 'S3', 'https://exorails.net/docs/connectors#s3', 'https://aws.amazon.com/s3/', true, true, 5, 'connector', 's3', true),
  ('http-api', 'REST API (OpenAPI)', 'Turn any HTTP API into agent tools. Give an OpenAPI URL and its operations become tools; without a spec, one request tool covers the base URL.',
   '', 'http', 'connector', 'HTTP_API_KEY', 'The bearer token or API key (optional for a public API)', 'openapiinitiative', 'Ap', 'https://exorails.net/docs/connectors#rest-api', 'https://www.openapis.org', true, true, 6, 'connector', 'http', true)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = 'connector',
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = coalesce(catalog_entries.website_url, excluded.website_url), verified = true, active = true, sort = excluded.sort, auth_locked = true, updated_at = now();

-- +goose Down
delete from catalog_entries where id in ('mysql', 'mongodb', 's3', 'http-api') and kind = 'connector';
