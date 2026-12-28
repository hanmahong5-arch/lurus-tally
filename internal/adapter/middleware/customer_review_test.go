package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
)

func TestCustomerForgetRejectsReplayKey(t *testing.T) {
	const path = "/api/v1/ai/customer-memory/forget"
	store := newMemStore()
	router := gin.New()
	router.Use(middleware.Idempotency(store))
	calls := 0
	router.POST(path, func(c *gin.Context) { calls++; c.Status(204) })
	for i, code := range []int{400, 400, 204} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if i < 2 {
			req.Header.Set("Idempotency-Key", "old")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != code || len(store.data) != 0 || (i < 2 && (calls != 0 || w.Header().Get("Cache-Control") != "no-store")) {
			t.Fatal("forget receipt cached or replay key accepted")
		}
	}
	if calls != 1 {
		t.Fatal("unkeyed request blocked")
	}
}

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
