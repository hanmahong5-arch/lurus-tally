package ai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	handlerai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

// TestForgePaymentHandoffLive consumes a revision issued by Forge on the
// disposable loopback server. Keep inputs and response bodies out of failures.
func TestForgePaymentHandoffLive(t *testing.T) {
	port, ok := os.LookupEnv("TALLY_FORGE_PORT")
	if !ok {
		t.Skip("requires the Forge/Memorus loopback fixture")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
		t.Fatal("invalid fixture port")
	}
	id := func(name string) uuid.UUID {
		t.Helper()
		raw := os.Getenv("TALLY_FORGE_" + name)
		parsed, err := uuid.Parse(raw)
		if err != nil || parsed == uuid.Nil || parsed.String() != raw {
			t.Fatal("invalid fixture UUID for " + name)
		}
		return parsed
	}
	b := &shopBuyer{shop: id("SHOP"), customer: id("CUSTOMER")}
	revision := os.Getenv("TALLY_FORGE_REVISION")
	key := os.Getenv("TALLY_FORGE_KEY")
	if key == "" || !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(revision) {
		t.Fatal("missing key or invalid revision")
	}
	client, err := memorusclient.New(memorusclient.Config{BaseURL: "http://127.0.0.1:" + port + "/api/v1", APIKey: key})
	if err != nil {
		t.Fatal("could not configure Tally memory client")
	}
	role, status, reads := team.RoleOwner, http.StatusOK, 1
	var want string
	switch os.Getenv("TALLY_FORGE_EXPECT") {
	case "supported":
		value := os.Getenv("TALLY_FORGE_VALUE")
		if strings.TrimSpace(value) == "" {
			t.Fatal("missing expected value")
		}
		expected, err := json.Marshal(gin.H{"status": "supported", "value": value, "evidence_ids": []string{id("ID").String()}})
		if err != nil {
			t.Fatal("invalid expected proof")
		}
		want = string(expected)
	case "stale":
		want = `{"status":"stale"}`
	case "denied":
		// Clerks have ai.use but not cost.view. Stop before customer lookup.
		role, status, reads = team.RoleClerk, http.StatusForbidden, 0
	default:
		t.Fatal("unknown handoff expectation")
	}

	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client).WithPaymentHandoff()
	e := gin.New()
	e.Use(func(c *gin.Context) {
		c.Set(middleware.CtxKeyTenantID, b.shop)
		c.Set(middleware.CtxKeyShopRole, role)
	})
	handlerai.New(o).RegisterRoutes(e.Group("/api/v1"))
	body := `{"customer_id":"` + b.customer.String() + `","revision":"` + revision + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/customer-memory/verify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	if w.Code != status || w.Body.String() != want || w.Header().Get("Cache-Control") != "no-store" || b.reads != reads {
		t.Fatalf("unexpected handoff response (HTTP %d, customer lookups %d)", w.Code, b.reads)
	}
}
