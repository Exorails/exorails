-- +goose Up

-- The product moved to clemali.com: catalogue documentation links follow.
update catalog_entries set docs_url = replace(docs_url, 'https://exorails.net/', 'https://clemali.com/'), updated_at = now()
where docs_url like 'https://exorails.net/%';

-- +goose Down
update catalog_entries set docs_url = replace(docs_url, 'https://clemali.com/', 'https://exorails.net/'), updated_at = now()
where docs_url like 'https://clemali.com/%';
