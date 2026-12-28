package memorusclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

func TestScopedContract(t *testing.T) {
	const valid = `{"id":"one","content":"secret","metadata":{"id":"one","user_id":"shop","metadata":{"subject_id":"abc"}}}`
	for _, bad := range []string{"null", "{}", `{"results":null}`, `{"results":[]}{}`, `{"results":[null]}`} {
		t.Run(bad, func(t *testing.T) { assertRejected(t, bad) })
	}
	for _, bad := range []string{strings.Replace(valid, "shop", "other", 1), strings.Replace(valid, "abc", "xyz", 1), strings.Replace(valid, "one", "two", 1), strings.Replace(valid, "user_id", "missing", 1)} {
		assertRejected(t, `{"results":[`+valid+","+bad+"]}")
	}
}

func assertRejected(t *testing.T, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.Method != "POST" || r.Header.Get("X-API-Key") != "k" {
			t.Error("unexpected transport")
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, APIKey: "k", JSONSearch: true})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := c.SearchWithFilter(context.Background(), "shop", "secret", 5, map[string]string{"subject_id": "abc"})
	if hits != nil || !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("invalid response accepted or exposed: %v", err)
	}
}

func newLiveServerStarter(t *testing.T, key string) func(run, extra string) (func(string) *Client, func()) {
	start := memorustest.Starter(t, key)
	return func(run, extra string) (func(string) *Client, func()) {
		url, stop := start(run, extra)
		newClient := func(k string) *Client {
			c, err := New(Config{BaseURL: url, APIKey: k, JSONSearch: true})
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		return newClient, stop
	}
}

func TestScopedLive(t *testing.T) {
	key := rand.Text()
	start := newLiveServerStarter(t, key)
	newClient, stop := start("write", "")
	c := newClient(key)
	ctx := context.Background()
	const query = "TALLY428"
	const content = "TALLY428 customer requests paper receipts"
	if _, err := c.Add(ctx, "shop", content, map[string]any{"subject_id": "partner:abc"}); err != nil {
		t.Fatal(err)
	}
	stop()
	newClient, stop = start("read", "")
	c = newClient(key)
	filter := map[string]string{"subject_id": "partner:abc"}
	hits, err := c.SearchWithFilter(ctx, "shop", query, 5, filter)
	if err != nil || len(hits) != 1 || hits[0].Content != content || hits[0].UserID != "shop" {
		t.Fatalf("recall %v %v", hits, err)
	}
	empty := func(rows []Memory, err error) {
		t.Helper()
		if err != nil || rows == nil || len(rows) != 0 {
			t.Fatalf("expected empty results: %v %v", rows, err)
		}
	}
	empty(c.Search(ctx, "other", query, 5))
	empty(c.SearchWithFilter(ctx, "shop", query, 5, map[string]string{"subject_id": "partner:xyz"}))
	empty(c.SearchAsOf(ctx, "shop", query, 5, filter, time.Unix(1, 0)))
	if _, err := newClient("wrong").Search(ctx, "shop", query, 5); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("auth: %v", err)
	}
	if err := c.Delete(ctx, hits[0].ID); err != nil {
		t.Fatal(err)
	}
	empty(c.Search(ctx, "shop", query, 5))
	stop()
	newClient, _ = start("after-delete", "")
	empty(newClient(key).Search(ctx, "shop", query, 5))
}
