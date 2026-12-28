package memorusclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Errors contain neither the event nor the underlying database diagnostics.
var (
	ErrOutboxInvalid = errors.New("memorus outbox: invalid input")
	ErrOutboxMissing = errors.New("memorus outbox: no eligible event")
	ErrOutboxBusy    = errors.New("memorus outbox: full, occupied key or concurrent enqueue")
	ErrOutboxStorage = errors.New("memorus outbox: database failure")
)

type logPayload struct {
	Content  string
	Metadata map[string]any
}

func (c *Client) destination() []byte {
	raw, _ := json.Marshal([3]string{"tally-log-v1", c.baseURL, c.apiKey})
	digest := sha256.Sum256(raw)
	return digest[:]
}

func (c *Client) validScope(tenant uuid.UUID) bool {
	return c != nil && c.baseURL != "" && c.apiKey != "" && tenant != uuid.Nil &&
		utf8.ValidString(c.baseURL) && utf8.ValidString(c.apiKey)
}

func validEvent(key uuid.UUID) bool {
	return key.Version() == 4 && key.Variant() == uuid.RFC4122
}

func storageError(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrOutboxStorage
}

// EnqueueLog snapshots one approved log in the caller's tenant transaction.
// Commit the source event and this entry together. A busy result requires
// reconciliation in the source transaction, never mint a replacement key.
func (c *Client) EnqueueLog(ctx context.Context, tx *sql.Tx, tenant, key uuid.UUID, content string, meta map[string]any) error {
	if !c.validScope(tenant) || !validEvent(key) || tx == nil ||
		!utf8.ValidString(content) || strings.TrimSpace(content) == "" || len(content) > 16384 {
		return ErrOutboxInvalid
	}
	payload, err := json.Marshal(logPayload{content, meta})
	if err != nil || len(payload) > 16384 {
		return ErrOutboxInvalid
	}
	// The unique partial index also enforces the bound under concurrent or
	// repeatable-read snapshots. Never overwrite an earlier event on conflict.
	res, err := tx.ExecContext(ctx, `
        INSERT INTO tally.memorus_outbox(tenant_id,event_id,destination,payload,slot)
        SELECT $1,$2,$3,$4,n FROM generate_series(1,1024) AS g(n)
        WHERE NULLIF(current_setting('app.tenant_id',true),'')::uuid=$1::uuid
          AND NOT EXISTS(SELECT 1 FROM tally.memorus_outbox WHERE tenant_id=$1 AND slot=n)
        ORDER BY n LIMIT 1 ON CONFLICT DO NOTHING`, tenant, key, c.destination(), payload)
	if err != nil {
		return storageError(ctx)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrOutboxBusy
	}
	return nil
}

// CancelLog retires a pending event and clears its payload within the caller's
// transaction. It cannot revoke a request already sent to the remote service.
func (c *Client) CancelLog(ctx context.Context, tx *sql.Tx, tenant, key uuid.UUID) error {
	if !c.validScope(tenant) || !validEvent(key) || tx == nil {
		return ErrOutboxInvalid
	}
	res, err := tx.ExecContext(ctx, `
        UPDATE tally.memorus_outbox SET state='cancelled',payload=NULL,slot=NULL
        WHERE tenant_id=$1 AND event_id=$2 AND destination=$3 AND state='pending'
          AND NULLIF(current_setting('app.tenant_id',true),'')::uuid=$1::uuid`, tenant, key, c.destination())
	if err != nil {
		return storageError(ctx)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrOutboxMissing
	}
	return nil
}

func tenantTx(ctx context.Context, db *sql.DB, tenant uuid.UUID) (*sql.Tx, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, storageError(ctx)
	}
	if _, err := tx.ExecContext(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant.String()); err != nil {
		_ = tx.Rollback()
		return nil, storageError(ctx)
	}
	return tx, nil
}

// PendingLogs lists only eligible keys for one already-authorized tenant.
// It is a snapshot, not a claim. Recheck source consent before DeliverLog.
func (c *Client) PendingLogs(ctx context.Context, db *sql.DB, tenant uuid.UUID, limit int) ([]uuid.UUID, error) {
	if !c.validScope(tenant) || db == nil || limit < 1 || limit > 100 {
		return nil, ErrOutboxInvalid
	}
	tx, err := tenantTx(ctx, db, tenant)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `
        SELECT event_id FROM tally.memorus_outbox
        WHERE tenant_id=$1 AND destination=$2 AND state='pending' AND ready_at<=now()
        ORDER BY ready_at,event_id LIMIT $3`, tenant, c.destination(), limit)
	if err != nil {
		return nil, storageError(ctx)
	}
	defer rows.Close()
	ids := make([]uuid.UUID, 0, limit)
	for rows.Next() {
		var id uuid.UUID
		if rows.Scan(&id) != nil || !validEvent(id) {
			return nil, storageError(ctx)
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		return nil, storageError(ctx)
	}
	return ids, nil
}

