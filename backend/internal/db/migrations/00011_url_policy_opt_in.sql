-- +goose Up

-- A token in the URL is a bearer credential that leaks through shell
-- history, proxy logs and screenshots. New environments therefore refuse
-- it: the token goes in the Authorization header, or the client signs in
-- with OAuth. Putting it back in the URL stays possible, as an explicit and
-- warned choice in the dashboard. Environments that already exist keep the
-- policy they have, so no URL in the wild stops working.
alter table environments alter column auth_policy set default 'header';

-- +goose Down
alter table environments alter column auth_policy set default 'url';
