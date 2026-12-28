package memorusclient

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
)

func TestOutboxHealthSchemaAndFailure(t *testing.T) {
	client, _ := New(Config{BaseURL: "https://host/api/v1", APIKey: "dummy-secret"})
	tenant := uuid.New()
	ctx := context.Background()
	if _, err := client.OutboxHealth(ctx, new(sql.DB), uuid.Nil); err != ErrOutboxInvalid {
		t.Fatal("nil tenant")
	}
	if _, err := client.OutboxHealth(ctx, nil, tenant); err != ErrOutboxInvalid {
		t.Fatal("nil db")
	}
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, fail := range []bool{false, true} {
		m.ExpectBegin()
		m.ExpectExec("SELECT set_config").WithArgs(tenant.String()).WillReturnResult(sqlmock.NewResult(0, 1))
		q := m.ExpectQuery("SELECT floor.*slot IS NOT NULL").WithArgs(tenant, client.destination(), 4097)
		if fail {
			q.WillReturnError(errors.New("private"))
		} else {
			q.WillReturnRows(sqlmock.NewRows([]string{"at", "pending", "ready", "deferred", "age", "held", "completed", "cancelled"}).AddRow(500, 10, 4, 3, 22, 4097, 4096, 4097))
		}
		m.ExpectRollback()
		h, err := client.OutboxHealth(ctx, db, tenant)
		if fail {
			if err != ErrOutboxStorage || h != (OutboxHealth{}) {
				t.Fatal("query failure must be unknown and sanitized")
			}
			continue
		}
		want := map[string]any{
			"schema": 1, "observed_at": int64(500), "ready": 4, "deferred": 3, "held": 4096,
			"used": 10, "limit": 1024, "oldest_pending_seconds": int64(22), "terminal_capped": true,
			"other": 3, "completed": 8192,
		}
		if err != nil || !reflect.DeepEqual(h.MetricsSnapshot(), want) {
			t.Fatalf("unexpected health %v %v", h, err)
		}
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
