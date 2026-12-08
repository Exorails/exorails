-- +goose Up

-- The gateway's plan grid, as before Clemali (00001, 00013, 00014): Free,
-- Pro at 6 a month (60 a year), Team at 49 a month (490 a year) for five
-- people and 8 per person beyond, Enterprise on request. The amounts are
-- the same number in dollars and in euros: billing.EnsurePrices creates
-- each Stripe price in both currencies. Pro is on the public grid again.
-- Clemali's feature keys (actions, ocr) go with the rest of each plan's
-- features, and the stored Stripe price ids are cleared: a price is
-- immutable, and one minted for Clemali's grid must never be reused.
insert into plan_definitions (code, name, tagline, base_cents_monthly, base_cents_yearly, included_calls, block_size, block_cents, included_seats, extra_seat_cents,
  max_envs, max_tools_per_env, max_skills_per_env, call_log_retention_hours, audit_retention_days, features, stripe_price_ids, public, sort, updated_at)
values
  ('free', 'Free', 'Trying it out, or one side project.', 0, 0, 10000, 100000, 0, 1, 0,
   2, 10, 5, 24, 0,
   '{"spend_cap":false,"shared_envs":false,"sso":false,"access_review":false,"email_support":false,"overage":false}', '{}', true, 0, now()),
  ('pro', 'Pro', 'Several projects, several agents, one person.', 600, 6000, 100000, 100000, 500, 1, 0,
   null, null, 15, 720, 0,
   '{"spend_cap":true,"shared_envs":false,"sso":false,"access_review":false,"email_support":true,"overage":true}', '{}', true, 1, now()),
  ('team', 'Team', 'A team sharing gateways.', 4900, 49000, 500000, 100000, 400, 5, 800,
   null, null, null, 2160, 90,
   '{"spend_cap":true,"shared_envs":true,"sso":true,"access_review":true,"email_support":true,"overage":true}', '{}', true, 2, now()),
  ('enterprise', 'Enterprise', 'Your infrastructure, or a gateway reserved for you.', 150000, 1500000, 0, 100000, 0, 0, 0,
   null, null, null, 8760, 365,
   '{"spend_cap":false,"shared_envs":true,"sso":true,"access_review":true,"email_support":true,"overage":false,"unlimited_calls":true,"self_hosted":true,"saml":true,"sla":true}', '{}', true, 3, now())
on conflict (code) do update set
  name = excluded.name, tagline = excluded.tagline, base_cents_monthly = excluded.base_cents_monthly, base_cents_yearly = excluded.base_cents_yearly,
  included_calls = excluded.included_calls, block_size = excluded.block_size, block_cents = excluded.block_cents,
  included_seats = excluded.included_seats, extra_seat_cents = excluded.extra_seat_cents,
  max_envs = excluded.max_envs, max_tools_per_env = excluded.max_tools_per_env, max_skills_per_env = excluded.max_skills_per_env,
  call_log_retention_hours = excluded.call_log_retention_hours, audit_retention_days = excluded.audit_retention_days,
  features = excluded.features, stripe_price_ids = excluded.stripe_price_ids, public = excluded.public, sort = excluded.sort, updated_at = now();

-- +goose Down
-- The grid stays: Clemali's was a product of its own, on its own branch.
select 1;
