package memorusclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRecallStatusAcrossEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   int
		header string
		want   error
	}{
		{"timeout", 408, "", context.DeadlineExceeded},
		{"gateway", 504, "", context.DeadlineExceeded},
		{"partial-response", 206, "", ErrPartialRecall},
		{"partial-index", 200, "full, PARTIAL", ErrPartialRecall},
		{"accepted", 202, "", ErrUnavailable},
		{"full", 200, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Memorus-Recall", tc.header)
				w.WriteHeader(tc.code)
				if strings.Contains(r.URL.Path, "objects") {
					fmt.Fprint(w, scopedObjectBody)
				} else {
					fmt.Fprint(w, `{"results":[]}`)
				}
			}))
			defer srv.Close()
			c, err := New(Config{BaseURL: srv.URL, APIKey: "test", JSONSearch: true})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			hits, err := c.Search(ctx, "shop", "private", 5)
			obj, oerr := c.GetScopedObject(ctx, "shop", "partner:x", nil)
			for _, got := range []error{err, oerr} {
				if !errors.Is(got, tc.want) || got != nil && (!errors.Is(got, ErrUnavailable) || strings.Contains(got.Error(), "private")) {
					t.Fatalf("unexpected recall error: %v", got)
				}
			}
			if (hits == nil) != (tc.want != nil) || (obj == nil) != (tc.want != nil) {
				t.Fatal("unexpected publication")
			}
		})
	}
}

func TestRecallDeadlineRedactsQuery(t *testing.T) {
	c, err := New(Config{BaseURL: "http://127.0.0.1:1/api/v1", APIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	_, err = c.Search(ctx, "shop", "private", 5)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "private") {
		t.Fatalf("unexpected deadline: %v", err)
	}
}
