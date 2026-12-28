package ai_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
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

// Real browser, Next sign-in and proxy, Gin handler and SQLite Memorus.
// Shop membership, customer directory and unrelated dashboard APIs are fixtures.
func TestCustomerReviewBrowser(t *testing.T) {
	if os.Getenv("TALLY_TEST_REVIEW_BROWSER") != "1" {
		t.Skip("opt in to local browser and loopback services")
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
	receipt, err := client.AddWithOptions(context.Background(), b.shop.String(), "青松商行约定月结30天 📆", map[string]any{
		"source": "tally-ai", "tally_tenant_id": b.shop.String(), "subject_id": appai.CustomerSubject(b.customer), "slot": "payment_method", "slot_single": true, "slot_value": "月结30天",
	}, memorusclient.AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client).WithAudit(&forgetAudit{}).WithCustomerForget().WithCustomerCorrect().WithCustomerReview(func(_ context.Context, shop uuid.UUID, sub string) (bool, error) {
		return shop == b.shop && sub == actor, nil
	})
	router := gin.New()
	api := router.Group("/api/v1")
	mode := os.Getenv("TALLY_TEST_REVIEW_MODE")
	if mode == "" {
		mode = "dev"
	}
	if mode != "dev" && mode != "cold" && mode != "production" && mode != "recovery" {
		t.Fatal("unknown review mode")
	}
	prod := mode == "production" || mode == "recovery"
	var verifier atomic.Value
	if prod {
		api.Use(func(c *gin.Context) {
			verify, ok := verifier.Load().(gin.HandlerFunc)
			if !ok || c.GetHeader("X-Tenant-ID") != "" || c.GetHeader("X-IDP-Subject") != "" {
				c.AbortWithStatus(401)
				return
			}
			verify(c)
		})
	} else {
		api.Use(func(c *gin.Context) {
			if c.GetHeader("X-IDP-Subject") != actor || (c.FullPath() != "/api/v1/me" && c.GetHeader("X-Tenant-ID") != b.shop.String()) {
				c.AbortWithStatus(401)
				return
			}
			c.Set(middleware.CtxKeyTenantID, b.shop)
			c.Set(middleware.CtxKeyIDPSubject, actor)
		})
	}
	api.Use(func(c *gin.Context) {
		if middleware.GetTenantID(c) != b.shop || middleware.GetIDPSubject(c) != actor {
			c.AbortWithStatus(401)
			return
		}
		c.Set(middleware.CtxKeyShopRole, team.RoleOwner)
	})
	api.GET("/me", func(c *gin.Context) {
		c.JSON(200, gin.H{"tenant_id": b.shop, "user_id": actor, "role": "owner", "is_owner": true, "profile_type": "retail", "is_first_time": false})
	})
	var reads atomic.Int32
	api.GET("/tenant/cashier-mode", func(c *gin.Context) {
		if reads.Add(1) == 1 && mode == "recovery" {
			c.Status(503)
			return
		}
		c.JSON(200, gin.H{"tenant_id": b.shop, "has_pin": false})
	})
	api.GET("/customers", func(c *gin.Context) {
		if mode == "recovery" && reads.Load() < 2 {
			t.Error("directory fetched before mode retry")
		}
		c.JSON(200, gin.H{"items": []gin.H{{"id": b.customer, "tenant_id": b.shop, "name": "青松商行"}, {"id": uuid.New(), "tenant_id": b.shop, "name": "云帆商行"}}, "total": 2})
	})
	handlerai.New(o).RegisterRoutes(api)
	router.NoRoute(func(c *gin.Context) { c.JSON(200, gin.H{"items": []string{}, "total": 0}) })
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/customer-review-smoke.mjs", b.shop.String(), b.customer.String(), receipt.ID, actor)
	cmd.Dir = filepath.Join("..", "..", "..", "..", "web")
	nodeEnv, devProvider := "development", "true"
	if prod {
		nodeEnv, devProvider = "production", "false"
	}
	cmd.Env = append(os.Environ(), "BACKEND_URL="+server.URL, "AUTH_SECRET="+rand.Text(), "AUTH_TRUST_HOST=true", "AUTH_DEV_PROVIDER="+devProvider, "NEXT_TELEMETRY_DISABLED=1", "NODE_ENV="+nodeEnv, "NEXT_PUBLIC_MEMORUS_REVIEW=true", "TALLY_TEST_REVIEW_MODE="+mode)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Only consume the test runner's public loopback endpoint and diagnostics.
	// Never copy raw auth callbacks, server logs or session contents to test output.
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 4096), 1<<20)
	issuerPattern := regexp.MustCompile(`^http://127[.]0[.]0[.]1:[0-9]{1,5}$`)
	measured := false
	for lines.Scan() {
		line := lines.Text()
		if issuer, ok := strings.CutPrefix(line, "REVIEW_ISSUER "); ok && prod && issuerPattern.MatchString(issuer) && verifier.Load() == nil {
			verifier.Store(middleware.NewAuthMiddleware(issuer+"/jwks", issuer, "tally-review", func(_ context.Context, sub string) (uuid.UUID, error) {
				if sub == actor {
					return b.shop, nil
				}
				return uuid.Nil, nil
			}, nil))
		}
		if strings.HasPrefix(line, "REVIEW_RESULT ") {
			measured = true
			t.Log(line)
		}
		if strings.HasPrefix(line, "REVIEW_STAGE ") {
			t.Log(line)
		}
	}
	if lines.Err() != nil {
		cancel()
	}
	if err = cmd.Wait(); err != nil || lines.Err() != nil || !measured {
		t.Fatalf("browser mode %s failed: %v, output: %v, result: %t", mode, err, lines.Err(), measured)
	}
}
