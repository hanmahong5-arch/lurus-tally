package memorusclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ErrStaleHandoff means the evidence is no longer usable in this scope.
// Discard any prior answer. Never fall back to a cached value or search.
var ErrStaleHandoff = errors.New("memorus: stale handoff")

// VerifiedHandoff is current for this read only. Reverify before subsequent use.
type VerifiedHandoff struct {
	Value       string
	EvidenceIDs []string
}

const maxHandoffResponse = 64 << 10

var (
	handoffSubject  = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,128}$")
	handoffRoute    = regexp.MustCompile("^[A-Za-z0-9_]{1,64}$")
	handoffRevision = regexp.MustCompile("^[0-9a-f]{64}$")
)

func validHandoffIDs(ids []string) bool {
	if len(ids) < 1 || len(ids) > 4 {
		return false
	}
	for i, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || id.String() != raw {
			return false
		}
		for _, prev := range ids[:i] {
			if prev == raw {
				return false
			}
		}
	}
	return true
}

func validHandoffLabel(label string) bool {
	return utf8.ValidString(label) && label != "" && label != "unbound" &&
		strings.TrimSpace(label) == label && utf8.RuneCountInString(label) <= 64 &&
		strings.IndexFunc(label, unicode.IsControl) < 0
}

// IssueHandoff targets an authenticated recipient label using a current proof.
func (c *Client) IssueHandoff(ctx context.Context, userID, subject, route, recipient string, ids []string) (string, error) {
	if !validHandoffIDs(ids) || !validHandoffLabel(recipient) {
		return "", ErrUnavailable
	}
	fields, err := c.handoff(ctx, userID, subject, route, "handoff", map[string]any{"action": "issue", "recipient": recipient, "evidence_ids": ids}, "issued")
	if err != nil {
		return "", err
	}
	var revision string
	if len(fields) != 2 || json.Unmarshal(fields["revision"], &revision) != nil || !handoffRevision.MatchString(revision) {
		return "", ErrUnavailable
	}
	return revision, nil
}

// VerifyHandoff uses the client's own authenticated identity, never a caller-supplied label.
func (c *Client) VerifyHandoff(ctx context.Context, userID, subject, route, revision string) (*VerifiedHandoff, error) {
	if !handoffRevision.MatchString(revision) {
		return nil, ErrUnavailable
	}
	return verifiedHandoff(c.handoff(ctx, userID, subject, route, "handoff", map[string]any{"action": "verify", "revision": revision}, "supported"))
}

// ClaimHandoff consumes a pending offer once. The recipient comes from the
// client's API key. A lost response requires a fresh offer, never a retry.
func (c *Client) ClaimHandoff(ctx context.Context, userID, subjectID, route, issuer string) (*VerifiedHandoff, error) {
	if !validHandoffLabel(issuer) {
		return nil, ErrUnavailable
	}
	return verifiedHandoff(c.handoff(ctx, userID, subjectID, route, "inbox", map[string]any{"action": "claim", "issuer": issuer}, "supported"))
}

func verifiedHandoff(fields map[string]json.RawMessage, err error) (*VerifiedHandoff, error) {
	if err != nil {
		return nil, err
	}
	var result VerifiedHandoff
	if len(fields) != 3 || json.Unmarshal(fields["value"], &result.Value) != nil || strings.TrimSpace(result.Value) == "" ||
		json.Unmarshal(fields["evidence_ids"], &result.EvidenceIDs) != nil || !validHandoffIDs(result.EvidenceIDs) {
		return nil, ErrUnavailable
	}
	return &result, nil
}

func (c *Client) handoff(ctx context.Context, userID, subject, route, endpoint string, input map[string]any, expected string) (map[string]json.RawMessage, error) {
	if !utf8.ValidString(userID) || strings.TrimSpace(userID) == "" || subject == "." || subject == ".." ||
		!handoffSubject.MatchString(subject) || !handoffRoute.MatchString(route) {
		return nil, ErrUnavailable
	}
	input["user_id"], input["route"] = userID, route
	body, err := json.Marshal(input)
	if err != nil {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.baseURL, "/")+"/objects/"+subject+"/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHandoffResponse+1))
	if err != nil || len(raw) > maxHandoffResponse || !utf8.Valid(raw) {
		return nil, ErrUnavailable
	}
	return decodeHandoff(raw, expected)
}

// Decode exact, case-sensitive field names. Ordinary struct decoding accepts
// duplicate or case-folded keys, which can change the meaning of a verdict.
func objectFields(raw []byte, limit int) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, ErrUnavailable
	}
	fields := make(map[string]json.RawMessage, 3)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] != nil || len(fields) >= limit {
			return nil, ErrUnavailable
		}
		var field json.RawMessage
		if d.Decode(&field) != nil {
			return nil, ErrUnavailable
		}
		fields[key] = field
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil, ErrUnavailable
	}
	return fields, nil
}

func decodeHandoff(raw []byte, expected string) (map[string]json.RawMessage, error) {
	fields, err := objectFields(raw, 3)
	if err != nil {
		return nil, err
	}
	var status string
	if json.Unmarshal(fields["status"], &status) != nil {
		return nil, ErrUnavailable
	}
	if status == "stale" && len(fields) == 1 {
		return nil, ErrStaleHandoff
	}
	if status != expected {
		return nil, ErrUnavailable
	}
	return fields, nil
}
