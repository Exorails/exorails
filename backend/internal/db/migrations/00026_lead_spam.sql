-- +goose Up

-- Cold outreach reaches the Enterprise form; it is scored on arrival and
-- filed rather than deleted, so a wrong call can be undone.
alter table enterprise_leads add column spam_score integer not null default 0;
alter table enterprise_leads add column spam_reasons text not null default '';

-- +goose Down
alter table enterprise_leads drop column spam_reasons;
alter table enterprise_leads drop column spam_score;
