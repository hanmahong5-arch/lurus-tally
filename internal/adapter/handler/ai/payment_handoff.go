package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/permission"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type paymentVerifier interface {
	VerifyPaymentHandoff(context.Context, uuid.UUID, uuid.UUID, string) (*memorusclient.VerifiedHandoff, error)
}

var revisionPattern = regexp.MustCompile("^[0-9a-f]{64}$")

// Accept exactly two distinct fields. Reject scope overrides and ambiguous duplicates.
func paymentInput(c *gin.Context) (uuid.UUID, string, bool) {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return uuid.Nil, "", false
	}
	fields := map[string]string{}
	for d.More() {
		key, err := d.Token()
		if err != nil || (key != "customer_id" && key != "revision") {
			return uuid.Nil, "", false
		}
		k := key.(string)
		var value string
		if _, seen := fields[k]; seen || d.Decode(&value) != nil {
			return uuid.Nil, "", false
		}
		fields[k] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return uuid.Nil, "", false
	}
	id, err := uuid.Parse(fields["customer_id"])
	rev := fields["revision"]
	return id, rev, err == nil && id != uuid.Nil && id.String() == fields["customer_id"] && revisionPattern.MatchString(rev)
}

// VerifyPaymentHandoff validates a current receipt without exposing its revision.
func (h *Handler) VerifyPaymentHandoff(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	shop := middleware.GetTenantID(c)
	if shop == uuid.Nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	role, ok := middleware.ShopRole(c)
	if !ok || !permission.Allowed(role, permission.AIUse) || !permission.Allowed(role, permission.CostView) {
		c.Status(http.StatusForbidden)
		return
	}
	customer, rev, ok := paymentInput(c)
	if !ok {
		c.Status(http.StatusBadRequest)
		return
	}
	v, ok := h.orchestrator.(paymentVerifier)
	if !ok {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	proof, err := v.VerifyPaymentHandoff(c.Request.Context(), shop, customer, rev)
	if errors.Is(err, memorusclient.ErrStaleHandoff) {
		c.JSON(http.StatusOK, gin.H{"status": "stale"})
		return
	}
	if err != nil || proof == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "supported", "value": proof.Value, "evidence_ids": proof.EvidenceIDs})
}
