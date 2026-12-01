package intake

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/intake"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/httperr"
)

func (h *Handler) RememberTax(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	id, ok := pathID(c)
	if !ok {
		return
	}
	var body struct {
		PartnerID string `json:"partner_id"`
		TaxNo     string `json:"tax_no"`
		Replace   bool   `json:"replace"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		httperr.Write(c, httperr.BadRequest("validation_error", "请选择供应商", ""))
		return
	}
	partner, err := uuid.Parse(body.PartnerID)
	if err != nil || partner == uuid.Nil {
		httperr.Write(c, httperr.BadRequest("validation_error", "请选择供应商", ""))
		return
	}
	if _, err := h.api.RememberTax(c.Request.Context(), middleware.GetTenantID(c), id, partner, body.TaxNo, body.Replace); err != nil {
		writeErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func writeTaxErr(c *gin.Context, err *domain.TaxError) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		httperr.Write(c, httperr.NotFound(err.Code, err.Text))
	case errors.Is(err, domain.ErrConflict):
		httperr.Write(c, httperr.Conflict(err.Code, err.Text))
	default:
		httperr.Write(c, httperr.BadRequest(err.Code, err.Text, ""))
	}
}
