-- +goose Up

insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked)
values
  ('clickhouse', 'ClickHouse', 'Run analytical SQL on your ClickHouse or ClickHouse Cloud. Paste the HTTPS URL with credentials: the gateway connects for you.',
   '', 'http', 'connector', 'CLICKHOUSE_URL', 'https://default:password@host.clickhouse.cloud:8443', 'clickhouse', 'Ch', 'https://exorails.net/docs/connectors#clickhouse', 'https://clickhouse.com', true, true, 7, 'connector', 'clickhouse', true),
  ('elasticsearch', 'Elasticsearch / OpenSearch', 'Search, count, inspect indices and mappings on your Elasticsearch or OpenSearch cluster. Paste the HTTPS URL with credentials or an API key.',
   '', 'http', 'connector', 'ELASTICSEARCH_URL', 'https://elastic:password@host:9243', 'elasticsearch', 'Es', 'https://exorails.net/docs/connectors#elasticsearch', 'https://www.elastic.co', true, true, 8, 'connector', 'elasticsearch', true),
  ('kubernetes', 'Kubernetes', 'List and inspect namespaces, pods, deployments and services, read pod logs, scale or restart. Paste a service-account token; the gateway calls the API server for you.',
   '', 'http', 'connector', 'KUBERNETES_TOKEN', 'Service-account bearer token (read-only RBAC recommended)', 'kubernetes', 'K8', 'https://exorails.net/docs/connectors#kubernetes', 'https://kubernetes.io', true, true, 9, 'connector', 'kubernetes', true),
  ('prometheus', 'Prometheus', 'Query metrics, series and alerts on your Prometheus, Thanos, Mimir, VictoriaMetrics or Grafana Cloud endpoint. Read-only by nature.',
   '', 'http', 'connector', 'PROMETHEUS_CREDENTIALS', 'user:password, a bearer token, or empty', 'prometheus', 'Pr', 'https://exorails.net/docs/connectors#prometheus', 'https://prometheus.io', true, true, 10, 'connector', 'prometheus', true),
  ('graphql', 'GraphQL API', 'Explore the schema and run queries on any GraphQL endpoint (Shopify, GitHub, Hasura, Apollo, your own). Mutations only when read-only is off.',
   '', 'http', 'connector', 'GRAPHQL_TOKEN', 'Bearer token or API key (optional for a public endpoint)', 'graphql', 'Gq', 'https://exorails.net/docs/connectors#graphql', 'https://graphql.org', true, true, 11, 'connector', 'graphql', true),
  ('mssql', 'SQL Server', 'Query and inspect your SQL Server or Azure SQL. Paste a connection string: the gateway connects for you, nothing to install.',
   '', 'http', 'connector', 'MSSQL_DSN', 'sqlserver://user:password@host:1433?database=app&encrypt=true', 'microsoftsqlserver', 'Ms', 'https://exorails.net/docs/connectors#sql-server', 'https://www.microsoft.com/sql-server', true, true, 12, 'connector', 'mssql', true)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = 'connector',
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = coalesce(catalog_entries.website_url, excluded.website_url), verified = true, active = true, sort = excluded.sort, auth_locked = true, updated_at = now();

-- +goose Down
delete from catalog_entries where id in ('clickhouse', 'elasticsearch', 'kubernetes', 'prometheus', 'graphql', 'mssql') and kind = 'connector';
