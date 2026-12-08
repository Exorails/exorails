-- +goose Up

-- A document source limited to the folders chosen for it is a source: its
-- tools only search and read those folders, the answer engine treats them
-- so and the Sources table locks the choice. A row could still say
-- "action" or "both" (set before its folders were chosen, or through the
-- API, then limited again by a switch back to one shared account), and
-- the employee chat listed such a source among what the assistant acts
-- in. store.SetConnectorScoped now writes usage with scoped; this
-- rewrites the rows limited before it.
update tool_servers set usage = 'source', updated_at = now()
 where kind = 'connector' and connector_config @> '{"scoped": true}' and usage <> 'source';

-- +goose Down
-- The usage those rows had is not restored: nothing read it.
select 1;
