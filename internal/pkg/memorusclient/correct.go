package memorusclient

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Correction carries the exact old observation, never a new scope.
type Correction struct {
	ExpectedID    string
	ExpectedValue string
	Value         string
}

func (patch Correction) Valid() bool {
	if !validHandoffIDs([]string{patch.ExpectedID}) || patch.ExpectedValue == patch.Value {
		return false
	}
	for _, v := range []string{patch.ExpectedValue, patch.Value} {
		// encoding/json replaces malformed Unicode with RuneError. Never write a
		// different value than the one the owner confirmed.
		if v == "" || strings.TrimSpace(v) != v || utf8.RuneCountInString(v) > 200 ||
			strings.ContainsRune(v, utf8.RuneError) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

type CorrectionResult struct {
	Status     string
	EvidenceID string
}

// CorrectSlot attempts one conditional update. A changed response carries
// neither the old nor the replacement fact.
func (c *Client) CorrectSlot(ctx context.Context, userID, subject, slot string, patch Correction) (*CorrectionResult, error) {
	if !patch.Valid() {
		return nil, ErrUnavailable
	}
	fields, err := c.postSlot(ctx, userID, subject, slot, "correct", map[string]string{
		"user_id": userID, "source": "tally-ai", "expected_evidence_id": patch.ExpectedID, "expected_value": patch.ExpectedValue, "value": patch.Value,
	})
	if err != nil {
		return nil, err
	}
	var result CorrectionResult
	if json.Unmarshal(fields["status"], &result.Status) != nil {
		return nil, ErrUnavailable
	}
	if result.Status == "changed" && len(fields) == 1 {
		return &result, nil
	}
	if result.Status != "applied" || len(fields) != 2 || json.Unmarshal(fields["evidence_id"], &result.EvidenceID) != nil ||
		!validHandoffIDs([]string{patch.ExpectedID, result.EvidenceID}) {
		return nil, ErrUnavailable
	}
	return &result, nil
}
