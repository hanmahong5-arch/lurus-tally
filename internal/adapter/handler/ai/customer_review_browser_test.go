package ai_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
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
	domainai "github.com/hanmahong5-arch/lurus-tally/internal/domain/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

// Exercise the real SSE handler and proxy without calling an external model.
// Only chat generation and the plan list are stubbed on this orchestrator.
type browserReview struct{ *appai.Orchestrator }

func (browserReview) ListPlans(context.Context, uuid.UUID, string) ([]*domainai.Plan, error) {
	return nil, nil
}

func (browserReview) StreamChat(_ context.Context, _ appai.ChatInput, emit func(string)) (*appai.ChatOutput, error) {
	const answer = "请核对客户档案。"
	emit(answer)
	return &appai.ChatOutput{AssistantText: answer, RecallStatus: appai.RecallPartial}, nil
}

// Real browser, Next sign-in and proxy, Gin handler and SQLite Memorus.
// Shop membership, customer directory and unrelated dashboard APIs are fixtures.
func TestCustomerReviewBrowser(t *testing.T) {
	if os.Getenv("TALLY_TEST_REVIEW_BROWSER") != "1" {
		t.Skip("opt in to local browser and loopback services")
	}
	operator := rand.Text()
	key, forgeKey, extra := operator, "", ""
	forgeRoot := os.Getenv("TALLY_TEST_FORGE_ROOT")
	if os.Getenv("TALLY_TEST_INBOX") == "1" && forgeRoot == "" {
		t.Fatal("inbox requires TALLY_TEST_FORGE_ROOT")
	}
	if forgeRoot != "" {
		key, forgeKey = rand.Text(), rand.Text()
		extra = fmt.Sprintf(`
[[memory.evidence_routes]]
name="payment_method"
kinds=["partner"]
slots=["payment_method"]
query="^how does this customer pay$"
handoff=true
handoff_recipients={ tally=1 }

[memory.tenancy]
enabled=true
[memory.tenancy.keys]
"%[1]s"="demo"
"%[2]s"="demo"
[memory.provenance]
bind_source_to_key=true
[memory.provenance.key_sources]
"%[1]s"="forge"
"%[2]s"="tally"
`, forgeKey, key)
	}
	base, stop := memorustest.Starter(t, operator)("browser", extra)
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
	revision := ""
	if forgeRoot != "" {
		revision = issueBrowserHandoff(t, forgeRoot, base, forgeKey, b.shop, b.customer, receipt.ID)
		o.WithPaymentHandoff()
		if os.Getenv("TALLY_TEST_INBOX") == "1" {
			o.WithPaymentInbox()
		}
	}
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
	handlerai.New(browserReview{o}).RegisterRoutes(api)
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
	cmd.Env = append(cmd.Env, fmt.Sprintf("NEXT_PUBLIC_MEMORUS_INBOX=%t", os.Getenv("TALLY_TEST_INBOX") == "1"), "TALLY_TEST_HANDOFF_REVISION="+revision, fmt.Sprintf("NEXT_PUBLIC_MEMORUS_HANDOFF=%t", revision != ""))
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
		if revision != "" && strings.Contains(line, revision) {
			t.Error("browser exposed a handoff revision in diagnostics")
			continue
		}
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

// Keep credentials and evidence off command lines. Only the validated revision
// crosses from the real Forge adapter to the browser test runner.
func issueBrowserHandoff(t *testing.T, root, base, key string, shop, customer uuid.UUID, evidence string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join(root, "services", "backend", "src"))
	if err != nil {
		t.Fatal("invalid Forge checkout path")
	}
	input, err := json.Marshal([]string{base, key, shop.String(), customer.String(), evidence})
	if err != nil {
		t.Fatal("cannot encode Forge request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python", "-B", "-c", `
import asyncio, json, os, sys
from pathlib import Path
from uuid import UUID
from forge.integrations import memorus_client

expected = Path(os.environ["PYTHONPATH"]) / "forge/integrations/memorus_client.py"
if not expected.samefile(memorus_client.__file__):
    raise SystemExit(1)
url, key, shop, customer, evidence = json.load(sys.stdin)
client = memorus_client.MemorusClient(url, key, tally_handoff=True)
result = asyncio.run(client.issue_tally_payment_handoff(UUID(shop), UUID(customer), UUID(evidence)))
if result.status != "issued":
    raise SystemExit(2)
if os.getenv("TALLY_TEST_INBOX") == "1":
    offered = asyncio.run(client.offer_tally_payment_handoff(UUID(shop), UUID(customer), UUID(evidence)))
    if offered.status != "offered" or offered.revision is not None:
        raise SystemExit(3)
sys.stdout.write(result.revision)
`)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "PYTHONPATH="+src, "NO_PROXY=127.0.0.1,localhost")
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{64}$`).Match(out) {
		t.Fatalf("Forge payment handoff failed to return a valid revision (process error: %v)", err)
	}
	return string(out)
}
