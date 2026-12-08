-- +goose Up

-- Whose account an OAuth source uses: one shared authorization for everyone
-- who talks to the assistant, or each person's own, used when that person
-- asks. Mail, calendars and personal files are read with the account of the
-- person asking, never with someone else's.
alter table tool_servers add column grant_mode text not null default 'shared';

-- A personal grant names its person; the shared grant of a server has none.
alter table oauth_grants add column user_id uuid references users(id) on delete cascade;
alter table oauth_grants drop constraint oauth_grants_tool_server_id_key;
create unique index oauth_grants_shared_idx on oauth_grants (tool_server_id) where user_id is null;
create unique index oauth_grants_personal_idx on oauth_grants (tool_server_id, user_id) where user_id is not null;
create index oauth_grants_user_idx on oauth_grants (user_id) where user_id is not null;

update tool_servers set grant_mode = 'personal'
  where kind = 'connector' and auth_mode = 'oauth' and connector in ('gmail', 'gcal', 'outlook', 'mscalendar', 'teams', 'onedrive');

-- The shared authorization of those sources is someone's own mailbox: it
-- stops being used. The row keeps the client registration only.
update oauth_grants g set access_token_enc = null, refresh_token_enc = null, expires_at = null, status = 'pending',
    state_hash = null, pkce_verifier_enc = null, last_error = '', updated_at = now()
  from tool_servers t
  where t.id = g.tool_server_id and t.grant_mode = 'personal' and g.user_id is null;
update tool_servers set status = 'needs_auth', status_reason = 'each person connects their own account'
  where grant_mode = 'personal';

-- +goose Down
delete from oauth_grants where user_id is not null;
drop index oauth_grants_user_idx;
drop index oauth_grants_personal_idx;
drop index oauth_grants_shared_idx;
alter table oauth_grants add constraint oauth_grants_tool_server_id_key unique (tool_server_id);
alter table oauth_grants drop column user_id;
alter table tool_servers drop column grant_mode;
