package memorusclient

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
)

func TestOutboxValidationAndDestination(t *testing.T) {
	c, _ := New(Config{BaseURL: "https://host/api/v1", APIKey: "dummy-secret"})
	for _, cfg := range []Config{{BaseURL: c.baseURL, APIKey: "different"}, {BaseURL: "https://peer/api/v1", APIKey: c.apiKey}} {
		other, _ := New(cfg)
		if bytes.Equal(c.destination(), other.destination()) || bytes.Contains(c.destination(), []byte(c.apiKey)) {
			t.Fatal("unsafe destination binding")
		}
	}
	ctx := context.Background()
	tx := new(sql.Tx)
	for _, tc := range []struct {
		tenant, key uuid.UUID
		content     string
		meta        map[string]any
	}{
		{uuid.Nil, uuid.New(), "x", nil}, {uuid.New(), uuid.Nil, "x", nil},
		{uuid.New(), uuid.New(), " ", nil}, {uuid.New(), uuid.New(), strings.Repeat("a", 16384), nil},
		{uuid.New(), uuid.New(), "x", map[string]any{"x": make(chan int)}},
	} {
		if c.EnqueueLog(ctx, tx, tc.tenant, tc.key, tc.content, tc.meta) != ErrOutboxInvalid {
			t.Fatal("invalid enqueue accepted")
		}
	}
	if _, err := c.PendingLogs(ctx, new(sql.DB), uuid.New(), 101); err != ErrOutboxInvalid {
		t.Fatal("unbounded list")
	}
}

func TestOutboxSendTransitions(t *testing.T) {
	key, tenant := uuid.MustParse(onceKey), uuid.New()
	const good = `{"id":"` + onceID + `","content":"record","event":"ADD"}`
	for _, tc := range []struct {
		name            string
		status          int
		response, state string
		receipt         any
		delay           int64
		failCommit      bool
		want            error
	}{
		{"stored", 201, good, "stored", onceID, 0, false, nil},
		{"lost commit", 201, good, "stored", onceID, 0, true, ErrWriteUnknown},
		{"truncated", 201, `{"id":`, "", nil, 0, false, ErrWriteUnknown},
		{"conflict", 409, `{"error":{"code":409,"message":"private"}}`, "conflict", nil, 0, false, ErrWriteConflict},
		{"partial", 409, `{"error":{"code":409,"message":"private","stored_id":"` + onceID + `"}}`, "history", onceID, 0, false, ErrWriteUnknown},
		{"busy", 429, "", "pending", nil, 17, false, ErrUnavailable},
		{"unauthorized", 401, "", "rejected", nil, 0, false, ErrUnauthorized},
		{"failure", 503, "", "", nil, 0, false, ErrWriteUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := writer(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Header.Get("Idempotency-Key") != onceKey || !bytes.Contains(body, []byte(`"ordinal":9007199254740993`)) ||
					!bytes.Contains(body, []byte(`"user_id":"`+tenant.String()+`"`)) {
					t.Error("request scope or metadata changed")
				}
				w.Header().Set("Retry-After", "17")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.response)
			})
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectBegin()
			mock.ExpectExec("SELECT set_config").WithArgs(tenant.String()).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT payload .* FOR UPDATE SKIP LOCKED").WithArgs(tenant, key, c.destination()).WillReturnRows(
				sqlmock.NewRows([]string{"payload"}).AddRow([]byte(`{"Content":"record","Metadata":{"ordinal":9007199254740993}}`)))
			if tc.state == "" {
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("UPDATE tally.memorus_outbox").WithArgs(tenant, key, c.destination(), tc.state, tc.receipt, tc.delay).WillReturnResult(sqlmock.NewResult(0, 1))
				commit := mock.ExpectCommit()
				if tc.failCommit {
					commit.WillReturnError(errors.New("private"))
				}
			}
			row, err := c.DeliverLog(context.Background(), db, tenant, key)
			if !errors.Is(err, tc.want) || (err != nil && (row != nil || strings.Contains(err.Error(), "private"))) ||
				(err == nil && (row == nil || row.ID != onceID)) {
				t.Fatalf("wrong delivery outcome %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
