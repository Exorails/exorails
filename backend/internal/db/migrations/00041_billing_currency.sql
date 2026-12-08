-- +goose Up

-- The currency an organization's subscription is charged in (usd or eur),
-- as Stripe says when the subscription is created or changes: its overage
-- is invoiced in it, and the console shows amounts with its sign. Empty
-- before any subscription (the deployment's base currency applies).
alter table orgs add column billing_currency text not null default ''
  check (billing_currency in ('', 'usd', 'eur'));

-- +goose Down
alter table orgs drop column billing_currency;
