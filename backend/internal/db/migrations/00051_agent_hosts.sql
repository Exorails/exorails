-- +goose Up

-- Dedicated KVM server cluster for cloud agents (docs/agent-cluster-plan.md).
-- Coexists with existing OVHcloud VPS agents (provider = 'ovh').

create table agent_hosts (
    id                    uuid primary key,
    name                  text not null unique,
    region                text not null check (region in ('eu', 'ca', 'us')),
    datacenter            text not null default '',
    provider_label        text not null default '',
    public_ipv4           text not null default '',
    public_ipv6           text not null default '',
    status                text not null default 'enrolling' check (status in ('enrolling', 'online', 'degraded', 'offline')),
    enabled               boolean not null default true,
    draining              boolean not null default false,
    cpu_cores             int not null default 0,
    ram_mb                int not null default 0,
    disk_gb               int not null default 0,
    cpu_overcommit        double precision not null default 2.0,
    ram_overcommit        double precision not null default 1.25,
    disk_overcommit       double precision not null default 1.0,
    max_vms               int not null default 40,
    cpu_pct               double precision not null default 0,
    ram_used_mb           int not null default 0,
    disk_used_gb          int not null default 0,
    vm_count              int not null default 0,
    golden_image_version  text not null default '',
    golden_image_built_at timestamptz,
    hostd_version         text not null default '',
    incus_version         text not null default '',
    last_seen_at          timestamptz,
    last_error            text not null default '',
    enroll_token_hash     text,
    enroll_expires_at     timestamptz,
    host_token_hash       text,
    enrolled_at           timestamptz,
    monthly_cost_cents    bigint not null default 0,
    cost_currency         text not null default 'eur' check (cost_currency in ('eur', 'usd')),
    created_at            timestamptz not null default now(),
    updated_at            timestamptz not null default now()
);

create index idx_agent_hosts_region_status on agent_hosts (region, enabled, draining, status);
create index idx_agent_hosts_enroll_hash on agent_hosts (enroll_token_hash) where enroll_token_hash is not null;
create index idx_agent_hosts_token_hash on agent_hosts (host_token_hash) where host_token_hash is not null;

create table agent_host_tasks (
    id          uuid primary key,
    host_id     uuid not null references agent_hosts(id) on delete cascade,
    agent_id    uuid references agents(id) on delete set null,
    kind        text not null check (kind in (
        'create_vm', 'start_vm', 'stop_vm', 'resize_vm', 'wipe_vm',
        'destroy_vm', 'build_golden', 'backup_vm', 'restore_vm'
    )),
    payload     jsonb not null default '{}'::jsonb,
    status      text not null default 'pending' check (status in ('pending', 'running', 'succeeded', 'failed')),
    result      jsonb not null default '{}'::jsonb,
    error       text not null default '',
    attempts    int not null default 0,
    created_at  timestamptz not null default now(),
    started_at  timestamptz,
    finished_at timestamptz
);

create index idx_agent_host_tasks_host_pending on agent_host_tasks (host_id, created_at) where status in ('pending', 'running');
create index idx_agent_host_tasks_agent on agent_host_tasks (agent_id, created_at desc) where agent_id is not null;

create table agent_backups (
    id              uuid primary key,
    agent_id        uuid not null references agents(id) on delete cascade,
    host_id         uuid references agent_hosts(id) on delete set null,
    storage_key     text not null,
    snapshot_name   text not null,
    size_bytes      bigint not null default 0,
    dek_key_version int not null default 1,
    created_at      timestamptz not null default now()
);

create index idx_agent_backups_agent_created on agent_backups (agent_id, created_at desc);

alter table agents
    add column provider text not null default 'ovh' check (provider in ('ovh', 'host')),
    add column host_id uuid references agent_hosts(id) on delete set null,
    add column host_vm_name text,
    add column host_private_ip text,
    add column hibernated_at timestamptz,
    add column auto_sleep_hours int not null default 0,
    add column backup_dek_ciphertext bytea,
    add column backup_dek_key_version int not null default 1;

create index idx_agents_host on agents (host_id) where host_id is not null;
create unique index idx_agents_host_private_ip on agents (host_id, host_private_ip)
    where host_id is not null and host_private_ip is not null and status <> 'terminated';

-- +goose Down

drop index if exists idx_agents_host_private_ip;
drop index if exists idx_agents_host;

alter table agents
    drop column if exists backup_dek_key_version,
    drop column if exists backup_dek_ciphertext,
    drop column if exists auto_sleep_hours,
    drop column if exists hibernated_at,
    drop column if exists host_private_ip,
    drop column if exists host_vm_name,
    drop column if exists host_id,
    drop column if exists provider;

drop table if exists agent_backups;
drop table if exists agent_host_tasks;
drop table if exists agent_hosts;
