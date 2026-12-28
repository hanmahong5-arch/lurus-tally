package ai_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	handlerai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

func reviewRequest(t *testing.T, o *appai.Orchestrator, shop uuid.UUID, sub string, role team.Role, body string, want int) map[string]string {
	t.Helper()
	return reviewRoute(t, o, shop, sub, role, body, want, "evidence")
}

func reviewRoute(t *testing.T, o *appai.Orchestrator, shop uuid.UUID, sub string, role team.Role, body string, want int, path string) map[string]string {
	t.Helper()
	e := gin.New()
	e.Use(func(c *gin.Context) {
		c.Set(middleware.CtxKeyTenantID, shop)
		c.Set(middleware.CtxKeyShopRole, role)
		c.Set(middleware.CtxKeyIDPSubject, sub)
	})
	handlerai.New(o).RegisterRoutes(e.Group("/api/v1"))
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/ai/customer-memory/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	e.ServeHTTP(w, req)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d want %d", w.Code, want)
	}
	if want != 200 {
		if w.Body.Len() != 0 {
			t.Fatal("unexpected data on error")
		}
		return nil
	}
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func evidenceBody(shop, customer uuid.UUID) string {
	return fmt.Sprintf(`{"expected_shop_id":"%s","customer_id":"%s","attribute":"payment_method"}`, shop, customer)
}

func TestCustomerReviewGuards(t *testing.T) {
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(&memorusclient.Client{})
	body := evidenceBody(b.shop, b.customer)
	check := func(payload string, status int) {
		reviewRequest(t, o, b.shop, "owner", team.RoleOwner, payload, status)
	}
	check(body, 503)
	for _, bad := range []string{body, sourceBody(body, ""), sourceBody(body, uuid.Nil.String()), sourceBody(body, "bad")} {
		reviewRoute(t, o, b.shop, "owner", team.RoleOwner, bad, 400, "source")
	}
	payload := sourceBody(body, uuid.NewString())
	reviewRoute(t, o, b.shop, "manager", team.RoleManager, payload, 403, "source")
	reviewRoute(t, o, uuid.New(), "owner", team.RoleOwner, payload, 403, "source")
	check(payload, 400)
	checks := 0
	o.WithCustomerReview(func(context.Context, uuid.UUID, string) (bool, error) { checks++; return false, nil })
	reviewRequest(t, o, b.shop, "", team.RoleOwner, body, 401)
	reviewRequest(t, o, b.shop, "   ", team.RoleOwner, body, 401)
	reviewRequest(t, o, b.shop, "manager", team.RoleManager, body, 403)
	check(evidenceBody(uuid.New(), b.customer), 403)
	check(body[:len(body)-1]+`,"user_id":"foreign"}`, 400)
	check(body[:len(body)-1]+`,"attribute":"contact"}`, 400)
	for _, field := range []string{"unknown", "taste", "allergy", "other"} {
		check(strings.Replace(body, "payment_method", field, 1), 400)
	}
	if checks != 0 || b.reads != 0 {
		t.Fatal("invalid request reached lookup")
	}
	check(body, 403)
	if checks != 1 || b.reads != 0 {
		t.Fatal("revoked owner reached customer")
	}
	o.WithCustomerReview(func(context.Context, uuid.UUID, string) (bool, error) { return false, context.DeadlineExceeded })
	check(body, 503)
	o.WithCustomerReview(func(context.Context, uuid.UUID, string) (bool, error) { return true, nil })
	check(evidenceBody(b.shop, uuid.New()), 404)
}

func sourceBody(body, id string) string {
	return body[:len(body)-1] + `,"expected_evidence_id":"` + id + `"}`
}

func TestCustomerReviewLive(t *testing.T) {
	key := rand.Text()
	base, stop := memorustest.Starter(t, key)("review", "")
	defer stop()
	c, err := memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	actor := uuid.NewString()
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(c).WithAudit(&forgetAudit{}).WithCustomerForget()
	body := evidenceBody(b.shop, b.customer)
	request := func(status int) map[string]string {
		return reviewRequest(t, o, b.shop, actor, team.RoleOwner, body, status)
	}
	checks := 0
	denyAt := 0
	o.WithCustomerReview(func(_ context.Context, shop uuid.UUID, sub string) (bool, error) {
		checks++
		return shop == b.shop && sub == actor && checks != denyAt, nil
	})
	missing := func() {
		out := request(200)
		if len(out) != 1 || out["status"] != "missing" {
			t.Fatal("expected absence")
		}
	}
	missing()
	source := func(id string, want int) map[string]string {
		t.Helper()
		return reviewRoute(t, o, b.shop, actor, team.RoleOwner, sourceBody(body, id), want, "source")
	}
	changed := func(id string) {
		t.Helper()
		if out := source(id, 200); len(out) != 1 || out["status"] != "changed" {
			t.Fatal("old source exposed")
		}
	}
	previous := uuid.NewString()
	for _, value := range []string{"cash", "card"} {
		row, err := c.AddWithOptions(context.Background(), b.shop.String(), "payment "+value, map[string]any{
			"subject_id": appai.CustomerSubject(b.customer), "slot": "payment_method", "slot_single": true, "slot_value": value,
		}, memorusclient.AddOptions{})
		if err != nil {
			t.Fatal(err)
		}
		out := request(200)
		if len(out) != 3 || out["status"] != "supported" || out["value"] != value || out["evidence_id"] != row.ID {
			t.Fatal("incorrect payment evidence")
		}
		changed(previous)
		previous = row.ID
		src := source(row.ID, 200)
		if len(src) != 5 || src["status"] != "matched" || src["value"] != value || src["content"] != "payment "+value || src["evidence_id"] != row.ID || src["effective_from"] == "" {
			t.Fatal("source not current")
		}
		denyAt = checks + 2
		source(row.ID, 403)
		if checks != denyAt {
			t.Fatal("source not reauthorized")
		}
		denyAt = 0
	}
	denyAt = checks + 2
	request(403)
	if checks != denyAt {
		t.Fatal("owner not checked after lookup")
	}
	denyAt = 0
	if out := forgetRequest(t, o, b.shop, actor, team.RoleOwner, forgetBody(b.shop, b.customer), 200); out["erased"] != float64(2) {
		t.Fatal("expected two versions erased")
	}
	missing()
	changed(previous)
}
