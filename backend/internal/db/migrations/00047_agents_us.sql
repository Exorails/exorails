-- +goose Up

-- Computer agents in the United States (docs/agents-design.md §3): a third
-- region, us, served by a second OVH account at OVHcloud US, a separate
-- company with its own API. An order number or a service name is only
-- unique inside its account, so both unique indexes now count per
-- account: us on one side, eu and ca (the European account) on the other.
alter table agents drop constraint if exists agents_region_check;
alter table agents add constraint agents_region_check check (region in ('eu', 'ca', 'us'));
alter table agent_stock drop constraint if exists agent_stock_region_check;
alter table agent_stock add constraint agent_stock_region_check check (region in ('eu', 'ca', 'us'));

drop index if exists agents_ovh_service_live_idx;
create unique index agents_ovh_service_live_idx on agents ((region = 'us'), ovh_service_name)
  where ovh_service_name is not null and status <> 'terminated';
drop index if exists agents_ovh_order_idx;
create unique index agents_ovh_order_idx on agents ((region = 'us'), ovh_order_id) where ovh_order_id is not null;

-- +goose Down
drop index if exists agents_ovh_order_idx;
create unique index agents_ovh_order_idx on agents (ovh_order_id) where ovh_order_id is not null;
drop index if exists agents_ovh_service_live_idx;
create unique index agents_ovh_service_live_idx on agents (ovh_service_name)
  where ovh_service_name is not null and status <> 'terminated';
delete from agent_stock where region = 'us';
alter table agent_stock drop constraint if exists agent_stock_region_check;
alter table agent_stock add constraint agent_stock_region_check check (region in ('eu', 'ca'));
-- Agents in the us region must have ended and been removed by hand first.
alter table agents drop constraint if exists agents_region_check;
alter table agents add constraint agents_region_check check (region in ('eu', 'ca'));
