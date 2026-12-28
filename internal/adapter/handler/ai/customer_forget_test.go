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

type forgetAudit struct {
	records []appai.AuditRecord
	failAt  int
}

func (a *forgetAudit) Write(_ context.Context, r appai.AuditRecord) error {
	a.records = append(a.records, r)
	if len(a.records) == a.failAt {
		return context.DeadlineExceeded
	}
	return nil
}

func forgetRequest(t *testing.T, o *appai.Orchestrator, shop uuid.UUID, actor string, role team.Role, body string, code int) map[string]any {
	t.Helper()
	e := gin.New()
	e.Use(func(c *gin.Context) {
		c.Set(middleware.CtxKeyTenantID, shop)
		c.Set(middleware.CtxKeyShopRole, role)
		c.Set(middleware.CtxKeyIDPSubject, actor)
	})
	handlerai.New(o).RegisterRoutes(e.Group("/api/v1"))
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/v1/ai/customer-memory/forget", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	e.ServeHTTP(w, r)
	if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("want %d got %d", code, w.Code)
	}
	var out map[string]any
	if w.Body.Len() > 0 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal("bad JSON")
	}
	return out
}
func forgetBody(shop, id uuid.UUID) string {
	return fmt.Sprintf(`{"expected_shop_id":"%s","customer_id":"%s","attribute":"payment_method","confirm":"all_versions"}`, shop, id)
}

func TestForgetOwnerGuards(t *testing.T) {
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	audit := &forgetAudit{failAt: 1}
	srv := httptest.NewServer(nil)
	srv.Close()
	client, err := memorusclient.New(memorusclient.Config{BaseURL: srv.URL + "/api/v1", APIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client).WithAudit(audit)
	body := forgetBody(b.shop, b.customer)
	actor := uuid.NewString()
	check := func(body string, status int) { forgetRequest(t, o, b.shop, actor, team.RoleOwner, body, status) }
	check(body, 503)
	o.WithCustomerForget()
	forgetRequest(t, o, b.shop, "", team.RoleOwner, body, 401)
	forgetRequest(t, o, b.shop, actor, team.RoleManager, body, 403)
	check(strings.Replace(body, "all_versions", "latest", 1), 400)
	check(strings.Replace(body, "payment_method", "arbitrary", 1), 400)
	check(body[:len(body)-1]+`,"user_id":"other"}`, 400)
	check(body[:len(body)-1]+`,"attribute":"taste"}`, 400)
	check(strings.Replace(body, `"expected_shop_id":"`+b.shop.String()+`",`, "", 1), 400)
	check(forgetBody(uuid.New(), b.customer), 403)
	if b.reads != 0 {
		t.Fatal("unauthorized lookup")
	}
	other := uuid.New()
	forgetRequest(t, o, other, actor, team.RoleOwner, forgetBody(other, b.customer), 404)
	if len(audit.records) > 0 {
		t.Fatal("out-of-shop request accepted")
	}
	check(body, 503)
	if len(audit.records) != 1 {
		t.Fatal("missing intent")
	}
	out := forgetRequest(t, o, b.shop, actor, team.RoleOwner, body, 502)
	if len(out) != 1 || out["status"] != "unconfirmed" || len(audit.records) != 3 || audit.records[2].Action != "ai.memory.forget_unconfirmed" {
		t.Fatal("lost response must be reconciled")
	}
}

func TestForgetOwnerLive(t *testing.T) {
	key := rand.Text()
	base, stop := memorustest.Starter(t, key)("owner", "")
	defer stop()
	client, err := memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	audit := &forgetAudit{}
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client).WithAudit(audit).WithCustomerForget()
	ctx := context.Background()
	subject := appai.CustomerSubject(b.customer)
	for _, value := range []string{"cash", "card"} {
		if _, err := client.Add(ctx, b.shop.String(), "pays by "+value, map[string]any{"subject_id": subject, "slot": "payment_method", "slot_single": true, "slot_value": value}); err != nil {
			t.Fatal(err)
		}
	}
	actor := uuid.New()
	request := func() map[string]any {
		return forgetRequest(t, o, b.shop, actor.String(), team.RoleOwner, forgetBody(b.shop, b.customer), 200)
	}
	out := request()
	digest, _ := out["receipt_sha256"].(string)
	if out["erased"] != float64(2) || out["audit_recorded"] != true || len(digest) != 64 || len(audit.records) != 2 {
		t.Fatalf("unexpected completion %v", out)
	}
	first, last := audit.records[0], audit.records[1]
	if first.ActorID != actor || first.TenantID != b.shop || first.TargetID != b.customer.String() || first.Payload["request_id"] != last.Payload["request_id"] || last.Payload["receipt_sha256"] != digest {
		t.Fatal("audit scope or receipt mismatch")
	}
	view, err := client.GetScopedObject(ctx, b.shop.String(), subject, nil)
	if err != nil || view.Slot("payment_method") != nil {
		t.Fatal("still visible", err)
	}
	audit.failAt = 4
	out = request()
	if out["erased"] != float64(0) || out["receipt_sha256"] != nil || out["audit_recorded"] != false {
		t.Fatalf("audit failure masked: %v", out)
	}
}
