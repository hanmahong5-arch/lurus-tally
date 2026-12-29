package memorusclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/httpx"
)

// ErrWriteUnknown means that a write may already have committed. Reconcile
// in the original scope before considering another attempt.
var ErrWriteUnknown = fmt.Errorf("%w: unknown write outcome", ErrUnavailable)

// WriteRejected indicates HTTP 429. RetryAfter is zero if no usable
// delta-seconds value was received. The client does not retry.
type WriteRejected struct {
	RetryAfter time.Duration
}

func (*WriteRejected) Error() string { return "memorus write rejected: HTTP 429" }
func (*WriteRejected) Unwrap() error { return ErrUnavailable }

func retryDelay(header http.Header) time.Duration {
	values := header.Values("Retry-After")
	if len(values) != 1 {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(values[0]), 10, 32)
	if err != nil {
		return 0
	}
	return time.Duration(n) * time.Second
}

// Add preserves the legacy 2xx acknowledgement and local echo (no receipt ID).
func (c *Client) Add(ctx context.Context, userID, content string, meta map[string]any) (*Memory, error) {
	return c.add(ctx, userID, content, meta, "", "")
}

// AddLog appends a log entry. Only HTTP 201 with a valid receipt ID succeeds.
func (c *Client) AddLog(ctx context.Context, userID, content string, meta map[string]any) (*Memory, error) {
	return c.add(ctx, userID, content, meta, "log", "")
}

// AddLogOnce submits a caller-owned event key exactly once per invocation.
// Persist the key with the original event before calling this method.
func (c *Client) AddLogOnce(ctx context.Context, userID, content string, meta map[string]any, key string) (*Memory, error) {
	id, err := uuid.Parse(key)
	if err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 || id.String() != key {
		return nil, fmt.Errorf("%w: invalid idempotency key", ErrUnavailable)
	}
	return c.add(ctx, userID, content, meta, "log_once", key)
}

func (c *Client) add(ctx context.Context, userID, content string, meta map[string]any, mode, key string) (*Memory, error) {
	if mode != "" && (!utf8.ValidString(userID) || strings.TrimSpace(userID) != userID || userID == "" ||
		!utf8.ValidString(content) || strings.TrimSpace(content) == "") {
		return nil, fmt.Errorf("%w: invalid log scope or content", ErrUnavailable)
	}
	body := map[string]any{"content": content, "user_id": userID}
	if mode != "" {
		body["mode"] = mode
	}
	if len(meta) > 0 {
		body["metadata"] = meta
	}
	return postMemory(c, ctx, body, key, func(resp *http.Response) (*Memory, error) {
		return readMemoryAck(resp, userID, content, meta, mode)
	})
}

// Both fact writes and log appends use the same bounded, single-attempt
// transport. Hold the slot until the response has been consumed.
func postMemory[T any](c *Client, ctx context.Context, body map[string]any, key string, read func(*http.Response) (*T, error)) (*T, error) {
	if c.slots != nil {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("memorusclient: marshal add request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.baseURL, "/")+"/memories", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: create request", ErrUnavailable)
	}
	// A rewindable request with Idempotency-Key could be replayed by net/http.
	req.GetBody = nil
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.apiKey)
	resp, err := c.writes.Do(req)
	if err != nil {
		if errors.Is(err, httpx.ErrCircuitOpen) {
			return nil, ErrUnavailable
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrWriteUnknown, ctx.Err())
		}
		return nil, ErrWriteUnknown
	}
	defer resp.Body.Close()
	if key != "" && resp.StatusCode == http.StatusConflict {
		return nil, classifyWriteConflict(resp.Body)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			return nil, &WriteRejected{RetryAfter: retryDelay(resp.Header)}
		case resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 || resp.StatusCode < 400:
			return nil, fmt.Errorf("%w: HTTP %d", ErrWriteUnknown, resp.StatusCode)
		default:
			return nil, classifyStatus(resp.StatusCode)
		}
	}
	return read(resp)
}

func readMemoryAck(resp *http.Response, userID, content string, meta map[string]any, mode string) (*Memory, error) {
	result := &Memory{UserID: userID, Content: content, Metadata: meta, CreatedAt: time.Now().UTC()}
	if mode == "" {
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			return nil, ErrWriteUnknown
		}
		return result, nil
	}
	const maxReceipt = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReceipt+1))
	if err != nil || len(raw) > maxReceipt || resp.StatusCode != http.StatusCreated || !utf8.Valid(raw) {
		return nil, ErrWriteUnknown
	}
	fields, err := objectFields(raw, 8)
	if err != nil || json.Unmarshal(fields["id"], &result.ID) != nil || !validHandoffIDs([]string{result.ID}) {
		return nil, ErrWriteUnknown
	}
	for key := range fields {
		switch key {
		case "id", "event", "user_id", "content":
		case "created_at":
			var stored time.Time
			if json.Unmarshal(fields[key], &stored) != nil || stored.IsZero() {
				return nil, ErrWriteUnknown
			}
			result.CreatedAt = stored
		default:
			// A plain append cannot supersede or revise prior evidence.
			return nil, ErrWriteUnknown
		}
	}
	for key, want := range map[string]string{"event": "ADD", "user_id": userID, "content": content} {
		if value, ok := fields[key]; ok {
			var got string
			if json.Unmarshal(value, &got) != nil || got != want {
				return nil, ErrWriteUnknown
			}
		}
	}
	return result, nil
}

// ErrWriteConflict indicates a permanent key conflict. Do not change the
// payload, issue another key for the same event, or fall back to AddLog.
var ErrWriteConflict = fmt.Errorf("%w: log key conflict", ErrUnavailable)

// HistoryPending identifies a committed row awaiting history reconciliation.
// The receipt ID must stay out of logs and error strings.
type HistoryPending struct {
	StoredID string
}

func (*HistoryPending) Error() string { return "memorus history pending" }
func (*HistoryPending) Unwrap() error { return ErrWriteUnknown }

func classifyWriteConflict(body io.Reader) error {
	const limit = 8192
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || len(raw) > limit || !utf8.Valid(raw) {
		return ErrWriteUnknown
	}
	envelope, err := objectFields(raw, 1)
	if err != nil {
		return ErrWriteUnknown
	}
	fields, err := objectFields(envelope["error"], 3)
	var code int
	var message string
	if err != nil || json.Unmarshal(fields["code"], &code) != nil || code != http.StatusConflict ||
		json.Unmarshal(fields["message"], &message) != nil || strings.TrimSpace(message) == "" {
		return ErrWriteUnknown
	}
	if len(fields) == 2 {
		return ErrWriteConflict
	}
	var storedID string
	if json.Unmarshal(fields["stored_id"], &storedID) != nil || !validHandoffIDs([]string{storedID}) {
		return ErrWriteUnknown
	}
	return &HistoryPending{StoredID: storedID}
}
