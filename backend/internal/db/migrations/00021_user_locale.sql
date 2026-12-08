-- +goose Up

-- The language a person chose in their settings; empty until they do, in
-- which case the browser's language decides.
alter table users add column locale text not null default '';

-- +goose Down

alter table users drop column locale;
