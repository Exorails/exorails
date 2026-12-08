-- +goose Up

-- Several accounts per person on a personal source (two Gmail addresses, a
-- work and a personal calendar): a person's grants on a server are no
-- longer one. Each names its account once authorized; the API merges two
-- authorizations of the same account, and the gateway reads every account
-- of the person, or the one a tool call names.
drop index oauth_grants_personal_idx;
create index oauth_grants_personal_idx on oauth_grants (tool_server_id, user_id) where user_id is not null;

-- +goose Down
-- Back to one grant per person and server: the oldest is kept.
delete from oauth_grants g using oauth_grants o
  where g.user_id is not null and o.user_id = g.user_id and o.tool_server_id = g.tool_server_id
    and (o.created_at, o.id) < (g.created_at, g.id);
drop index oauth_grants_personal_idx;
create unique index oauth_grants_personal_idx on oauth_grants (tool_server_id, user_id) where user_id is not null;
