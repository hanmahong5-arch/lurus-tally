package memorusclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrPartialRecall indicates a successful search with incomplete index coverage.
// It also matches ErrUnavailable so existing callers skip the entire result.
var ErrPartialRecall = fmt.Errorf("%w: partial recall", ErrUnavailable)

// SearchAsOf is SearchWithFilter over the facts that held at asOf: memorus
// returns only memories written by then and not yet replaced then
// (GET /memories/search?as_of=, memorus 0957310+). An older memorus ignores
// the parameter and answers with current facts — callers that must not show
// current values as history should check the server version first.
func (c *Client) SearchAsOf(ctx context.Context, userID, query string, limit int, metaEq map[string]string, asOf time.Time) ([]Memory, error) {
	return c.search(ctx, userID, query, limit, metaEq, asOf.UTC().Format(time.RFC3339Nano))
}

func (c *Client) search(ctx context.Context, userID, query string, limit int, metaEq map[string]string, instant string) ([]Memory, error) {
	endpoint := c.baseURL + "/memories/search"
	var req *http.Request
	var err error
	if c.jsonSearch {
		if strings.TrimSpace(userID) == "" || strings.TrimSpace(query) == "" {
			return nil, fmt.Errorf("%w: missing search scope or query", ErrUnavailable)
		}
		body := map[string]any{"query": query, "user_id": userID}
		if limit > 0 {
			body["limit"] = limit
		}
		if len(metaEq) > 0 {
			body["metadata"] = metaEq
		}
		if instant != "" {
			body["as_of"] = instant
		}
		data, marshalErr := json.Marshal(body)
		if marshalErr != nil {
			return nil, fmt.Errorf("%w: encode search", ErrUnavailable)
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	} else {
		params := url.Values{}
		params.Set("query", query)
		if instant != "" {
			params.Set("as_of", instant)
		}
		if userID != "" {
			params.Set("user_id", userID)
		}
		if limit > 0 {
			params.Set("limit", strconv.Itoa(limit))
		}
		for k, v := range metaEq {
			params.Set("metadata."+k, v)
		}

		req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: create search request", ErrUnavailable)
	}
	if c.jsonSearch {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-API-Key", c.apiKey)

	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: search transport", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := classifyStatus(resp.StatusCode); err != nil {
		return nil, err
	}

	// A partial batch cannot prove that a preference is absent or current.
	for _, value := range resp.Header.Values("X-Memorus-Recall") {
		for token := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "partial") {
				return nil, ErrPartialRecall
			}
		}
	}

	var envelope struct {
		Results []struct {
			ID        string         `json:"id"`
			Content   string         `json:"content"`
			Memory    string         `json:"memory"`
			UserID    string         `json:"user_id"`
			Score     float64        `json:"score"`
			Metadata  map[string]any `json:"metadata"`
			CreatedAt string         `json:"created_at"`
		} `json:"results"`
	}
	decoder := json.NewDecoder(resp.Body)
	if decoder.Decode(&envelope) != nil || envelope.Results == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("%w: decode search response", ErrUnavailable)
	}
	out := make([]Memory, 0, len(envelope.Results))
	for _, r := range envelope.Results {
		content := r.Content
		if content == "" {
			content = r.Memory
		}
		scopedUser, _ := r.Metadata["user_id"].(string)
		if r.UserID == "" {
			r.UserID = scopedUser
		}
		if r.CreatedAt == "" {
			r.CreatedAt, _ = r.Metadata["created_at"].(string)
		}
		if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(content) == "" ||
			(userID != "" && (r.UserID != userID || (scopedUser != "" && scopedUser != userID))) {
			return nil, fmt.Errorf("%w: invalid search hit", ErrUnavailable)
		}
		if c.jsonSearch {
			if scopedUser != userID || r.Metadata["id"] != r.ID {
				return nil, fmt.Errorf("%w: unverified search hit", ErrUnavailable)
			}
			fields, _ := r.Metadata["metadata"].(map[string]any)
			for k, v := range metaEq {
				if fields[k] != v {
					return nil, fmt.Errorf("%w: metadata mismatch", ErrUnavailable)
				}
			}
		}
		var createdAt time.Time
		if r.CreatedAt != "" {
			createdAt, _ = time.Parse(time.RFC3339, r.CreatedAt)
		}
		out = append(out, Memory{
			ID:        r.ID,
			UserID:    r.UserID,
			Content:   content,
			Metadata:  r.Metadata,
			Score:     r.Score,
			CreatedAt: createdAt,
		})
	}
	return out, nil
}
