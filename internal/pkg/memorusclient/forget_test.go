package memorusclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

func TestForgetSlotWire(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		body string
		want ForgetResult
	}{
		{`{"erased":3,"receipt_sha256":"` + digest + `"}`, ForgetResult{3, digest}},
		{`{"erased":1,"receipt_sha256":null}`, ForgetResult{1, ""}},
		{`{"erased":0,"receipt_sha256":null}`, ForgetResult{}},
	} {
		c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.URL.RequestURI() != "/api/v1/objects/partner:abc/slots/payment_method/forget" ||
				r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-API-Key") != "test-key" ||
				string(data) != `{"confirm":"all_versions","user_id":"shop"}` {
				t.Error("unexpected forget request")
			}
			_, _ = io.WriteString(w, tc.body)
		})
		got, err := c.ForgetSlot(context.Background(), "shop", "partner:abc", "payment_method")
		if err != nil || got == nil || *got != tc.want {
			t.Fatalf("unexpected forget response: %v %v", got, err)
		}
	}
}

func TestForgetSlotInvalidScopeNeverSent(t *testing.T) {
	c := newHandoffTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, scope := range [][3]string{{"", "s", "a"}, {" u", "s", "a"}, {"\xff", "s", "a"}, {"u", "..", "a"}, {"u", ".", "a"}, {"u", "s/x", "a"}, {"u", "s", ""}, {"u", "s", "a?user_id=x"}, {"u", "s", "a/b"}} {
		if got, err := c.ForgetSlot(context.Background(), scope[0], scope[1], scope[2]); got != nil || !IsUnavailable(err) {
			t.Fatalf("accepted invalid scope %q", scope)
		}
	}
}

func TestForgetSlotFailuresNeverReplay(t *testing.T) {
	valid := `{"erased":2,"receipt_sha256":null}`
	for _, tc := range []struct {
		name string
		code int
		body string
		want error
	}{
		{"retryable", 503, "private", ErrUnavailable},
		{"redirect", 307, valid, ErrUnavailable},
		{"redirect-get", 302, valid, ErrUnavailable},
		{"unsupported", 404, "private", ErrNotFound},
		{"auth", 401, "private", ErrUnauthorized},
		{"accepted", 202, valid, ErrUnavailable},
		{"missing", 200, `{"erased":2}`, ErrUnavailable},
		{"missing-number", 200, `{"receipt_sha256":null,"private":"x"}`, ErrUnavailable},
		{"negative", 200, `{"erased":-1,"receipt_sha256":null}`, ErrUnavailable},
		{"null", 200, `{"erased":null,"receipt_sha256":null}`, ErrUnavailable},
		{"fraction", 200, `{"erased":2.5,"receipt_sha256":null}`, ErrUnavailable},
		{"string", 200, `{"erased":"2","receipt_sha256":null}`, ErrUnavailable},
		{"duplicate", 200, `{"erased":2,"erased":0,"receipt_sha256":null}`, ErrUnavailable},
		{"extra", 200, `{"erased":2,"receipt_sha256":null,"value":"private"}`, ErrUnavailable},
		{"case", 200, `{"Erased":2,"receipt_sha256":null}`, ErrUnavailable},
		{"uppercase", 200, `{"erased":2,"receipt_sha256":"` + strings.Repeat("A", 64) + `"}`, ErrUnavailable},
		{"short", 200, `{"erased":2,"receipt_sha256":"private"}`, ErrUnavailable},
		{"trailing", 200, valid + "{}", ErrUnavailable},
		{"oversize", 200, valid + strings.Repeat(" ", 1024), ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/private")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			})
			got, err := c.ForgetSlot(context.Background(), "shop", "partner:private", "payment_method")
			if got != nil || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") || calls.Load() != 1 {
				t.Fatalf("result %v error %v requests %d", got, err, calls.Load())
			}
		})
	}
}

func TestForgetSlotLive(t *testing.T) {
	key := rand.Text()
	start := memorustest.Starter(t, key)
	launch := func(stage string) (*Client, func()) {
		t.Helper()
		base, stop := start(stage, "")
		c, err := New(Config{BaseURL: base, APIKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return c, stop
	}
	c, stop := launch("initial")
	ctx := context.Background()
	shop, other, subject := uuid.NewString(), uuid.NewString(), "partner:"+uuid.NewString()
	const slot = "payment_method"
	now := time.Now().UTC()
	past := now.Add(-2 * time.Hour)
	write := func(user, value string, hours int) {
		t.Helper()
		since := now.Add(-time.Duration(hours) * time.Hour)
		_, err := c.AddWithOptions(ctx, user, fmt.Sprintf("Customer pays by %s", value), map[string]any{
			"subject_id": subject, "slot": slot, "slot_single": true, "slot_value": value,
		}, AddOptions{ValidFrom: &since})
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(user string, at *time.Time, want string) {
		t.Helper()
		view, err := c.GetScopedObject(ctx, user, subject, at)
		if err != nil || view == nil || len(view.Conflicts) != 0 {
			t.Fatalf("invalid scoped response: %v", err)
		}
		group := view.Slot(slot)
		if want == "" {
			if group != nil {
				t.Fatal("forgotten fact reappeared")
			}
		} else if group == nil || group.Current == nil || group.Current.SlotValue != want {
			t.Fatalf("expected %s", want)
		}
	}
	write(shop, "cash", 3)
	write(shop, "transfer", 1)
	write(other, "voucher", 3)
	check(shop, &past, "cash")
	check(shop, nil, "transfer")
	result, err := c.ForgetSlot(ctx, shop, subject, slot)
	if err != nil || result == nil || result.Erased != 2 || !handoffRevision.MatchString(result.ReceiptSHA256) {
		t.Fatalf("expected two-version receipt: %v", err)
	}
	verify := func() {
		t.Helper()
		check(shop, &past, "")
		check(shop, nil, "")
		check(other, nil, "voucher")
	}
	verify()
	stop()
	c, stop = launch("restart")
	defer stop()
	verify()
	result, err = c.ForgetSlot(ctx, shop, subject, slot)
	if err != nil || result == nil || *result != (ForgetResult{}) {
		t.Fatalf("expected empty repeat: %v", err)
	}
}
