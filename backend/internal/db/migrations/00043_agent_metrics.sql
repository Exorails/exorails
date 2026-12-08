-- +goose Up

-- The load of each computer agent, one sample a minute at most, from the
-- status the daemon reports: what the console's usage charts draw. Kept 7
-- days (the worker's retention job deletes older samples).
create table agent_metrics (
  agent_id uuid not null references agents(id) on delete cascade,
  at timestamptz not null,
  cpu_pct real not null,
  mem_pct real not null,
  disk_pct real not null,
  load1 real not null default 0,
  primary key (agent_id, at)
);

-- +goose Down
drop table agent_metrics;
