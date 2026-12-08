-- +goose Up

-- The reasoning effort a question was asked with: auto, low, medium or high.
-- On the answer row it is the effort the question carried; the model column
-- says which model the router picked for it.
alter table messages add column effort text not null default '';

-- +goose Down

alter table messages drop column effort;
