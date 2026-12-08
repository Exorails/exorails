-- +goose Up

-- The product is back on exorails.net: the catalogue's documentation links
-- that 00025 moved to clemali.com follow.
update catalog_entries set docs_url = replace(docs_url, 'https://clemali.com/', 'https://exorails.net/'), updated_at = now()
where docs_url like 'https://clemali.com/%';

-- +goose Down
update catalog_entries set docs_url = replace(docs_url, 'https://exorails.net/', 'https://clemali.com/'), updated_at = now()
where docs_url like 'https://exorails.net/%';
