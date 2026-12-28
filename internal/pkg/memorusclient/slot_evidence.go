package memorusclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// SlotProof includes a value and its source only for status "supported".
type SlotProof struct {
	Status     string
	Value      string
	EvidenceID string
}

const maxSlotProofBytes = 64 << 10

// SlotEvidence asks Memorus for the current decision for one shop's slot.
// An absent slot yields status "missing". A missing route yields ErrUnsupported.
func (c *Client) SlotEvidence(ctx context.Context, shop, subject, slot string) (*SlotProof, error) {
	if !utf8.ValidString(shop) || shop == "" || strings.TrimSpace(shop) != shop ||
		subject == "." || subject == ".." || !handoffSubject.MatchString(subject) || !handoffRoute.MatchString(slot) {
		return nil, ErrUnavailable
	}
	endpoint := strings.TrimRight(c.baseURL, "/") + "/objects/" + subject + "/slots/" + slot + "?user_id=" + url.QueryEscape(shop)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("X-API-Key", c.apiKey)
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrUnsupported
	}
	if err := classifyStatus(resp.StatusCode); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSlotProofBytes+1))
	if err != nil || len(raw) > maxSlotProofBytes || !utf8.Valid(raw) {
		return nil, ErrUnavailable
	}
	fields, err := objectFields(raw, 3)
	var proof SlotProof
	if err != nil || json.Unmarshal(fields["status"], &proof.Status) != nil {
		return nil, ErrUnavailable
	}
	switch proof.Status {
	case "supported":
		if len(fields) != 3 || json.Unmarshal(fields["value"], &proof.Value) != nil || strings.TrimSpace(proof.Value) == "" ||
			json.Unmarshal(fields["evidence_id"], &proof.EvidenceID) != nil || !validHandoffIDs([]string{proof.EvidenceID}) {
			return nil, ErrUnavailable
		}
	case "missing", "ended", "not_yet", "conflict", "multiple", "incomplete", "unstructured":
		if len(fields) != 1 {
			return nil, ErrUnavailable
		}
	default:
		return nil, ErrUnavailable
	}
	return &proof, nil
}
