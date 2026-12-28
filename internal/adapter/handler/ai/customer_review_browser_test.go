package ai_test

import (
	"context"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	handlerai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

// Real browser, Next dev sign-in and proxy, Gin handler and SQLite Memorus.
// Shop membership, customer directory and unrelated dashboard APIs are fixtures.
func TestCustomerReviewBrowser(t *testing.T) {
	if os.Getenv("TALLY_TEST_REVIEW_BROWSER") != "1" {
		t.Skip("opt in to local browser and dev server")
	}
	key := rand.Text()
	base, stop := memorustest.Starter(t, key)("browser", "")
	defer stop()
	client, err := memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	const actor = "00000000-0000-0000-0000-000000000002"
	receipt, err := client.AddWithOptions(context.Background(), b.shop.String(), "payment monthly", map[string]any{
		"subject_id": appai.CustomerSubject(b.customer), "slot": "payment_method", "slot_single": true, "slot_value": "月结30天",
	}, memorusclient.AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client).WithAudit(&forgetAudit{}).WithCustomerForget().WithCustomerReview(func(_ context.Context, shop uuid.UUID, sub string) (bool, error) {
		return shop == b.shop && sub == actor, nil
	})
	router := gin.New()
	api := router.Group("/api/v1")
	api.GET("/me", func(c *gin.Context) {
		c.JSON(200, gin.H{"tenant_id": b.shop, "role": "owner", "is_owner": true, "profile_type": "retail"})
	})
	api.Use(func(c *gin.Context) {
		if c.GetHeader("X-Tenant-ID") != b.shop.String() || c.GetHeader("X-IDP-Subject") != actor {
			c.AbortWithStatus(401)
			return
		}
		c.Set(middleware.CtxKeyTenantID, b.shop)
		c.Set(middleware.CtxKeyShopRole, team.RoleOwner)
		c.Set(middleware.CtxKeyIDPSubject, actor)
	})
	api.GET("/customers", func(c *gin.Context) {
		c.JSON(200, gin.H{"items": []gin.H{{"id": b.customer, "tenant_id": b.shop, "name": "青松商行"}, {"id": uuid.New(), "tenant_id": b.shop, "name": "云帆商行"}}, "total": 2})
	})
	handlerai.New(o).RegisterRoutes(api)
	router.NoRoute(func(c *gin.Context) { c.JSON(200, gin.H{"items": []string{}, "total": 0}) })
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/customer-review-smoke.mjs", b.shop.String(), b.customer.String(), receipt.ID)
	cmd.Dir = filepath.Join("..", "..", "..", "..", "web")
	cmd.Env = append(os.Environ(), "BACKEND_URL="+server.URL, "AUTH_SECRET="+rand.Text(), "AUTH_TRUST_HOST=true", "AUTH_DEV_PROVIDER=true", "NEXT_TELEMETRY_DISABLED=1", "NODE_ENV=development", "NEXT_PUBLIC_MEMORUS_REVIEW=true")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if len(out) > 2500 {
			out = out[len(out)-2500:]
		}
		t.Fatalf("browser %v: %s", err, out)
	}
}
