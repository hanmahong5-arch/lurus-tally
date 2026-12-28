package memorusclient

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
)

const terminalSampleLimit = 4096

// OutboxHealth is a point-in-time operator summary for one authorized shop.
// Pending includes slots occupied under older destinations. All other counts
// and the oldest age describe only this client's current destination.
// Held, Completed and Cancelled are each capped at terminalSampleLimit.
type OutboxHealth struct {
	ObservedAt                             int64
	Ready, Deferred, Pending, PendingLimit int
	Held, Completed, Cancelled             int
	OldestPendingSeconds                   int64 // -1 when empty or clock ordering is suspect
	TerminalCapped                         bool
}

// MetricsSnapshot is the portable aggregate schema. Never publish across shops.
func (h OutboxHealth) MetricsSnapshot() map[string]any {
	return map[string]any{
		"schema": 1, "observed_at": h.ObservedAt, "ready": h.Ready, "deferred": h.Deferred, "held": h.Held,
		"used": h.Pending, "limit": h.PendingLimit,
		"oldest_pending_seconds": h.OldestPendingSeconds,
		"terminal_capped":        h.TerminalCapped, "other": h.Pending - h.Ready - h.Deferred,
		"completed": h.Completed + h.Cancelled,
	}
}

// One MVCC snapshot, no row claims. The slots index limits pending work to
// 1024 entries. Probe one extra terminal row per group to distinguish a full
// sample from an exact count without tallying the entire retained history.
const outboxHealthSQL = `
SELECT floor(extract(epoch FROM statement_timestamp()))::bigint, count(*),
       count(*) FILTER (WHERE destination=$2 AND ready_at<=statement_timestamp()),
       count(*) FILTER (WHERE destination=$2 AND ready_at>statement_timestamp()),
       CASE WHEN bool_or(created_at>statement_timestamp()) FILTER (WHERE destination=$2)
            THEN -1
            ELSE coalesce(floor(extract(epoch FROM statement_timestamp() -
                    min(created_at) FILTER (WHERE destination=$2)))::bigint,-1) END,
       (SELECT count(*) FROM (SELECT 1 FROM tally.memorus_outbox
           WHERE tenant_id=$1 AND destination=$2 AND state<>'pending'
             AND state IN ('history','conflict','rejected') LIMIT $3) held),
       (SELECT count(*) FROM (SELECT 1 FROM tally.memorus_outbox
           WHERE tenant_id=$1 AND destination=$2 AND state<>'pending'
             AND state='stored' LIMIT $3) stored),
       (SELECT count(*) FROM (SELECT 1 FROM tally.memorus_outbox
           WHERE tenant_id=$1 AND destination=$2 AND state<>'pending'
             AND state='cancelled' LIMIT $3) cancelled)
FROM tally.memorus_outbox WHERE tenant_id=$1 AND slot IS NOT NULL`

// OutboxHealth requires an operator-authorized tenant, never an unchecked
// request parameter. Treat errors as unknown health. No HTTP request is made.
func (c *Client) OutboxHealth(ctx context.Context, db *sql.DB, tenant uuid.UUID) (OutboxHealth, error) {
	if !c.validScope(tenant) || db == nil {
		return OutboxHealth{}, ErrOutboxInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tx, err := tenantTx(ctx, db, tenant)
	if err != nil {
		return OutboxHealth{}, err
	}
	defer tx.Rollback()
	h := OutboxHealth{PendingLimit: 1024}
	err = tx.QueryRowContext(ctx, outboxHealthSQL, tenant, c.destination(), terminalSampleLimit+1).Scan(
		&h.ObservedAt, &h.Pending, &h.Ready, &h.Deferred, &h.OldestPendingSeconds,
		&h.Held, &h.Completed, &h.Cancelled)
	if err != nil {
		return OutboxHealth{}, storageError(ctx)
	}
	for _, n := range []*int{&h.Held, &h.Completed, &h.Cancelled} {
		if *n > terminalSampleLimit {
			*n = terminalSampleLimit
			h.TerminalCapped = true
		}
	}
	return h, nil
}
