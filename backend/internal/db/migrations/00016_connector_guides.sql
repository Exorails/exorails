-- +goose Up

-- The guides for our own connectors come with the connector: an environment
-- with a PostgreSQL server serves the PostgreSQL guide without anyone
-- attaching anything, and the catalogue keeps only what a customer chooses —
-- public skills and their own. One switch per environment turns the guides
-- off for the agent that does not want the extra tools in its list.
alter table environments add column connector_guides boolean not null default true;

-- The guides that were imported as catalogue rows are served from the code
-- now; their attachments go with them.
delete from skills where source = 'exorails';

-- +goose Down
alter table environments drop column connector_guides;
