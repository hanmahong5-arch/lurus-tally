package memorusclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

const maxScopedObjectBytes = 4 << 20

// GetScopedObject requires an explicit shop echo. An older server that silently
// ignores user_id must never supply a typed fact for a customer prompt.
func (c *Client) GetScopedObject(ctx context.Context, userID, subjectID string, asOf *time.Time) (*ObjectView, error) {
	if strings.TrimSpace(userID) == "" || !utf8.ValidString(userID) || subjectID == "." || subjectID == ".." || !handoffSubject.MatchString(subjectID) {
		return nil, ErrUnavailable
	}
	q := url.Values{"user_id": {userID}, "include_untyped": {"false"}}
	if asOf != nil {
		q.Set("as_of", asOf.UTC().Format(time.RFC3339Nano))
	}
	endpoint := strings.TrimRight(c.baseURL, "/") + "/objects/" + url.PathEscape(subjectID) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("X-API-Key", c.apiKey)
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, recallFailure(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrUnsupported
	}
	if err := recallStatus(resp); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxScopedObjectBytes+1))
	if err != nil {
		return nil, recallFailure(err)
	}
	if len(raw) > maxScopedObjectBytes || !utf8.Valid(raw) {
		return nil, ErrUnavailable
	}
	fields, err := objectFields(raw, 16)
	if err == nil && string(fields["truncated"]) == "true" {
		return nil, ErrPartialRecall
	}
	if err != nil || string(fields["truncated"]) != "false" {
		return nil, ErrUnavailable
	}
	// Go's struct decoder otherwise accepts a second, differently cased key.
	for k := range fields {
		if strings.ToLower(k) != k {
			return nil, ErrUnavailable
		}
	}
	var obj objectJSON
	if json.Unmarshal(raw, &obj) != nil || obj.UserID != userID || obj.SubjectID != subjectID ||
		obj.Truncated || obj.Slots == nil || obj.Untyped == nil || len(obj.Untyped) != 0 || obj.Conflicts == nil {
		return nil, ErrUnavailable
	}
	if asOf == nil {
		if fields["as_of"] != nil {
			return nil, ErrUnavailable
		}
	} else if at, err := time.Parse(time.RFC3339Nano, obj.AsOf); err != nil || !at.Equal(*asOf) {
		return nil, ErrUnavailable
	}
	if !obj.validTypedSlots() {
		return nil, ErrUnavailable
	}
	return obj.view(), nil
}

func (obj *objectJSON) validTypedSlots() bool {
	slots := map[string]bool{}
	ids := map[string]bool{}
	for _, s := range obj.Slots {
		if !handoffRoute.MatchString(s.Slot) || slots[s.Slot] || s.Values == nil {
			return false
		}
		slots[s.Slot] = true
		// The server repeats the newest in-force value as current on single slots.
		if s.Single && len(s.Values) > 0 {
			if s.Current == nil || !reflect.DeepEqual(*s.Current, s.Values[0]) {
				return false
			}
		} else if s.Current != nil {
			return false
		}
		for _, f := range s.Values {
			if strings.TrimSpace(f.ID) == "" || ids[f.ID] || strings.TrimSpace(f.Content) == "" {
				return false
			}
			ids[f.ID] = true
		}
	}
	for _, conflict := range obj.Conflicts {
		if !slots[conflict.Slot] || len(conflict.IDs) < 2 || conflict.Reason == "" {
			return false
		}
	}
	return true
}
