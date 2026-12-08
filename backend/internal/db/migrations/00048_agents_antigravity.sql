-- +goose Up

-- Antigravity (Google's coding agent, CLI agy) as a third coding agent on
-- computer agents, next to Claude Code and Codex (docs/agents-design.md §2).
-- The daemon reports its account like the other two, with one more value:
-- unavailable, for a machine that cannot run it (delivered before it was
-- added, or its installer failed). That is the default: a daemon that never
-- reports Antigravity runs on such a machine.
alter table agents add column antigravity_state text not null default 'unavailable'
  check (antigravity_state in ('unavailable', 'none', 'pending', 'connected', 'error'));

-- +goose Down
alter table agents drop column if exists antigravity_state;
