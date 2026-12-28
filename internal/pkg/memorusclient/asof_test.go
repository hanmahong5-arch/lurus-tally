package memorusclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchAsOf_SendsTheMomentAndTheFilter(t *testing.T) {
	var got map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"m1","user_id":"t1","content":"张三只收现金","score":0.9,"created_at":"2026-03-01T00:00:00Z"}]}`))
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 3, 31, 23, 59, 59, 0, time.FixedZone("CST", 8*3600))
	hits, err := c.SearchAsOf(context.Background(), "t1", "张三", 10, map[string]string{"subject_id": "partner:x"}, at)
	if err != nil {
		t.Fatal(err)
	}
	if got["as_of"][0] != "2026-03-31T15:59:59Z" {
		t.Errorf("as_of = %q (must be UTC RFC3339)", got["as_of"])
	}
	if got["metadata.subject_id"][0] != "partner:x" || got["user_id"][0] != "t1" {
		t.Errorf("filter params: %v", got)
	}
	if len(hits) != 1 || hits[0].Content != "张三只收现金" {
		t.Errorf("hits: %+v", hits)
	}
}

func TestSearchPartialRecall(t *testing.T) {
	const empty = `{"results":[]}`
	const hit = `{"results":[{"id":"m1","content":"private-body","metadata":{"id":"m1","user_id":"shop"}}]}`
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, tc := range []struct {
			name   string
			header []string
			body   string
			want   int
			fail   error
		}{
			{"partial-empty", []string{"partial"}, empty, 0, ErrPartialRecall},
			{"partial-hit", []string{"partial"}, hit, 0, ErrPartialRecall},
			{"repeated", []string{"private-header", "PaRTial"}, hit, 0, ErrPartialRecall},
			{"combined", []string{"other,  PARTIAL ,unknown"}, empty, 0, ErrPartialRecall},
			{"before-decode", []string{"partial"}, "private-body", 0, ErrPartialRecall},
			{"normal-empty", nil, empty, 0, nil},
			{"normal-hit", nil, hit, 1, nil},
			{"different-token", []string{"not-partial"}, hit, 1, nil},
			{"unauthorized", []string{"partial"}, hit, 0, ErrUnauthorized},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != method {
						t.Error("unexpected request method")
					}
					for _, v := range tc.header {
						w.Header().Add("x-memorus-recall", v)
					}
					if tc.fail == ErrUnauthorized {
						w.WriteHeader(http.StatusUnauthorized)
					}
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()
				c, err := New(Config{BaseURL: srv.URL + "/api/v1", APIKey: "private-key", JSONSearch: method == http.MethodPost})
				if err != nil {
					t.Fatal(err)
				}
				rows, err := c.SearchAsOf(context.Background(), "shop", "private-query", 1, nil, time.Now())
				if calls.Load() != 1 {
					t.Error("search was retried")
				}
				if !errors.Is(err, tc.fail) || len(rows) != tc.want {
					t.Fatal("incorrect recall outcome")
				}
				if tc.fail == ErrPartialRecall && (rows != nil || !IsUnavailable(err) || err.Error() != "memorus unavailable: partial recall") {
					t.Error("partial recall must be unavailable without private details")
				}
			})
		}
	}
}
