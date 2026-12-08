-- +goose Up

-- Attribution captured on first visit to the marketing site, persisted on signup.
-- UTM parameters, twclid (X click id), landing page, referrer.
-- When X_REQUIRE_CONSENT=false (default), attribution is always captured.
-- When true, advertising consent is required.
alter table users add column attribution_source text;
alter table users add column attribution_medium text;
alter table users add column attribution_campaign text;
alter table users add column attribution_content text;
alter table users add column attribution_term text;
alter table users add column attribution_twclid text;
alter table users add column attribution_landing_page text;
alter table users add column attribution_referrer text;
alter table users add column attribution_captured_at timestamptz;
alter table users add column attribution_advertising_consent boolean not null default false;
alter table users add column attribution_advertising_consent_at timestamptz;

-- X Ads opt-out: user can withdraw from all X tracking in Settings.
-- Turning it on erases twclid/UTMs and stops all future X events for that user's orgs.
alter table users add column x_ads_opted_out_at timestamptz;

-- First payment timestamp for X Ads Purchase event deduplication.
-- Set atomically on the first successful payment (gateway or agent), never updated again.
alter table orgs add column first_paid_at timestamptz;
-- Organizations that already paid (a paid gateway plan or a rented agent)
-- had their first payment before this column: their next invoice is a
-- renewal, never a first purchase.
update orgs set first_paid_at = created_at
 where first_paid_at is null
   and (plan_code <> 'free' or exists (select 1 from agents a where a.org_id = orgs.id and a.stripe_subscription_id is not null));

-- +goose Down
alter table orgs drop column first_paid_at;
alter table users drop column x_ads_opted_out_at;
alter table users drop column attribution_advertising_consent_at;
alter table users drop column attribution_advertising_consent;
alter table users drop column attribution_captured_at;
alter table users drop column attribution_referrer;
alter table users drop column attribution_landing_page;
alter table users drop column attribution_twclid;
alter table users drop column attribution_term;
alter table users drop column attribution_content;
alter table users drop column attribution_campaign;
alter table users drop column attribution_medium;
alter table users drop column attribution_source;
