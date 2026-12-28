package ai

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type customerForgetter interface {
	ForgetCustomerSlot(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string) (*memorusclient.ForgetResult, error)
}

// ForgetCustomerSlot requires a named owner and explicit all-version intent.
func (h *Handler) ForgetCustomerSlot(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	shop, actor := middleware.GetTenantID(c), resolveActorID(c)
	if shop == uuid.Nil || actor == uuid.Nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	if role, ok := middleware.ShopRole(c); !ok || role != team.RoleOwner {
		c.Status(http.StatusForbidden)
		return
	}
	customer, fields, ok := customerInput(c, "expected_shop_id", "customer_id", "attribute", "confirm")
	if !ok || fields["confirm"] != "all_versions" {
		c.Status(http.StatusBadRequest)
		return
	}
	// Compare the shop the owner reviewed with the current authenticated shop.
	if fields["expected_shop_id"] != shop.String() {
		c.Status(http.StatusForbidden)
		return
	}
	action, ok := h.orchestrator.(customerForgetter)
	if !ok {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	result, err := action.ForgetCustomerSlot(c.Request.Context(), shop, actor, customer, fields["attribute"])
	switch {
	case errors.Is(err, appai.ErrUnknownAttribute):
		c.Status(http.StatusBadRequest)
	case errors.Is(err, appai.ErrInactiveBuyer):
		c.Status(http.StatusNotFound)
	case result != nil:
		var digest *string
		if result.ReceiptSHA256 != "" {
			digest = &result.ReceiptSHA256
		}
		c.JSON(http.StatusOK, gin.H{"status": "online_checked", "erased": result.Erased, "receipt_sha256": digest, "audit_recorded": err == nil})
	case errors.Is(err, appai.ErrForgetUnconfirmed):
		c.JSON(http.StatusBadGateway, gin.H{"status": "unconfirmed"})
	default:
		c.Status(http.StatusServiceUnavailable)
	}
}
