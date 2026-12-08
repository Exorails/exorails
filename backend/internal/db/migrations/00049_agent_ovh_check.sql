-- +goose Up

-- What the worker last read at OVH about an agent's VPS and its service
-- (docs/agents-design.md §3): a ready agent whose daemon went silent, and
-- once a day every agent that should run, are looked up in the OVH account
-- of their region. ovh_check holds what was found (VPS state, service
-- status, expiration, whether the service ends at its expiration, the
-- problem it makes, or the error of a reading that failed) and
-- ovh_checked_at when OVH was last asked, answered or not.
alter table agents add column ovh_checked_at timestamptz;
alter table agents add column ovh_check jsonb not null default '{}';

-- +goose Down
alter table agents drop column if exists ovh_check;
alter table agents drop column if exists ovh_checked_at;
