package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
)

func TestCustomerEvidenceCannotReplay(t *testing.T) {
	for _, path := range []string{"/api/v1/ai/customer-memory/correct", "/api/v1/ai/customer-memory/evidence", "/api/v1/ai/customer-memory/source", "/api/v1/ai/customer-memory/verify"} {
		shop := uuid.New()
		store := newMemStore()
		router := gin.New()
		router.Use(func(c *gin.Context) { c.Set(middleware.CtxKeyTenantID, shop); c.Next() }, middleware.Idempotency(store))
		calls := 0
		router.POST(path, func(c *gin.Context) {
			calls++
			if calls == 1 {
				c.JSON(200, gin.H{"value": "old"})
				return
			}
			c.Status(403)
		})
		for _, want := range []int{200, 403} {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Idempotency-Key", "same-read-key")
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != want || len(store.data) != 0 {
				t.Fatalf("%s replayed or persisted", path)
			}
		}
	}
}
