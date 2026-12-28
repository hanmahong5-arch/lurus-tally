package ai

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type customerReviewer interface {
	CustomerEvidence(context.Context, uuid.UUID, string, uuid.UUID, string, string) (*memorusclient.SlotProof, error)
}

func (h *Handler) CustomerEvidence(c *gin.Context) {
	h.readCustomerEvidence(c, false)
}

func (h *Handler) CustomerSource(c *gin.Context) {
	h.readCustomerEvidence(c, true)
}

func (h *Handler) readCustomerEvidence(c *gin.Context, source bool) {
	c.Header("Cache-Control", "no-store")
	shop, sub := middleware.GetTenantID(c), middleware.GetIDPSubject(c)
	if shop == uuid.Nil || strings.TrimSpace(sub) == "" {
		c.Status(http.StatusUnauthorized)
		return
	}
	if role, ok := middleware.ShopRole(c); !ok || role != team.RoleOwner {
		c.Status(http.StatusForbidden)
		return
	}
	keys := []string{"customer_id", "attribute", "expected_shop_id"}
	if source {
		keys = append(keys, "expected_evidence_id")
	}
	customer, fields, ok := customerInput(c, keys...)
	expected := fields["expected_evidence_id"]
	if source {
		id, err := uuid.Parse(expected)
		ok = ok && err == nil && id != uuid.Nil && id.String() == expected
	}
	if !ok {
		c.Status(http.StatusBadRequest)
		return
	}
	if fields["expected_shop_id"] != shop.String() {
		c.Status(http.StatusForbidden)
		return
	}
	reviewer, ok := h.orchestrator.(customerReviewer)
	if !ok {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	proof, err := reviewer.CustomerEvidence(c.Request.Context(), shop, sub, customer, fields["attribute"], expected)
	switch {
	case errors.Is(err, appai.ErrReviewDenied):
		c.Status(http.StatusForbidden)
	case errors.Is(err, appai.ErrInactiveBuyer):
		c.Status(http.StatusNotFound)
	case errors.Is(err, appai.ErrUnknownAttribute):
		c.Status(http.StatusBadRequest)
	case err != nil || proof == nil:
		c.Status(http.StatusServiceUnavailable)
	case source && proof.Status == "matched" && proof.EvidenceID == expected:
		c.JSON(http.StatusOK, gin.H{"status": proof.Status, "evidence_id": proof.EvidenceID, "value": proof.Value, "content": proof.Content, "effective_from": proof.EffectiveFrom})
	case source && proof.Status != "changed":
		c.Status(http.StatusServiceUnavailable)
	case proof.Status == "supported":
		c.JSON(http.StatusOK, gin.H{"status": proof.Status, "value": proof.Value, "evidence_id": proof.EvidenceID})
	default:
		c.JSON(http.StatusOK, gin.H{"status": proof.Status})
	}
}
