-- Optional transactional delivery for explicitly approved tenant log events.
-- A unique bounded slot keeps concurrent transactions from overbooking capacity.
CREATE TABLE tally.memorus_outbox (
    tenant_id UUID NOT NULL,
    event_id UUID NOT NULL,
    destination BYTEA NOT NULL CHECK (octet_length(destination) = 32),
    state TEXT NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','stored','cancelled','history','conflict','rejected')),
    slot SMALLINT CHECK (slot BETWEEN 1 AND 1024),
    payload BYTEA CHECK (octet_length(payload) BETWEEN 1 AND 16384),
    receipt_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    ready_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, event_id),
    CHECK ((state = 'pending') = (payload IS NOT NULL)),
    CHECK ((state = 'pending') = (slot IS NOT NULL)),
    CHECK ((state IN ('stored','history')) = (receipt_id IS NOT NULL))
);
CREATE UNIQUE INDEX memorus_outbox_slots ON tally.memorus_outbox (tenant_id, slot)
    WHERE slot IS NOT NULL;
CREATE INDEX memorus_outbox_ready ON tally.memorus_outbox (tenant_id, destination, ready_at, event_id)
    WHERE state = 'pending';
ALTER TABLE tally.memorus_outbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE tally.memorus_outbox FORCE ROW LEVEL SECURITY;
CREATE POLICY memorus_outbox_tenant ON tally.memorus_outbox
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
