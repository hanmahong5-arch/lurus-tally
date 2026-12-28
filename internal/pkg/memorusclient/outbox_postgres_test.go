//go:build integration

package memorusclient

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/migrations"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Only a fresh disposable database may be used. CREATE SCHEMA deliberately
// fails before any migration if an existing Tally schema is present.
func TestOutboxPostgres(t *testing.T) {
	dsn := os.Getenv("TALLY_OUTBOX_EMPTY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an empty local PostgreSQL test database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal("database open")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(q string) { t.Helper(); _, err := db.ExecContext(ctx, q); must(err) }
	run("CREATE SCHEMA tally")
	migration := func(direction string) string {
		s, err := migrations.FS.ReadFile("000061_memorus_outbox." + direction + ".sql")
		must(err)
		return string(s)
	}
	run(migration("up"))
	run(migration("down"))
	run(migration("up"))
	var calls atomic.Int64
	c := writer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"id":"`+onceID+`","content":"record","event":"ADD"}`)
	})
	peer, _ := New(Config{BaseURL: c.baseURL, APIKey: "rotated"})
	tenant, other, key := uuid.New(), uuid.New(), uuid.New()
	begin := func() *sql.Tx { tx, err := tenantTx(ctx, db, tenant); must(err); return tx }
	pending := func(client *Client, id uuid.UUID, want int) {
		t.Helper()
		ids, err := client.PendingLogs(ctx, db, id, 100)
		must(err)
		if len(ids) != want || want == 1 && ids[0] != key {
			t.Fatal("unexpected pending list")
		}
	}
	tx := begin()
	must(c.EnqueueLog(ctx, tx, tenant, key, "record", nil))
	pending(c, tenant, 0)
	must(tx.Rollback())
	pending(c, tenant, 0)
	tx = begin()
	must(c.EnqueueLog(ctx, tx, tenant, key, "record", nil))
	if !errors.Is(c.EnqueueLog(ctx, tx, tenant, key, "record", nil), ErrOutboxBusy) {
		t.Fatal("duplicate overwritten")
	}
	must(tx.Commit())
	pending(c, tenant, 1)
	pending(peer, tenant, 0)
	pending(c, other, 0)
	if _, err := peer.DeliverLog(ctx, db, tenant, key); err != ErrOutboxMissing {
		t.Fatal("credential changed")
	}
	if _, err := c.DeliverLog(ctx, db, other, key); err != ErrOutboxMissing {
		t.Fatal("wrong shop")
	}
	tx = begin()
	must(c.CancelLog(ctx, tx, tenant, key))
	if _, err := c.DeliverLog(ctx, db, tenant, key); err != ErrOutboxMissing {
		t.Fatal("sent during cancellation")
	}
	must(tx.Rollback())
	if calls.Load() != 0 {
		t.Fatal("unexpected request")
	}
	row, err := c.DeliverLog(ctx, db, tenant, key)
	must(err)
	if row.ID != onceID {
		t.Fatal("wrong receipt")
	}
	status, err := c.LogOutcome(ctx, db, tenant, key)
	must(err)
	if status.State != "stored" || status.ReceiptID != onceID {
		t.Fatal("lost receipt")
	}
	pending(c, tenant, 0)
	tx = begin()
	second := uuid.New()
	must(c.EnqueueLog(ctx, tx, tenant, second, "record", nil))
	must(c.CancelLog(ctx, tx, tenant, second))
	if !errors.Is(c.EnqueueLog(ctx, tx, tenant, second, "record", nil), ErrOutboxBusy) {
		t.Fatal("cancelled event reused")
	}
	var count int
	must(tx.QueryRowContext(ctx, "SELECT count(*) FROM tally.memorus_outbox WHERE payload IS NULL AND slot IS NULL").Scan(&count))
	if count != 2 {
		t.Fatal("terminal payload retained")
	}
	must(tx.Commit())
	if _, err := c.DeliverLog(ctx, db, tenant, second); err != ErrOutboxMissing || calls.Load() != 1 {
		t.Fatal("cancelled event sent")
	}
	tx = begin()
	_, err = tx.ExecContext(ctx, `INSERT INTO tally.memorus_outbox(tenant_id,event_id,destination,payload,slot)
        SELECT $1,gen_random_uuid(),$2,$3,i FROM generate_series(1,1024) AS g(i)`, tenant, c.destination(), []byte("{}"))
	must(err)
	if !errors.Is(c.EnqueueLog(ctx, tx, tenant, uuid.New(), "record", nil), ErrOutboxBusy) {
		t.Fatal("capacity exceeded")
	}
	must(tx.Rollback())
	if _, err := db.ExecContext(ctx, migration("down")); err == nil {
		t.Fatal("dropped nonempty outbox")
	}
}
