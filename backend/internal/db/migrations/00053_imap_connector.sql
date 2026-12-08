-- +goose Up

-- Standard Email (IMAP / SMTP) native connector: works with Gmail App
-- Passwords, OVH Mail, Infomaniak, Fastmail, Proton Bridge, or any self-hosted
-- mail server without requiring an OAuth app.
insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, icon_url, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked, oauth_issuer, oauth_dcr)
values
  ('imap', 'Email (IMAP / SMTP)', 'Read, search, and optionally send emails over standard IMAP and SMTP with an App Password or mailbox password — no Google or Microsoft OAuth app required.',
   '', 'http', 'connector', 'EMAIL_IMAP_PASSWORD', 'App password (Gmail, Fastmail, iCloud) or mailbox password', 'mail', null, 'Em', 'https://exorails.net/docs/connectors#imap', null, true, true, 14, 'connector', 'imap', true, null, null)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = excluded.auth_mode,
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, mono = excluded.mono, docs_url = excluded.docs_url,
  verified = true, active = true, sort = excluded.sort, auth_locked = true, updated_at = now();

-- +goose Down
delete from catalog_entries where source = 'manual' and id = 'imap';
