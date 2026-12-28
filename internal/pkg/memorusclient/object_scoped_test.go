package memorusclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

const scopedObjectBody = `{"user_id":"shop","subject_id":"partner:x","slots":[{"slot":"taste","single":false,"values":[{"id":"row","content":"private"}]}],"untyped":[],"conflicts":[],"truncated":false}`

func TestScopedObjectContract(t *testing.T) {
	at := time.Date(2026, 4, 1, 9, 0, 0, 12, time.FixedZone("CST", 8*3600))
	c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v1/objects/partner:x" || r.Header.Get("X-API-Key") != "test-key" || q.Get("user_id") != "shop" || q.Get("include_untyped") != "false" || q.Get("as_of") != "2026-04-01T01:00:00.000000012Z" {
			t.Error("unexpected scoped request")
		}
		fmt.Fprint(w, strings.Replace(scopedObjectBody, "{", `{"as_of":"2026-04-01T09:00:00.000000012+08:00",`, 1))
	})
	v, err := c.GetScopedObject(context.Background(), "shop", "partner:x", &at)
	if err != nil || v == nil || v.UserID != "shop" || v.AsOf == nil || !v.AsOf.Equal(at) || v.Slot("taste") == nil || len(v.Slot("taste").Values) != 1 {
		t.Fatalf("scoped read failed: %v", err)
	}
	if v, err := c.GetScopedObject(context.Background(), "shop", "../", &at); v != nil || !errors.Is(err, ErrUnavailable) {
		t.Fatal("bad subject accepted")
	}
}

func TestScopedObjectRejectsPartialOrAmbiguous(t *testing.T) {
	cases := [][2]string{
		{`"user_id":"shop",`, ""}, {"shop", "other"}, {"partner:x", "partner:y"},
		{"{", `{"user_id":"other",`}, {"{", `{"USER_ID":"other",`},
		{"{", `{"as_of":"2026-04-01T00:00:00Z",`},
		{`"truncated":false`, `"truncated":true`}, {`,"truncated":false`, ""},
		{`"untyped":[]`, `"untyped":[{}]`}, {`"conflicts":[]`, `"conflicts":null`},
		{`"single":false`, `"single":true`}, {`"row"`, `""`},
		{`"private"`, `""`}, {`"truncated":false}`, `"truncated":false}{}`},
	}
	for i, test := range cases {
		body := strings.Replace(scopedObjectBody, test[0], test[1], 1)
		c := newHandoffTestClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) })
		if v, err := c.GetScopedObject(context.Background(), "shop", "partner:x", nil); v != nil || !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "private") {
			t.Errorf("case %d did not fail closed", i)
		}
	}
}
func TestScopedObjectNoFallback(t *testing.T) {
	for _, code := range []int{200, 302, 404, 503} {
		var calls atomic.Int32
		c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/api/v1/objects/partner:x" || r.URL.Query().Get("user_id") != "shop" || r.URL.Query().Get("as_of") == "" {
				t.Error("redirect or unscoped retry")
				return
			}
			w.Header().Set("Location", "/fallback")
			w.WriteHeader(code)
			fmt.Fprint(w, scopedObjectBody)
		})
		at := time.Now()
		v, err := c.GetScopedObject(context.Background(), "shop", "partner:x", &at)
		want := ErrUnavailable
		if code == 404 {
			want = ErrUnsupported
		}
		if v != nil || !errors.Is(err, want) || calls.Load() < 1 || (code != 503 && calls.Load() != 1) {
			t.Errorf("status %d unexpected result: %v", code, err)
		}
	}
}

func TestScopedObjectLive(t *testing.T) {
	key := rand.Text()
	base, stop := memorustest.Starter(t, key)("shops", "")
	defer stop()
	c, err := New(Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	subject := "partner:" + uuid.NewString()
	a, b := uuid.NewString(), uuid.NewString()
	now := time.Now().UTC()
	write := func(shop, value string, age time.Duration) string {
		t.Helper()
		since := now.Add(-age)
		row, err := c.AddWithOptions(ctx, shop, "Customer pays by "+value, map[string]any{"subject_id": subject, "slot": "payment_method", "slot_single": true, "slot_value": value}, AddOptions{ValidFrom: &since})
		if err != nil || row == nil || row.ID == "" {
			t.Fatalf("write failed: %v", err)
		}
		return row.ID
	}
	first := write(a, "cash", 3*time.Hour)
	other := write(b, "card", 3*time.Hour)
	current := write(a, "transfer", time.Hour)
	check := func(shop string, at *time.Time, id, value string) {
		t.Helper()
		view, err := c.GetScopedObject(ctx, shop, subject, at)
		if err != nil || view == nil || view.UserID != shop || view.SubjectID != subject || len(view.Slots) != 1 || len(view.Conflicts) != 0 {
			t.Fatalf("unexpected scoped view: %v", err)
		}
		slot := view.Slot("payment_method")
		if slot == nil || len(slot.Values) != 1 || slot.Current == nil || slot.Current.ID != id || slot.Current.SlotValue != value {
			t.Fatalf("expected exactly one %s fact", value)
		}
	}
	past := now.Add(-2 * time.Hour)
	check(a, nil, current, "transfer")
	check(b, nil, other, "card")
	check(a, &past, first, "cash")
	check(b, &past, other, "card")
	empty, err := c.GetScopedObject(ctx, uuid.NewString(), subject, nil)
	if err != nil || empty == nil || len(empty.Slots) != 0 || len(empty.Conflicts) != 0 {
		t.Fatalf("unknown shop received evidence: %v", err)
	}
}
