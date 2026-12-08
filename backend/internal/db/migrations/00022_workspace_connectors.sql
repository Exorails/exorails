-- +goose Up

-- Google Workspace and Microsoft 365 as connectors on an OAuth grant: the
-- gateway calls the provider's API with the token of the account the
-- customer authorizes. They lead the catalogue (negative sort): they are
-- what a company connects first.
insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, icon_url, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked, oauth_issuer, oauth_dcr)
values
  ('gmail', 'Gmail', 'Search and read the mail of the Google account you authorize; draft and send when read-only is off. Authorized with Google, nothing to paste.',
   '', 'http', 'oauth', null, null, 'gmail', null, 'Gm', 'https://exorails.net/docs/connectors#gmail', 'https://mail.google.com', true, true, -6, 'connector', 'gmail', true, 'https://accounts.google.com', false),
  ('gdrive', 'Google Drive', 'Search the Drive of the Google account you authorize and read Docs, Sheets, Slides and text files. Authorized with Google, nothing to paste.',
   '', 'http', 'oauth', null, null, 'googledrive', null, 'Gd', 'https://exorails.net/docs/connectors#google-drive', 'https://drive.google.com', true, true, -5, 'connector', 'gdrive', true, 'https://accounts.google.com', false),
  ('gcal', 'Google Calendar', 'Read the calendars of the Google account you authorize; create events when read-only is off. Authorized with Google, nothing to paste.',
   '', 'http', 'oauth', null, null, 'googlecalendar', null, 'Gc', 'https://exorails.net/docs/connectors#google-calendar', 'https://calendar.google.com', true, true, -4, 'connector', 'gcal', true, 'https://accounts.google.com', false),
  ('outlook', 'Outlook', 'Search and read the mail of the Microsoft 365 account you authorize; draft and send when read-only is off. Authorized with Microsoft, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/4/45/Microsoft_Office_Outlook_%282018%E2%80%932024%29.svg', 'Ou', 'https://exorails.net/docs/connectors#outlook', 'https://outlook.office.com', true, true, -3, 'connector', 'outlook', true, 'https://login.microsoftonline.com/common/v2.0', false),
  ('onedrive', 'OneDrive', 'Search the OneDrive of the Microsoft 365 account you authorize and read text files. Authorized with Microsoft, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/5/59/Microsoft_Office_OneDrive_%282019%E2%80%932025%29.svg', 'Od', 'https://exorails.net/docs/connectors#onedrive', 'https://onedrive.live.com', true, true, -2, 'connector', 'onedrive', true, 'https://login.microsoftonline.com/common/v2.0', false),
  ('mscalendar', 'Outlook Calendar', 'Read the calendars of the Microsoft 365 account you authorize; create events when read-only is off. Authorized with Microsoft, nothing to paste.',
   '', 'http', 'oauth', null, null, null, 'https://upload.wikimedia.org/wikipedia/commons/4/45/Microsoft_Office_Outlook_%282018%E2%80%932024%29.svg', 'Oc', 'https://exorails.net/docs/connectors#outlook-calendar', 'https://outlook.office.com/calendar', true, true, -1, 'connector', 'mscalendar', true, 'https://login.microsoftonline.com/common/v2.0', false)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = 'oauth',
  secret_name = null, secret_hint = null, icon = excluded.icon, icon_url = excluded.icon_url, logo = null, logo_type = null, logo_tried_at = null, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = excluded.website_url, verified = true, active = true, sort = excluded.sort, auth_locked = true,
  oauth_issuer = excluded.oauth_issuer, oauth_dcr = excluded.oauth_dcr, updated_at = now();

-- +goose Down
delete from catalog_entries where id in ('gmail', 'gdrive', 'gcal', 'outlook', 'onedrive', 'mscalendar') and kind = 'connector';
