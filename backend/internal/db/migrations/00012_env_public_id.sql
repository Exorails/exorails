-- +goose Up

-- The gateway URL used to carry the environment slug: guessable, readable
-- over someone's shoulder, and — since slugs are only unique inside an
-- organization — not a globally unique resource identifier, which is what
-- the OAuth `resource` parameter is supposed to be. The address now carries
-- an opaque random UUID instead. It is not the row id: that one is a UUIDv7
-- and carries a timestamp, and internal ids have no business in public URLs.
alter table environments add column public_id uuid not null default gen_random_uuid();
create unique index environments_public_id_key on environments (public_id);

-- +goose Down
drop index environments_public_id_key;
alter table environments drop column public_id;
