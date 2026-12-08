-- +goose Up

-- The sources a company connects first, as one-click connectors: Google
-- Sheets and BigQuery on the Google grant, Teams / SharePoint / Excel on
-- the Microsoft grant, Salesforce on the org's own login, Snowflake and
-- Databricks SQL with an access token.
insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, icon_url, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked, oauth_issuer, oauth_dcr)
values
  ('gsheets', 'Google Sheets', 'Find and read the spreadsheets of the Google account you authorize; write cells when read-only is off. Authorized with Google, nothing to paste.',
   '', 'http', 'oauth', null, null, 'googlesheets', null, 'Gs', 'https://exorails.net/docs/connectors#google-sheets', 'https://sheets.google.com', true, true, -17, 'connector', 'gsheets', true, 'https://accounts.google.com', false),
  ('bigquery', 'BigQuery', 'Query the BigQuery datasets the Google account you authorize can read: SQL, datasets, tables, schemas. Authorized with Google, nothing to paste.',
   '', 'http', 'oauth', null, null, 'googlebigquery', null, 'Bq', 'https://exorails.net/docs/connectors#bigquery', 'https://cloud.google.com/bigquery', true, true, -16, 'connector', 'bigquery', true, 'https://accounts.google.com', false),
  ('teams', 'Microsoft Teams', 'Read the teams, channels and chats of the Microsoft 365 account you authorize, search messages; post when read-only is off. Authorized with Microsoft, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/9/94/Microsoft_Office_Teams_%282019%E2%80%932025%29.svg', 'Tm', 'https://exorails.net/docs/connectors#microsoft-teams', 'https://teams.microsoft.com', true, true, -12, 'connector', 'teams', true, 'https://login.microsoftonline.com/common/v2.0', false),
  ('sharepoint', 'SharePoint', 'Search the SharePoint sites and document libraries the Microsoft 365 account you authorize can see; read Word, PowerPoint and text documents. Authorized with Microsoft, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/e/ec/Microsoft_Office_SharePoint_%282019%E2%80%932025%29.svg', 'Sp', 'https://exorails.net/docs/connectors#sharepoint', 'https://www.microsoft.com/microsoft-365/sharepoint', true, true, -11, 'connector', 'sharepoint', true, 'https://login.microsoftonline.com/common/v2.0', false),
  ('excel', 'Microsoft Excel', 'Find and read the Excel workbooks in the OneDrive and SharePoint of the Microsoft 365 account you authorize; write cells when read-only is off. Authorized with Microsoft, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/e/e3/Microsoft_Office_Excel_%282019%E2%80%932025%29.svg', 'Xl', 'https://exorails.net/docs/connectors#microsoft-excel', 'https://www.microsoft.com/microsoft-365/excel', true, true, -10, 'connector', 'excel', true, 'https://login.microsoftonline.com/common/v2.0', false),
  ('salesforce', 'Salesforce', 'Query and search the Salesforce org you authorize (accounts, contacts, opportunities, cases, any object); create and update records when read-only is off. Authorized with Salesforce, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/f/f9/Salesforce.com_logo.svg', 'Sf', 'https://exorails.net/docs/connectors#salesforce', 'https://www.salesforce.com', true, true, -9, 'connector', 'salesforce', true, 'https://login.salesforce.com', false),
  ('snowflake', 'Snowflake', 'Query your Snowflake account through its SQL API with a programmatic access token. Read-only by default; nothing to install.',
   '', 'http', 'connector', 'SNOWFLAKE_TOKEN', 'Programmatic access token of a user with a least-privilege role', 'snowflake', null, 'Sn', 'https://exorails.net/docs/connectors#snowflake', 'https://www.snowflake.com', true, true, 13, 'connector', 'snowflake', true, null, null),
  ('databricks', 'Databricks SQL', 'Query a Databricks SQL warehouse through the statement API with a personal access token. Read-only by default; nothing to install.',
   '', 'http', 'connector', 'DATABRICKS_TOKEN', 'dapi… personal access token', 'databricks', null, 'Db', 'https://exorails.net/docs/connectors#databricks', 'https://www.databricks.com', true, true, 14, 'connector', 'databricks', true, null, null)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = excluded.auth_mode,
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, icon_url = excluded.icon_url, logo = null, logo_type = null, logo_tried_at = null, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = excluded.website_url, verified = true, active = true, sort = excluded.sort, auth_locked = true,
  oauth_issuer = excluded.oauth_issuer, oauth_dcr = excluded.oauth_dcr, updated_at = now();

