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
	CustomerEvidence(context.Context, uuid.UUID, string, uuid.UUID, string) (*memorusclient.SlotProof, error)
}

func (h *Handler) CustomerEvidence(c *gin.Context) {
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
	customer, fields, ok := customerInput(c, "customer_id", "attribute", "expected_shop_id")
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
	proof, err := reviewer.CustomerEvidence(c.Request.Context(), shop, sub, customer, fields["attribute"])
	switch {
	case errors.Is(err, appai.ErrReviewDenied):
		c.Status(http.StatusForbidden)
	case errors.Is(err, appai.ErrInactiveBuyer):
		c.Status(http.StatusNotFound)
	case errors.Is(err, appai.ErrUnknownAttribute):
		c.Status(http.StatusBadRequest)
	case err != nil || proof == nil:
		c.Status(http.StatusServiceUnavailable)
	case proof.Status == "supported":
		c.JSON(http.StatusOK, gin.H{"status": proof.Status, "value": proof.Value, "evidence_id": proof.EvidenceID})
	default:
		c.JSON(http.StatusOK, gin.H{"status": proof.Status})
	}
}
