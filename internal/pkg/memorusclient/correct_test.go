package memorusclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestCorrectSlotWire(t *testing.T) {
	id := uuid.NewString()
	patch := Correction{proofOne, "月结30天", "月结60天"}
	success := `{"status":"applied","evidence_id":"` + id + `"}`
	changed := `{"status":"changed"}`
	for _, tc := range []struct {
		code int
		body string
		want CorrectionResult
	}{
		{200, success, CorrectionResult{"applied", id}},
		{200, changed, CorrectionResult{"changed", ""}},
		{200, strings.Replace(success, id, proofOne, 1), CorrectionResult{}},
		{200, strings.Replace(success, id, uuid.Nil.String(), 1), CorrectionResult{}},
		{200, `{"status":"changed","value":"private"}`, CorrectionResult{}},
		{200, `{"status":"applied"}`, CorrectionResult{}},
		{200, `{"status":"changed","status":"changed"}`, CorrectionResult{}},
		{200, success + "{}", CorrectionResult{}},
		{200, success + strings.Repeat(" ", 1024), CorrectionResult{}},
		{307, success, CorrectionResult{}},
		{503, success, CorrectionResult{}},
	} {
		var calls atomic.Int32
		c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			var body map[string]string
			if r.Method != "POST" || r.URL.RequestURI() != "/api/v1/objects/partner:abc/slots/payment_method/correct" || r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("Content-Type") != "application/json" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 5 || body["source"] != "tally-ai" || body["user_id"] != "shop" || body["expected_evidence_id"] != proofOne || body["expected_value"] != patch.ExpectedValue || body["value"] != patch.Value {
				t.Error("incorrect correction request")
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(tc.code)
			_, _ = io.WriteString(w, tc.body)
		})
		got, err := c.CorrectSlot(context.Background(), "shop", "partner:abc", "payment_method", patch)
		if calls.Load() != 1 {
			t.Fatal("correction replayed")
		}
		if tc.want.Status == "" {
			if err == nil || got != nil || strings.Contains(err.Error(), "private") {
				t.Error("accepted invalid correction result")
			}
		} else if err != nil || got == nil || *got != tc.want {
			t.Fatal("incorrect correction receipt", err)
		}
	}
}

func TestCorrectSlotValueLimits(t *testing.T) {
	c := newHandoffTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid correction reached server") })
	for _, bad := range []string{"", "a ", " a", "x\ny", "x\x7f", "\xff", "\ufffd", strings.Repeat("💬", 201), "same"} {
		for _, patch := range []Correction{{proofOne, bad, "same"}, {proofOne, "same", bad}} {
			if got, err := c.CorrectSlot(context.Background(), "shop", "partner:abc", "payment_method", patch); err == nil || got != nil {
				t.Error("invalid correction accepted")
			}
		}
	}
	if !(Correction{proofOne, "a", strings.Repeat("💬", 200)}).Valid() {
		t.Error("must count Unicode scalars, not bytes")
	}
}
