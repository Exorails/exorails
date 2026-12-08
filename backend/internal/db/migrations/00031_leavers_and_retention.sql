-- +goose Up

-- Deleting an account now deletes what the person connected or said for
-- themselves (service.DeleteAccount, store.DeleteUserPersonalData). The
-- accounts deleted before kept it: their own authorizations (the worker
-- could still probe with them), their sign-in identities (which locked
-- that Google or Microsoft account out of Clemali for good), what the chat
-- bots learnt of them, their conversations, their place on assistant lists
-- and their email links. The same deletions, for them.
delete from oauth_grants g using users u where u.id = g.user_id and u.deleted_at is not null;
delete from oauth_identities i using users u where u.id = i.user_id and u.deleted_at is not null;
delete from bot_identities b using users u where u.id = b.user_id and u.deleted_at is not null;
delete from conversations c using users u where u.id = c.user_id and u.deleted_at is not null;
delete from environment_members m using users u where u.id = m.user_id and u.deleted_at is not null;
delete from email_tokens t using users u where u.id = t.user_id and u.deleted_at is not null;

-- A conversation its person deleted is deleted for good a day later,
-- whatever the company's retention (store.PurgeConversations).
create index conversations_deleted_idx on conversations (deleted_at) where deleted_at is not null;

-- +goose Down
-- The deleted rows are not restored.
drop index conversations_deleted_idx;
