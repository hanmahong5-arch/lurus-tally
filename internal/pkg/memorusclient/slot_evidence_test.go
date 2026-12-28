package memorusclient

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

const slotSupported = `{"status":"supported","value":"cash","evidence_id":"` + proofOne + `"}`

func TestSlotEvidenceWire(t *testing.T) {
	for _, status := range []string{"supported", "missing", "ended", "not_yet", "conflict", "multiple", "incomplete", "unstructured"} {
		body := `{"status":"` + status + `"}`
		want := SlotProof{Status: status}
		if status == "supported" {
			body = slotSupported
			want.Value, want.EvidenceID = "cash", proofOne
		}
		c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/objects/partner:abc/slots/payment_method?user_id=a%2Bb%26user_id%3Dx" || r.Header.Get("X-API-Key") != "test-key" {
				t.Error("unexpected slot request")
			}
			_, _ = io.WriteString(w, body)
		})
		got, err := c.SlotEvidence(context.Background(), "a+b&user_id=x", "partner:abc", "payment_method")
		if err != nil || got == nil || *got != want {
			t.Fatalf("%s: got %v, error %v", status, got, err)
		}
	}
}

func TestSlotEvidenceInvalidScope(t *testing.T) {
	c := newHandoffTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, s := range [][3]string{{"", "s", "a"}, {" u", "s", "a"}, {"\xff", "s", "a"}, {"u", "..", "a"}, {"u", ".", "a"}, {"u", "s/x", "a"}, {"u", "s", ""}, {"u", "s", "a?user_id=x"}, {"u", "s", "a/b"}} {
		if got, err := c.SlotEvidence(context.Background(), s[0], s[1], s[2]); got != nil || err != ErrUnavailable {
			t.Fatalf("accepted invalid scope %q", s)
		}
	}
}

func TestSlotEvidenceFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		want error
	}{
		{"auth", 401, "private", ErrUnauthorized},
		{"old-server", 404, `{"status":"missing"}`, ErrUnsupported},
		{"failure", 503, "private", ErrUnavailable},
		{"redirect", 307, slotSupported, ErrUnavailable},
		{"accepted", 202, slotSupported, ErrUnavailable},
		{"unknown", 200, `{"status":"private"}`, ErrUnavailable},
		{"duplicate", 200, `{"status":"supported","st\u0061tus":"missing"}`, ErrUnavailable},
		{"case", 200, `{"Status":"missing"}`, ErrUnavailable},
		{"extra", 200, strings.TrimSuffix(slotSupported, "}") + `,"extra":null}`, ErrUnavailable},
		{"leaked-value", 200, `{"status":"conflict","value":"private"}`, ErrUnavailable},
		{"leaked-id", 200, `{"status":"missing","evidence_id":null}`, ErrUnavailable},
		{"absent-id", 200, `{"status":"supported","value":"private"}`, ErrUnavailable},
		{"bad-id", 200, strings.ReplaceAll(slotSupported, proofOne, "private"), ErrUnavailable},
		{"nil-id", 200, strings.ReplaceAll(slotSupported, proofOne, uuid.Nil.String()), ErrUnavailable},
		{"noncanonical", 200, strings.ReplaceAll(slotSupported, proofOne, strings.ToUpper(proofOne)), ErrUnavailable},
		{"null", 200, strings.ReplaceAll(slotSupported, `"cash"`, "null"), ErrUnavailable},
		{"number", 200, strings.ReplaceAll(slotSupported, `"cash"`, "42"), ErrUnavailable},
		{"blank", 200, strings.ReplaceAll(slotSupported, "cash", " "), ErrUnavailable},
		{"utf8", 200, strings.ReplaceAll(slotSupported, "cash", "\xff"), ErrUnavailable},
		{"trailing", 200, slotSupported + "{}", ErrUnavailable},
		{"oversize", 200, slotSupported + strings.Repeat(" ", maxSlotProofBytes), ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.Header().Set("Location", "/private")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			})
			got, err := c.SlotEvidence(context.Background(), "private", "partner:private", "payment_method")
			if got != nil || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") || (tc.code == http.StatusTemporaryRedirect && count.Load() != 1) {
				t.Fatalf("got %v, error %v, calls %d", got, err, count.Load())
			}
		})
	}
}

func TestSlotEvidenceLive(t *testing.T) {
	key := rand.Text()
	base, stop := memorustest.Starter(t, key)("proof", "")
	defer stop()
	c, err := New(Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	shop, other, subject := uuid.NewString(), uuid.NewString(), "partner:"+uuid.NewString()
	const slot = "payment_method"
	write := func(user, value string) SlotProof {
		t.Helper()
		result, err := c.AddWithOptions(ctx, user, "Customer pays by "+value, map[string]any{
			"subject_id": subject, "slot": slot, "slot_single": true, "slot_value": value,
		}, AddOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return SlotProof{Status: "supported", Value: value, EvidenceID: result.ID}
	}
	check := func(user string, want SlotProof) {
		t.Helper()
		got, err := c.SlotEvidence(ctx, user, subject, slot)
		if err != nil || got == nil || *got != want {
			t.Fatalf("want %v, got %v, error %v", want, got, err)
		}
	}
	missing := SlotProof{Status: "missing"}
	first := write(shop, "cash")
	check(other, missing)
	second := write(other, "voucher")
	check(shop, first)
	for _, scope := range []struct{ shop, subject, slot string }{{other, subject, slot}, {shop, "partner:" + uuid.NewString(), slot}, {shop, subject, "contact"}} {
		got, err := c.SlotSource(ctx, scope.shop, scope.subject, scope.slot, first.EvidenceID)
		if err != nil || got == nil || *got != (SlotProof{Status: "changed"}) {
			t.Fatal("source escaped scope or unavailable", err)
		}
	}
	check(other, second)
	result, err := c.ForgetSlot(ctx, shop, subject, slot)
	if err != nil || result == nil || result.Erased != 1 {
		t.Fatalf("expected one erasure: %v", err)
	}
	check(shop, missing)
	check(other, second)
}

func TestSourceWire(t *testing.T) {
	const good = `{"status":"matched","value":"30天","content":"月结30天📆","effective_from":"2026-05-01T00:00:00Z","evidence_id":"` + proofOne + `"}`
	for _, raw := range []string{good, slotSupported, `{"status":"changed","content":"private"}`, strings.Replace(good, proofOne, uuid.NewString(), 1), strings.Replace(good, "2026", "x", 1), strings.Replace(good, "月结30天📆", " ", 1), good + "{}", strings.Replace(good, "{", `{"value":"private",`, 1)} {
		c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RequestURI() != "/api/v1/objects/partner:abc/slots/payment_method/source?expected_evidence_id="+proofOne+"&user_id=a%2Bb" || r.Header.Get("X-API-Key") != "test-key" {
				t.Error("unexpected source request")
			}
			_, _ = io.WriteString(w, raw)
		})
		got, err := c.SlotSource(context.Background(), "a+b", "partner:abc", "payment_method", proofOne)
		if raw == good {
			if err != nil || got == nil || got.Content != "月结30天📆" {
				t.Fatal("valid source rejected", err)
			}
		} else if got != nil || err != ErrUnavailable {
			t.Fatal("accepted invalid source")
		}
	}
}
