package memorusclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const proofOne = "8f719445-49d8-4668-b20f-7cf45f13f48f"
const proofTwo = "ebcd319f-1b6b-4f3f-a57a-2d6aef4b8c0a"

func newHandoffTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c, err := New(Config{BaseURL: server.URL + "/api/v1/", APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHandoffWireContract(t *testing.T) {
	revision := strings.Repeat("ab", 32)
	ids := []string{proofTwo, proofOne}
	var calls atomic.Int32
	c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.RequestURI() != "/api/v1/objects/partner:abc/handoff" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-API-Key") != "test-key" {
			t.Error("wrong handoff endpoint or headers")
		}
		raw, _ := io.ReadAll(r.Body)
		expected := map[string]any{"route": "payment_method", "user_id": "shop"}
		switch calls.Add(1) {
		case 1:
			expected["action"], expected["recipient"], expected["evidence_ids"] = "issue", "forge", ids
			fmt.Fprintf(w, `{"status":"issued","revision":"%s"}`, revision)
		case 2:
			expected["action"], expected["revision"] = "verify", revision
			fmt.Fprintf(w, `{"status":"supported","value":"monthly","evidence_ids":["%s","%s"]}`, ids[0], ids[1])
		default:
			t.Error("unexpected retry")
		}
		want, _ := json.Marshal(expected)
		if string(raw) != string(want) {
			t.Errorf("body %s want %s", raw, want)
		}
	})
	ctx := context.Background()
	got, err := c.IssueHandoff(ctx, "shop", "partner:abc", "payment_method", "forge", ids)
	if err != nil || got != revision {
		t.Fatalf("issue %q %v", got, err)
	}
	result, err := c.VerifyHandoff(ctx, "shop", "partner:abc", "payment_method", got)
	if err != nil || !reflect.DeepEqual(result, &VerifiedHandoff{"monthly", ids}) {
		t.Fatalf("verify %v %v", result, err)
	}
}

func TestClaimHandoffWireContract(t *testing.T) {
	var calls atomic.Int32
	c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.RequestURI() != "/api/v1/objects/partner:abc/inbox" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-API-Key") != "test-key" {
			t.Error("wrong claim endpoint or headers")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != `{"action":"claim","issuer":"forge","route":"payment_method","user_id":"shop"}` {
			t.Error("unexpected claim fields")
		}
		fmt.Fprintf(w, `{"status":"supported","value":"monthly","evidence_ids":["%s"]}`, proofOne)
	})
	got, err := c.ClaimHandoff(context.Background(), "shop", "partner:abc", "payment_method", "forge")
	if err != nil || !reflect.DeepEqual(got, &VerifiedHandoff{"monthly", []string{proofOne}}) || calls.Load() != 1 {
		t.Fatal("expected a single verified claim")
	}
}

func TestHandoffResponseFailure(t *testing.T) {
	revision := strings.Repeat("a", 64)
	good := `{"status":"supported","value":"private","evidence_ids":["` + proofOne + `"]}`
	issued := `{"status":"issued","revision":"` + revision + `"}`
	for _, tc := range []struct {
		name string
		code int
		body string
		want error
	}{
		{"stale", 200, `{"status":"stale"}`, ErrStaleHandoff},
		{"invalid-stale", 200, `{"status":"stale","value":"private"}`, ErrUnavailable},
		{"extra", 200, good + `{}`, ErrUnavailable},
		{"null", 200, "null", ErrUnavailable},
		{"duplicate-status", 200, `{"status":"stale","status":"supported","value":"private","evidence_ids":["` + proofOne + `"]}`, ErrUnavailable},
		{"duplicate-escaped", 200, `{"status":"stale","\u0073tatus":"stale"}`, ErrUnavailable},
		{"case", 200, strings.Replace(good, "status", "Status", 1), ErrUnavailable},
		{"duplicate-id", 200, strings.Replace(good, proofOne, proofOne+`","`+proofOne, 1), ErrUnavailable},
		{"invalid-id", 200, strings.Replace(good, proofOne, "invalid", 1), ErrUnavailable},
		{"nil-id", 200, strings.Replace(good, proofOne, "00000000-0000-0000-0000-000000000000", 1), ErrUnavailable},
		{"null-id", 200, strings.Replace(good, `["`+proofOne+`"]`, "null", 1), ErrUnavailable},
		{"empty-value", 200, strings.Replace(good, "private", " ", 1), ErrUnavailable},
		{"extra-field", 200, strings.Replace(issued, "{", `{"value":"private",`, 1), ErrUnavailable},
		{"invalid-hex", 200, strings.Replace(issued, revision, strings.ToUpper(revision), 1), ErrUnavailable},
		{"oversize", 200, good + strings.Repeat(" ", maxHandoffResponse), ErrUnavailable},
		{"malformed-utf8", 200, strings.Replace(good, "private", "\xff", 1), ErrUnavailable},
		{"auth", 401, "private", ErrUnauthorized},
		{"missing", 404, "private", ErrNotFound},
		{"retryable", 503, "private", ErrUnavailable},
		{"created", 201, issued, ErrUnavailable},
		{"redirect", 307, good, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := newHandoffTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.code == 307 {
					w.Header().Set("Location", "/redirect")
				}
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			})
			ctx := context.Background()
			got, err := c.IssueHandoff(ctx, "shop", "partner:abc", "payment_method", "forge", []string{proofOne})
			if got != "" || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatalf("issue %q %v", got, err)
			}
			verified, err := c.VerifyHandoff(ctx, "shop", "partner:abc", "payment_method", revision)
			if verified != nil || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatalf("verify %v %v", verified, err)
			}
			claimed, err := c.ClaimHandoff(ctx, "shop", "partner:abc", "payment_method", "forge")
			if claimed != nil || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatal("claim did not fail closed")
			}
			if calls.Load() != 3 {
				t.Fatal("unexpected retries or redirects")
			}
		})
	}
}

func TestHandoffInvalidRequestNeverSent(t *testing.T) {
	c := newHandoffTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	ctx := context.Background()
	for _, label := range []string{"", " ", "unbound", " forge", "x\ny", strings.Repeat("x", 65)} {
		if got, err := c.ClaimHandoff(ctx, "shop", "partner:abc", "city", label); got != nil || !IsUnavailable(err) {
			t.Error("invalid issuer accepted")
		}
		if _, err := c.IssueHandoff(ctx, "shop", "partner:abc", "city", label, []string{proofOne}); !IsUnavailable(err) {
			t.Error(label)
		}
	}
	for _, ids := range [][]string{nil, {}, {"bad"}, {proofOne, proofOne}, {proofOne, proofTwo, proofOne, proofTwo, proofOne}} {
		if _, err := c.IssueHandoff(ctx, "shop", "partner:abc", "city", "forge", ids); !IsUnavailable(err) {
			t.Error(ids)
		}
	}
	rev := strings.Repeat("a", 64)
	for _, args := range [][4]string{{" ", "a", "city", rev}, {"u", "..", "city", rev}, {"u", "a/b", "city", rev}, {"u", "a", "a,b", rev}, {"u", "a", "city", "abc"}, {"u", "a", "city", strings.ToUpper(rev)}} {
		if got, err := c.VerifyHandoff(ctx, args[0], args[1], args[2], args[3]); got != nil || !IsUnavailable(err) {
			t.Error(args)
		}
	}
}
