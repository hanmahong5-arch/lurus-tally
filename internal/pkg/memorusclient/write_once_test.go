package memorusclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

const onceKey = "f64ad309-5321-47a9-863a-53cc82f7de55"
const onceID = "330b3159-ae52-8524-a0d4-dd2f57fa7425"

func TestAddLogOnceUsesOnlyExplicitModeAndKey(t *testing.T) {
	var sent atomic.Int32
	c := writer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.Method != "POST" || r.URL.Path != "/api/v1/memories" || r.URL.RawQuery != "" || r.Header.Get("X-API-Key") != "k" || body["user_id"] != "shop" || body["content"] != "record" {
			t.Error("invalid request")
		}
		keys := r.Header.Values("Idempotency-Key")
		switch sent.Add(1) {
		case 1, 2:
			if len(keys) != 1 || keys[0] != onceKey || body["mode"] != "log_once" || len(body) != 4 {
				t.Error("invalid log_once request")
			}
		case 3:
			if len(keys) != 0 || body["mode"] != "log" {
				t.Error("unexpected key on log")
			}
		case 4:
			if len(keys) != 0 || body["mode"] != nil {
				t.Error("unexpected key on add")
			}
		default:
			t.Error("unexpected request")
		}
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"`+onceID+`","content":"record","event":"ADD"}`)
	})
	ctx := context.Background()
	for _, key := range []string{"", strings.ToUpper(onceKey), " " + onceKey, onceKey + "\n", onceID, strings.Replace(onceKey, "-86", "-06", 1)} {
		if _, err := c.AddLogOnce(ctx, "shop", "record", nil, key); err == nil || errors.Is(err, ErrWriteUnknown) || strings.Contains(err.Error(), onceKey) {
			t.Fatal("invalid key not locally refused")
		}
	}
	if _, err := c.AddLogOnce(ctx, " shop", "record", nil, onceKey); err == nil || sent.Load() != 0 {
		t.Fatal("invalid scope submitted")
	}
	for range 2 {
		item, err := c.AddLogOnce(ctx, "shop", "record", map[string]any{"a": 1}, onceKey)
		if err != nil || item.ID != onceID || item.UserID != "shop" {
			t.Fatal("invalid receipt")
		}
	}
	if _, err := c.AddLog(ctx, "shop", "record", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Add(ctx, "shop", "record", nil); err != nil {
		t.Fatal(err)
	}
	if sent.Load() != 4 {
		t.Fatal("unexpected write count")
	}
}

func TestAddLogOnceConflictAndNoFallback(t *testing.T) {
	const base = `{"error":{"code":409,"message":"private"`
	for n, tc := range []struct {
		status            int
		body              string
		conflict, pending bool
	}{
		{409, base + "}}", true, false},
		{409, base + `,"stored_id":"` + onceID + `"}}`, false, true},
		{409, base + `,"stored_id":null}}`, false, false},
		{409, base + `,"stored_id":"bad"}}`, false, false},
		{409, base + `,"stored_id":"` + onceID + `","stored_id":"` + onceID + `"}}`, false, false},
		{409, base + `,"Stored_ID":"` + onceID + `"}}`, false, false},
		{409, base + "}}{}", false, false},
		{409, base + "}}" + strings.Repeat(" ", 8192), false, false},
		{409, `{"error":{"code":404,"message":"private"}}`, false, false},
		{409, "", false, false},
		{307, "private", false, false},
		{503, "private", false, false},
		{201, `{"id":"` + onceID + `","user_id":"other"}`, false, false},
	} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			var sent atomic.Int32
			c := writer(t, func(w http.ResponseWriter, r *http.Request) {
				sent.Add(1)
				if tc.status == 307 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			item, err := c.AddLogOnce(context.Background(), "shop", "record", nil, onceKey)
			var pending *HistoryPending
			if item != nil || !IsUnavailable(err) || errors.Is(err, ErrWriteConflict) != tc.conflict || errors.Is(err, ErrWriteUnknown) == tc.conflict || errors.As(err, &pending) != tc.pending || sent.Load() != 1 {
				t.Fatal("wrong outcome or replay")
			}
			if pending != nil && pending.StoredID != onceID {
				t.Fatal("wrong pending receipt")
			}
			for _, secret := range []string{onceID, onceKey, "private"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("sensitive error")
				}
			}
		})
	}
}
