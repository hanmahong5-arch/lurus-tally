package memorusclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// ForgetResult describes an online erasure. ReceiptSHA256 is empty when no
// versions matched or persistent history was disabled.
type ForgetResult struct {
	Erased        int
	ReceiptSHA256 string
}

// ForgetSlot removes all versions of one attribute. On transport or protocol
// failure the outcome is unknown. Never retry automatically: a later request
// could erase facts written after the original request.
func (c *Client) ForgetSlot(ctx context.Context, userID, subjectID, slot string) (*ForgetResult, error) {
	fields, err := c.postSlot(ctx, userID, subjectID, slot, "forget", map[string]string{"user_id": userID, "confirm": "all_versions"})
	if err != nil {
		return nil, err
	}
	if len(fields) != 2 {
		return nil, ErrUnavailable
	}
	var result ForgetResult
	if string(fields["erased"]) == "null" || json.Unmarshal(fields["erased"], &result.Erased) != nil || result.Erased < 0 {
		return nil, ErrUnavailable
	}
	digest := fields["receipt_sha256"]
	if string(digest) != "null" && (json.Unmarshal(digest, &result.ReceiptSHA256) != nil || !handoffRevision.MatchString(result.ReceiptSHA256)) {
		return nil, ErrUnavailable
	}
	return &result, nil
}

// Mutations must never follow redirects or retry a request with unknown outcome.
func (c *Client) postSlot(ctx context.Context, userID, subjectID, slot, action string, payload map[string]string) (map[string]json.RawMessage, error) {
	if !utf8.ValidString(userID) || userID == "" || strings.TrimSpace(userID) != userID ||
		subjectID == "." || subjectID == ".." || !handoffSubject.MatchString(subjectID) || !handoffRoute.MatchString(slot) {
		return nil, ErrUnavailable
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrUnavailable
	}
	endpoint := strings.TrimRight(c.baseURL, "/") + "/objects/" + subjectID + "/slots/" + slot + "/" + action
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.apiKey)
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if err := classifyStatus(resp.StatusCode); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}
	const maxReceipt = 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReceipt+1))
	if err != nil || len(raw) > maxReceipt || !utf8.Valid(raw) {
		return nil, ErrUnavailable
	}
	return objectFields(raw, 2)
}
