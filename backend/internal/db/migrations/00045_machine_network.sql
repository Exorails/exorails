-- +goose Up

-- What an Exorails Connect agent reports of its own machine when it
-- connects: its host name and network addresses (private and public IPs,
-- never loopback or link-local). The console offers them as destinations
-- (SSH to the machine itself) without anyone declaring a route first.
alter table machines add column hostname text not null default '';
alter table machines add column addresses text[] not null default '{}';

-- +goose Down
alter table machines drop column addresses;
alter table machines drop column hostname;
