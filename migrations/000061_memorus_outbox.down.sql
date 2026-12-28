-- Migration owner only. Keep the exclusive lock until drop, including the
-- all-tenant check. An exception rolls back the temporary change to FORCE.
DO $$
BEGIN
    LOCK TABLE tally.memorus_outbox IN ACCESS EXCLUSIVE MODE;
    ALTER TABLE tally.memorus_outbox NO FORCE ROW LEVEL SECURITY;
    IF EXISTS (SELECT 1 FROM tally.memorus_outbox) THEN
        RAISE EXCEPTION 'Reconcile, archive and clear the Memorus outbox before downgrade';
    END IF;
    DROP TABLE tally.memorus_outbox;
END $$;
