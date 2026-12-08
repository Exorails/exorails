-- +goose Up

-- The entry paid plan drops to $6 a month, $60 a year, keeping the same two
-- months free the other plans give.
--
-- The amount has to be right here before billing.EnsurePrices provisions it,
-- which it does at every API start: a Stripe price is immutable once
-- created, so a wrong amount cannot be corrected in place, only replaced.
-- The stored price ids are cleared with it — an id minted against another
-- account or in test mode must never be carried into a new one.
update plan_definitions
set base_cents_monthly = 600,
    base_cents_yearly  = 6000,
    stripe_price_ids   = '{}'::jsonb,
    updated_at         = now()
where code = 'pro';

-- +goose Down
update plan_definitions
set base_cents_monthly = 1200,
    base_cents_yearly  = 12000,
    stripe_price_ids   = '{}'::jsonb,
    updated_at         = now()
where code = 'pro';
