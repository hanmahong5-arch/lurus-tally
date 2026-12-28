package memorusclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Only a fresh matched source includes Content and EffectiveFrom.
type SlotProof struct {
	Status        string
	Value         string
	EvidenceID    string
	Content       string
	EffectiveFrom string
}

const maxSlotProofBytes = 64 << 10

// SlotEvidence asks Memorus for the current decision for one shop's slot.
// An absent slot yields status "missing". A missing route yields ErrUnsupported.
func (c *Client) SlotEvidence(ctx context.Context, shop, subject, slot string) (*SlotProof, error) {
	return c.readSlot(ctx, shop, subject, slot, "")
}

// SlotSource accepts only the current evidence ID, never an arbitrary memory lookup.
func (c *Client) SlotSource(ctx context.Context, shop, subject, slot, expected string) (*SlotProof, error) {
	if !validHandoffIDs([]string{expected}) {
		return nil, ErrUnavailable
	}
	return c.readSlot(ctx, shop, subject, slot, expected)
}

func (c *Client) readSlot(ctx context.Context, shop, subject, slot, expected string) (*SlotProof, error) {
	if !utf8.ValidString(shop) || shop == "" || strings.TrimSpace(shop) != shop ||
		subject == "." || subject == ".." || !handoffSubject.MatchString(subject) || !handoffRoute.MatchString(slot) {
		return nil, ErrUnavailable
	}
	endpoint := strings.TrimRight(c.baseURL, "/") + "/objects/" + subject + "/slots/" + slot
	query := url.Values{"user_id": {shop}}
	if expected != "" {
		endpoint += "/source"
		query.Set("expected_evidence_id", expected)
	}
	endpoint += "?" + query.Encode()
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
	if expected != "" {
		return decodeSource(raw, expected)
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

func decodeSource(raw []byte, expected string) (*SlotProof, error) {
	fields, err := objectFields(raw, 5)
	var proof SlotProof
	if err != nil || json.Unmarshal(fields["status"], &proof.Status) != nil {
		return nil, ErrUnavailable
	}
	if proof.Status == "changed" && len(fields) == 1 {
		return &proof, nil
	}
	if proof.Status != "matched" || len(fields) != 5 {
		return nil, ErrUnavailable
	}
	for key, dst := range map[string]*string{"evidence_id": &proof.EvidenceID, "value": &proof.Value, "content": &proof.Content, "effective_from": &proof.EffectiveFrom} {
		if json.Unmarshal(fields[key], dst) != nil || strings.TrimSpace(*dst) == "" {
			return nil, ErrUnavailable
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, proof.EffectiveFrom); err != nil || proof.EvidenceID != expected {
		return nil, ErrUnavailable
	}
	return &proof, nil
}
