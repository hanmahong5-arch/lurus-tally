-- Bound each terminal status probe by destination and state. No payload or ID
-- columns are needed to count terminal events.
CREATE INDEX memorus_outbox_terminal ON tally.memorus_outbox (tenant_id, destination, state)
    WHERE state <> 'pending';
