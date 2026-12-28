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
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/permission"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type customerCorrector interface {
	CorrectCustomerSlot(context.Context, uuid.UUID, string, uuid.UUID, string, memorusclient.Correction) (*memorusclient.CorrectionResult, error)
}

func (h *Handler) CorrectCustomerSlot(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	shop, sub := middleware.GetTenantID(c), middleware.GetIDPSubject(c)
	if shop == uuid.Nil || strings.TrimSpace(sub) == "" || resolveActorID(c) == uuid.Nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	if role, ok := middleware.ShopRole(c); !ok || role != team.RoleOwner || !permission.Allowed(role, permission.AIExecute) || !permission.Allowed(role, permission.CostView) {
		c.Status(http.StatusForbidden)
		return
	}
	// Two 200-rune values may each require up to 2400 bytes when JSON escaped.
	customer, fields, ok := customerInputLimited(c, 6144, "expected_shop_id", "customer_id", "attribute", "expected_evidence_id", "expected_value", "value", "confirm")
	if !ok || fields["confirm"] != "correct_current" {
		c.Status(http.StatusBadRequest)
		return
	}
	if fields["expected_shop_id"] != shop.String() {
		c.Status(http.StatusForbidden)
		return
	}
	action, ok := h.orchestrator.(customerCorrector)
	if !ok {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	patch := memorusclient.Correction{ExpectedID: fields["expected_evidence_id"], ExpectedValue: fields["expected_value"], Value: fields["value"]}
	result, err := action.CorrectCustomerSlot(c.Request.Context(), shop, sub, customer, fields["attribute"], patch)
	switch {
	case errors.Is(err, appai.ErrInvalidCorrection):
		c.Status(http.StatusBadRequest)
	case errors.Is(err, appai.ErrReviewDenied):
		c.Status(http.StatusForbidden)
	case errors.Is(err, appai.ErrInactiveBuyer):
		c.Status(http.StatusNotFound)
	case err != nil || result == nil:
		c.Status(http.StatusServiceUnavailable)
	case result.Status == "changed":
		c.JSON(http.StatusOK, gin.H{"status": "changed"})
	case result.Status == "applied":
		c.JSON(http.StatusOK, gin.H{"status": "applied", "evidence_id": result.EvidenceID})
	default:
		c.Status(http.StatusServiceUnavailable)
	}
}