-- The official hosted MCP servers of the tools a company runs on, verified
-- on 2026-09-18: each registers clients dynamically (or accepts our client
-- metadata document), so the authorization is one click. HubSpot and Box
-- register no clients: they need a pre-registered app or the customer's own.
insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, docs_url, website_url, verified, active, sort, kind, auth_locked, oauth_issuer, oauth_dcr)
values
  ('hubspot', 'HubSpot', 'Contacts, companies, deals, tickets and notes of your HubSpot CRM, through HubSpot’s MCP server.', 'https://mcp.hubspot.com/anthropic', 'http', 'oauth', 'HUBSPOT_TOKEN', 'Private app access token (pat-…)', 'hubspot', 'Hs', null, 'https://www.hubspot.com', true, true, -4, 'remote', true, 'https://mcp.hubspot.com', false),
  ('zendesk', 'Zendesk', 'Tickets, users and help-center articles of your Zendesk, through Zendesk’s MCP server.', 'https://mcp.zendesk.com/mcp', 'http', 'oauth', null, null, 'zendesk', 'Zd', null, 'https://www.zendesk.com', true, true, -3, 'remote', true, 'https://mcp.zendesk.com/mcp/oauth', true),
  ('intercom', 'Intercom', 'Conversations, contacts, companies and help articles of your Intercom, through Intercom’s MCP server.', 'https://mcp.intercom.com/mcp', 'http', 'oauth', null, null, 'intercom', 'Ic', null, 'https://www.intercom.com', true, true, -2, 'remote', true, 'https://mcp.intercom.com', true),
  ('asana', 'Asana', 'Tasks, projects and goals of your Asana workspace, through Asana’s MCP server.', 'https://mcp.asana.com/mcp', 'http', 'oauth', null, null, 'asana', 'As', null, 'https://asana.com', true, true, -1, 'remote', true, 'https://mcp.asana.com', true),
  ('monday', 'monday.com', 'Boards, items and updates of your monday.com account, through monday’s MCP server.', 'https://mcp.monday.com/mcp', 'http', 'oauth', null, null, null, 'Mo', null, 'https://monday.com', true, true, 20, 'remote', true, 'https://auth.monday.com/mcp', true),
  ('miro', 'Miro', 'Boards and their content in your Miro, through Miro’s MCP server.', 'https://mcp.miro.com/', 'http', 'oauth', null, null, 'miro', 'Mi', null, 'https://miro.com', true, true, 21, 'remote', true, 'https://mcp.miro.com', true),
  ('airtable', 'Airtable', 'Bases, tables and records of your Airtable, through Airtable’s MCP server.', 'https://mcp.airtable.com/mcp', 'http', 'oauth', null, null, 'airtable', 'At', null, 'https://airtable.com', true, true, 22, 'remote', true, 'https://airtable.com/oauth2/v1', true),
  ('dropbox', 'Dropbox', 'Files and folders of your Dropbox, through Dropbox’s MCP server.', 'https://mcp.dropbox.com/mcp', 'http', 'oauth', null, null, 'dropbox', 'Dx', null, 'https://www.dropbox.com', true, true, 23, 'remote', true, 'https://www.dropbox.com', true),
  ('box', 'Box', 'Files and folders of your Box, through Box’s MCP server.', 'https://mcp.box.com', 'http', 'oauth', null, null, 'box', 'Bx', null, 'https://www.box.com', true, true, 24, 'remote', true, 'https://api.box.com', false),
  ('clickup', 'ClickUp', 'Tasks, lists and docs of your ClickUp workspace, through ClickUp’s MCP server.', 'https://mcp.clickup.com/mcp', 'http', 'oauth', null, null, 'clickup', 'Cu', null, 'https://clickup.com', true, true, 25, 'remote', true, 'https://mcp.clickup.com', true),
  ('attio', 'Attio', 'People, companies and deals of your Attio CRM, through Attio’s MCP server.', 'https://mcp.attio.com/mcp', 'http', 'oauth', null, null, null, 'Ao', null, 'https://attio.com', true, true, 26, 'remote', true, 'https://app.attio.com', true),
  ('gong', 'Gong', 'Calls, transcripts and deals in your Gong, through Gong’s MCP server.', 'https://mcp.gong.io/mcp', 'http', 'oauth', null, null, null, 'Go', null, 'https://www.gong.io', true, true, 27, 'remote', true, 'https://mcp.gong.io', true),
  ('salesloft', 'Salesloft', 'People, accounts, conversations and opportunities of your Salesloft, through Salesloft’s MCP server.', 'https://mcp.salesloft.com/mcp', 'http', 'oauth', null, null, null, 'Sl', null, 'https://www.salesloft.com', true, true, 28, 'remote', true, 'https://accounts.salesloft.com/mcp', true),
  ('freshservice', 'Freshservice', 'Tickets, assets and changes of your Freshservice desk, through Freshworks’ MCP server.', 'https://mcp.freshservice.com/mcp', 'http', 'oauth', null, null, null, 'Fs', null, 'https://www.freshworks.com/freshservice/', true, true, 29, 'remote', true, 'https://mcp.freshservice.com', true),
  ('productboard', 'Productboard', 'Features, notes and roadmaps of your Productboard, through Productboard’s MCP server.', 'https://mcp.productboard.com/mcp', 'http', 'oauth', null, null, null, 'Pb', null, 'https://www.productboard.com', true, true, 30, 'remote', true, 'https://mcp.productboard.com', true),
  ('amplitude', 'Amplitude', 'Charts, events and cohorts of your Amplitude project, through Amplitude’s MCP server.', 'https://mcp.amplitude.com/mcp', 'http', 'oauth', null, null, null, 'Am', null, 'https://amplitude.com', true, true, 31, 'remote', true, 'https://mcp.amplitude.com', true),
  ('mixpanel', 'Mixpanel', 'Events, funnels, retention and insights of your Mixpanel project, through Mixpanel’s MCP server.', 'https://mcp.mixpanel.com/mcp', 'http', 'oauth', null, null, 'mixpanel', 'Mx', null, 'https://mixpanel.com', true, true, 32, 'remote', true, 'https://mcp.mixpanel.com/mcp', true),
  ('posthog', 'PostHog', 'Insights, feature flags, errors and session data of your PostHog, through PostHog’s MCP server.', 'https://mcp.posthog.com/mcp', 'http', 'oauth', null, null, 'posthog', 'Ph', null, 'https://posthog.com', true, true, 33, 'remote', true, 'https://oauth.posthog.com', true),
  ('semrush', 'Semrush', 'Keywords, domains and backlinks from Semrush, through Semrush’s MCP server.', 'https://mcp.semrush.com/v1/mcp', 'http', 'oauth', null, null, 'semrush', 'Se', null, 'https://www.semrush.com', true, true, 34, 'remote', true, 'https://oauth.semrush.com', true),
  ('canva', 'Canva', 'Designs, folders and brand templates of your Canva, through Canva’s MCP server.', 'https://mcp.canva.com/mcp', 'http', 'oauth', null, null, null, 'Cv', null, 'https://www.canva.com', true, true, 35, 'remote', true, 'https://mcp.canva.com', true),
  ('gamma', 'Gamma', 'Generate and read presentations in Gamma, through Gamma’s MCP server.', 'https://mcp.gamma.app/mcp', 'http', 'oauth', null, null, null, 'Ga', null, 'https://gamma.app', true, true, 36, 'remote', true, 'https://auth.gamma.app', true),
  ('granola', 'Granola', 'Meeting notes and transcripts from Granola, through Granola’s MCP server.', 'https://mcp.granola.ai/mcp', 'http', 'oauth', null, null, null, 'Gr', null, 'https://www.granola.ai', true, true, 37, 'remote', true, 'https://mcp-auth.granola.ai', true),
  ('vanta', 'Vanta', 'Tests, controls, vendors and risks of your Vanta compliance program, through Vanta’s MCP server.', 'https://mcp.vanta.com/mcp', 'http', 'oauth', null, null, null, 'Va', null, 'https://www.vanta.com', true, true, 38, 'remote', true, 'https://api.vanta.com/mcp', true),
  ('stackone', 'StackOne', 'HR, ATS, CRM and ticketing systems behind your StackOne account, through StackOne’s MCP server.', 'https://mcp.stackone.com/mcp', 'http', 'oauth', null, null, null, 'So', null, 'https://www.stackone.com', true, true, 39, 'remote', true, 'https://idp-api.stackone.com/api/auth', true),
  ('apify', 'Apify', 'Web scraping and automation actors of the Apify platform, through Apify’s MCP server.', 'https://mcp.apify.com/', 'http', 'oauth', null, null, null, 'Ap', null, 'https://apify.com', true, true, 40, 'remote', true, 'https://console-backend.apify.com', true),
  ('salesforce-mcp', 'Salesforce hosted MCP servers', 'Salesforce’s own MCP servers for your org (data, flows, Agentforce): paste the server URL from Setup, like https://api.salesforce.com/platform/mcp/v1/d/<mydomain>/<server>, and authorize with the External Client App your admin created.',
   '', 'http', 'url', null, null, null, 'Sf', 'https://developer.salesforce.com/docs/platform/hosted-mcp-servers', 'https://www.salesforce.com', true, true, 41, 'remote', true, 'https://login.salesforce.com', false),
  ('databricks-genie', 'Databricks Genie (managed MCP)', 'A Genie space of your Databricks workspace as an MCP server: paste https://<workspace>/api/2.0/mcp/genie/<space id> and a personal access token.',
   '', 'http', 'url', 'DATABRICKS_TOKEN', 'dapi… personal access token', 'databricks', 'Dg', 'https://docs.databricks.com/aws/en/generative-ai/mcp/managed-mcp', 'https://www.databricks.com', true, true, 42, 'remote', true, null, null)
