package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"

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

// customerInput accepts exact string fields only. Reject duplicate keys,
// unknown scope overrides, trailing JSON and noncanonical identifiers.
func customerInput(c *gin.Context, allowed ...string) (uuid.UUID, map[string]string, bool) {
	return customerInputLimited(c, 1024, allowed...)
}
func customerInputLimited(c *gin.Context, limit int64, allowed ...string) (uuid.UUID, map[string]string, bool) {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return uuid.Nil, nil, false
	}
	fields := map[string]string{}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || !slices.Contains(allowed, k) {
			return uuid.Nil, nil, false
		}
		var value string
		if _, seen := fields[k]; seen || d.Decode(&value) != nil {
			return uuid.Nil, nil, false
		}
		fields[k] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return uuid.Nil, nil, false
	}
	id, err := uuid.Parse(fields["customer_id"])
	return id, fields, len(fields) == len(allowed) && err == nil && id != uuid.Nil && id.String() == fields["customer_id"]
}

// VerifyPaymentHandoff validates a current receipt without exposing its revision.
func (h *Handler) VerifyPaymentHandoff(c *gin.Context) {
	h.paymentRead(c, false)
}

func (h *Handler) ClaimPaymentHandoff(c *gin.Context) {
	h.paymentRead(c, true)
}

type paymentClaimer interface {
	ClaimPaymentHandoff(context.Context, uuid.UUID, uuid.UUID) (*memorusclient.VerifiedHandoff, error)
}

func (h *Handler) paymentRead(c *gin.Context, claim bool) {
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
	allowed := []string{"customer_id"}
	if !claim {
		allowed = append(allowed, "revision")
	}
	customer, fields, ok := customerInput(c, allowed...)
	rev := fields["revision"]
	if !ok || (!claim && !revisionPattern.MatchString(rev)) {
		c.Status(http.StatusBadRequest)
		return
	}
	var proof *memorusclient.VerifiedHandoff
	var err error
	if claim {
		v, ok := h.orchestrator.(paymentClaimer)
		if !ok {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		proof, err = v.ClaimPaymentHandoff(c.Request.Context(), shop, customer)
	} else {
		v, ok := h.orchestrator.(paymentVerifier)
		if !ok {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		proof, err = v.VerifyPaymentHandoff(c.Request.Context(), shop, customer, rev)
	}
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
