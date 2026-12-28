package memorusclient

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

const logID = "a5014911-e175-4a31-a7d7-0ae7d16b167a"
const ack = `{"id":"` + logID + `","event":"ADD"}`

func writer(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL + "/api/v1", APIKey: "k", WriteConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWriteLimitCancellationAndReuse(t *testing.T) {
	for _, bad := range []int{-1, 65536} {
		if _, err := New(Config{BaseURL: "http://localhost/api/v1", APIKey: "k", WriteConcurrency: bad}); err == nil {
			t.Fatal("invalid limit")
		}
	}
	var sent atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	c := writer(t, func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if json.NewDecoder(r.Body).Decode(&data) != nil || r.Method != "POST" || r.URL.Path != "/api/v1/memories" || r.Header.Get("X-API-Key") != "k" || data["user_id"] != "u" {
			t.Error("bad request")
		}
		switch sent.Add(1) {
		case 1:
			if data["mode"] != nil {
				t.Error("unexpected legacy mode")
			}
			close(started)
			<-release
		case 2:
			if data["mode"] != "log" {
				t.Error("missing mode")
			}
		default:
			t.Error("extra attempt")
		}
		w.WriteHeader(201)
		io.WriteString(w, ack)
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	done := make(chan error, 1)
	go func() { _, err := c.Add(context.Background(), "u", "one", nil); done <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("not started")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.AddLog(ctx, "u", "two", nil); !errors.Is(err, context.DeadlineExceeded) || !IsUnavailable(err) || errors.Is(err, ErrWriteUnknown) {
		t.Fatalf("unexpected wait result %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	result, err := c.AddLog(context.Background(), "u", "two", nil)
	if err != nil || result.ID != logID || sent.Load() != 2 {
		t.Fatal("slot release or receipt")
	}
}

func TestWriteRejectionReuseAndNoReplay(t *testing.T) {
	var sent atomic.Int32
	var addr atomic.Value
	c := writer(t, func(w http.ResponseWriter, r *http.Request) {
		if sent.Add(1) == 1 {
			addr.Store(r.RemoteAddr)
		}
		if r.RemoteAddr != addr.Load() {
			t.Error("did not reuse connection")
		}
		if r.Method == "GET" {
			io.WriteString(w, `{"results":[]}`)
			return
		}
		switch sent.Load() {
		case 1:
			w.Header().Set("Retry-After", "1")
		case 2:
			w.Header().Set("Retry-After", "-1")
		case 3:
			w.Header().Set("Retry-After", "9999999999999999999999999")
		case 4:
			w.Header().Add("Retry-After", "1")
			w.Header().Add("Retry-After", "2")
		}
		w.WriteHeader(429)
		io.WriteString(w, "private")
	})
	for n := range 7 {
		_, err := c.AddLog(context.Background(), "u", "one", nil)
		var rejection *WriteRejected
		want := time.Duration(0)
		if n == 0 {
			want = time.Second
		}
		if !errors.As(err, &rejection) || !IsUnavailable(err) || errors.Is(err, ErrWriteUnknown) || rejection.RetryAfter != want || strings.Contains(err.Error(), "private") {
			t.Fatalf("bad rejection %v", err)
		}
	}
	if _, err := c.Search(context.Background(), "u", "one", 1); err != nil || sent.Load() != 8 {
		t.Fatalf("blocked read: %v", err)
	}
}

func TestAddLogAmbiguityNoReplay(t *testing.T) {
	for i, tc := range []struct {
		status int
		body   string
	}{
		{200, ack}, {409, "private"}, {507, "private"}, {503, "private"}, {307, "private"},
		{201, ""}, {201, ack + ack}, {201, `{"id":"invalid"}`}, {201, `{"id":"` + logID + `","id":"` + logID + `"}`},
		{201, `{"id":"` + logID + `","event":"NOOP"}`}, {201, `{"id":"` + logID + `","user_id":"peer"}`},
		{201, `{"id":"` + logID + `","content":"different"}`}, {201, "truncated"},
		{201, `{"id":"` + logID + `","ID":"different"}`},
		{201, `{"id":"` + logID + `","created_at":null}`},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			var calls atomic.Int32
			c := writer(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.status == 307 {
					w.Header().Set("Location", "/next")
				}
				if tc.body == "truncated" {
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(tc.status)
					io.WriteString(w, ack)
					return
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			m, err := c.AddLog(context.Background(), "u", "private", nil)
			if m != nil || !errors.Is(err, ErrWriteUnknown) || !IsUnavailable(err) || calls.Load() != 1 || strings.Contains(err.Error(), "private") {
				t.Fatal("unexpected acknowledgement or replay")
			}
		})
	}
}

func TestAddLogLive(t *testing.T) {
	key := rand.Text()
	start := memorustest.Starter(t, key)
	url, stop := start("write-log", "")
	c, err := New(Config{BaseURL: url, APIKey: key, WriteConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := c.AddLog(ctx, "shop", "TALLY164", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.AddLog(ctx, "shop", "TALLY164", nil)
	if err != nil || first.ID == second.ID {
		t.Fatal("missing distinct log IDs")
	}
	stop()
	url, stop = start("read-log", "")
	defer stop()
	c, err = New(Config{BaseURL: url, APIKey: key, JSONSearch: true})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := c.Search(ctx, "shop", "TALLY164", 5)
	if err != nil || len(hits) != 2 || hits[0].ID == hits[1].ID {
		t.Fatalf("recall count=%d err=%v", len(hits), err)
	}
	for _, hit := range hits {
		if hit.ID != first.ID && hit.ID != second.ID {
			t.Fatal("unknown receipt")
		}
	}
	hits, err = c.Search(ctx, "other", "TALLY164", 5)
	if err != nil || len(hits) != 0 {
		t.Fatal("foreign receipt")
	}
}