on conflict (id) do update set
  name = excluded.name, description = excluded.description, url = excluded.url, transport = excluded.transport, auth_mode = excluded.auth_mode,
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = coalesce(catalog_entries.website_url, excluded.website_url), verified = true, active = true, sort = excluded.sort, kind = excluded.kind, auth_locked = true,
  oauth_issuer = excluded.oauth_issuer, oauth_dcr = excluded.oauth_dcr, updated_at = now();

-- The registry sync had renamed curated rows after their registry twins
-- ("mcp", "vercel-mcp"…); the names are the products'. The head of the
-- catalogue is reordered: what a company connects first comes first.
update catalog_entries set name = 'Notion', description = 'Pages, databases and search in your Notion workspace.', sort = -8, updated_at = now() where id = 'notion' and source = 'manual';
update catalog_entries set name = 'Stripe', description = 'Customers, payments, subscriptions and invoices of your Stripe account.', updated_at = now() where id = 'stripe' and source = 'manual';
update catalog_entries set name = 'Vercel', updated_at = now() where id = 'vercel' and source = 'manual';
update catalog_entries set name = 'Figma', updated_at = now() where id = 'figma' and source = 'manual';
update catalog_entries set name = 'Jira & Confluence', description = 'Jira issues, Confluence pages and Compass components of your Atlassian sites.', sort = -6, updated_at = now() where id = 'atlassian' and source = 'manual';
update catalog_entries set sort = -9, updated_at = now() where id = 'slack' and source = 'manual';
update catalog_entries set sort = -7, updated_at = now() where id = 'github' and source = 'manual';
update catalog_entries set sort = -5, updated_at = now() where id = 'linear' and source = 'manual';
update catalog_entries set sort = -20, updated_at = now() where id = 'gmail' and source = 'manual';
update catalog_entries set sort = -19, updated_at = now() where id = 'gdrive' and source = 'manual';
update catalog_entries set sort = -18, updated_at = now() where id = 'gcal' and source = 'manual';
update catalog_entries set sort = -15, updated_at = now() where id = 'outlook' and source = 'manual';
update catalog_entries set sort = -14, updated_at = now() where id = 'onedrive' and source = 'manual';
update catalog_entries set sort = -13, updated_at = now() where id = 'mscalendar' and source = 'manual';

-- Registry twins of the curated rows above would show twice; they stay
-- imported but hidden (the sync keeps a manual deactivation).
update catalog_entries set active = false, updated_at = now()
where source = 'registry' and active and rtrim(url, '/') in (select rtrim(url, '/') from catalog_entries where source = 'manual' and url <> '');

-- +goose Down
delete from catalog_entries where source = 'manual' and id in ('gsheets', 'bigquery', 'teams', 'sharepoint', 'excel', 'salesforce', 'snowflake', 'databricks',
  'hubspot', 'zendesk', 'intercom', 'asana', 'monday', 'miro', 'airtable', 'dropbox', 'box', 'clickup', 'attio', 'gong', 'salesloft', 'freshservice', 'productboard',
  'amplitude', 'mixpanel', 'posthog', 'semrush', 'canva', 'gamma', 'granola', 'vanta', 'stackone', 'apify', 'salesforce-mcp', 'databricks-genie');