// DeliverLog performs one send on a dedicated transaction after the business
// commit. The row lock serializes cancellation and releases on process loss.
// If the HTTP receipt or local commit is lost, reuse the original event key.
func (c *Client) DeliverLog(ctx context.Context, db *sql.DB, tenant, key uuid.UUID) (*Memory, error) {
	if !c.validScope(tenant) || !validEvent(key) || db == nil || c.writes == nil || c.writes.Timeout <= 0 {
		return nil, ErrOutboxInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := tenantTx(ctx, db, tenant)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw []byte
	err = tx.QueryRowContext(ctx, `
        SELECT payload FROM tally.memorus_outbox
        WHERE tenant_id=$1 AND event_id=$2 AND destination=$3 AND state='pending' AND ready_at<=now()
        FOR UPDATE SKIP LOCKED`, tenant, key, c.destination()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOutboxMissing
	}
	if err != nil {
		return nil, storageError(ctx)
	}
	var payload logPayload
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber() // Preserve large integer metadata across replay.
	if !json.Valid(raw) || decoder.Decode(&payload) != nil || strings.TrimSpace(payload.Content) == "" {
		return nil, ErrOutboxInvalid
	}

	result, sendErr := c.AddLogOnce(ctx, tenant.String(), payload.Content, payload.Metadata, key.String())
	var history *HistoryPending
	var rejected *WriteRejected
	var id any
	state := "rejected"
	delay := int64(0)
	switch {
	case sendErr == nil:
		state, id = "stored", result.ID
	case errors.As(sendErr, &history):
		state, id = "history", history.StoredID
	case errors.Is(sendErr, ErrWriteConflict):
		state = "conflict"
	case errors.As(sendErr, &rejected):
		state, delay = "pending", max(1, int64(rejected.RetryAfter.Seconds()))
	case errors.Is(sendErr, ErrWriteUnknown), sendErr == ErrUnavailable:
		return nil, sendErr // Roll back the claim, do not invent a new event.
	}
	res, err := tx.ExecContext(ctx, `
        UPDATE tally.memorus_outbox SET state=$4,receipt_id=$5,
          payload=CASE WHEN $4='pending' THEN payload END,
          slot=CASE WHEN $4='pending' THEN slot END,
          ready_at=clock_timestamp()+$6::bigint*interval '1 second'
        WHERE tenant_id=$1 AND event_id=$2 AND destination=$3 AND state='pending'`,
		tenant, key, c.destination(), state, id, delay)
	if err != nil {
		return nil, ErrWriteUnknown
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrWriteUnknown
	}
	if tx.Commit() != nil {
		return nil, ErrWriteUnknown
	}
	return result, sendErr
}

// LogStatus is the last committed local delivery outcome. A stored receipt
// does not imply that the remote memory still exists or remains authorized.
type LogStatus struct {
	State     string
	ReceiptID string
}

// LogOutcome recovers the outcome even after a committed worker lost its reply.
func (c *Client) LogOutcome(ctx context.Context, db *sql.DB, tenant, key uuid.UUID) (LogStatus, error) {
	if !c.validScope(tenant) || !validEvent(key) || db == nil {
		return LogStatus{}, ErrOutboxInvalid
	}
	tx, err := tenantTx(ctx, db, tenant)
	if err != nil {
		return LogStatus{}, err
	}
	defer tx.Rollback()
	var out LogStatus
	err = tx.QueryRowContext(ctx, `
        SELECT state,coalesce(receipt_id::text,'') FROM tally.memorus_outbox
        WHERE tenant_id=$1 AND event_id=$2 AND destination=$3`, tenant, key, c.destination()).Scan(&out.State, &out.ReceiptID)
	if errors.Is(err, sql.ErrNoRows) {
		return LogStatus{}, ErrOutboxMissing
	}
	if err != nil {
		return LogStatus{}, storageError(ctx)
	}
	return out, nil
}
