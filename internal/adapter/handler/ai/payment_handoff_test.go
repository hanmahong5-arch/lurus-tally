package ai_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	handlerai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	repoai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/ai"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

type shopBuyer struct {
	shop, customer uuid.UUID
	reads          int
}

func (b *shopBuyer) MatchCustomersInText(context.Context, uuid.UUID, string) ([]appai.CustomerRef, error) {
	panic("unexpected search")
}
func (b *shopBuyer) ActiveCustomer(_ context.Context, shop, customer uuid.UUID) (bool, error) {
	b.reads++
	return shop == b.shop && customer == b.customer, nil
}

func paymentRequest(t *testing.T, b appai.CustomerResolver, client *memorusclient.Client, enabled bool, shop uuid.UUID, role team.Role, body string, code int, want string) {
	t.Helper()
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client)
	if enabled {
		o.WithPaymentHandoff()
	}
	e := gin.New()
	e.Use(func(c *gin.Context) {
		c.Set(middleware.CtxKeyTenantID, shop)
		if role != "" {
			c.Set(middleware.CtxKeyShopRole, role)
		}
	})
	handlerai.New(o).RegisterRoutes(e.Group("/api/v1"))
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/ai/customer-memory/verify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	e.ServeHTTP(w, req)
	if w.Code != code || w.Body.String() != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected %d %q, got %d %q", code, want, w.Code, w.Body.String())
	}
}

func TestPaymentHandoffGuard(t *testing.T) {
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected remote call") }))
	defer srv.Close()
	client, err := memorusclient.New(memorusclient.Config{BaseURL: srv.URL + "/api/v1", APIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"customer_id":"%s","revision":"%s"}`, b.customer, strings.Repeat("a", 64))
	check := func(shop uuid.UUID, role team.Role, body string, code int) {
		paymentRequest(t, b, client, true, shop, role, body, code, "")
	}
	check(uuid.Nil, team.RoleOwner, body, 401)
	check(b.shop, "", body, 403)
	check(b.shop, team.RoleClerk, body, 403)
	for _, bad := range []string{body + "{}", body[:len(body)-1] + `,"tenant_id":"other"}`, body[:len(body)-1] + `,"revision":"x"}`, strings.Replace(body, "aaaa", "zzzz", 1), strings.Repeat(" ", 1025) + body} {
		check(b.shop, team.RoleOwner, bad, 400)
	}
	paymentRequest(t, b, client, false, b.shop, team.RoleOwner, body, 503, "")
	if b.reads != 0 {
		t.Fatal("rejected request read shop data")
	}
	paymentRequest(t, b, client, true, uuid.New(), team.RoleOwner, body, 200, `{"status":"stale"}`)
	b.customer = uuid.Nil
	paymentRequest(t, b, client, true, b.shop, team.RoleOwner, body, 200, `{"status":"stale"}`)
}

func TestPaymentHandoffLive(t *testing.T) {
	src, dst := rand.Text(), rand.Text()
	base, stop := memorustest.Starter(t, rand.Text())("payment", fmt.Sprintf(`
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
"%[1]s"="sender"
"%[2]s"="tally"
`, src, dst))
	client := func(key string) *memorusclient.Client {
		c, err := memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	sender, tally := client(src), client(dst)
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	shop, subject := b.shop.String(), appai.CustomerSubject(b.customer)
	ctx := context.Background()
	since := time.Now().UTC().Add(-time.Hour)
	record, err := sender.AddWithOptions(ctx, shop, "Customer pays by cash", map[string]any{
		"subject_id": subject, "slot": "payment_method", "slot_single": true, "slot_value": "cash", "tally_tenant_id": shop,
	}, memorusclient.AddOptions{ValidFrom: &since})
	if err != nil || record == nil {
		t.Fatal("write failed", err)
	}
	rev, err := sender.IssueHandoff(ctx, shop, subject, "payment_method", "tally", []string{record.ID})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"customer_id":"%s","revision":"%s"}`, b.customer, rev)
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repoai.NewSQLSaleRepo(db)
	const query = `SELECT EXISTS (SELECT 1 FROM tally.partner WHERE tenant_id=$1 AND id=$2 AND deleted_at IS NULL AND partner_type IN ('customer','both','member'))`
	expect := func(active bool) {
		mock.ExpectQuery(query).WithArgs(b.shop, b.customer).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(active))
	}
	expect(false)
	paymentRequest(t, repo, tally, true, b.shop, team.RoleOwner, body, 200, `{"status":"stale"}`)
	mock.ExpectQuery(query).WithArgs(b.shop, b.customer).WillReturnError(context.DeadlineExceeded)
	paymentRequest(t, repo, tally, true, b.shop, team.RoleOwner, body, 503, "")
	expect(true)
	expect(true)
	expect(true)
	paymentRequest(t, repo, tally, true, b.shop, team.RoleOwner, body, 200, fmt.Sprintf(`{"evidence_ids":["%s"],"status":"supported","value":"cash"}`, record.ID))
	if err := sender.Delete(ctx, record.ID); err != nil {
		t.Fatal(err)
	}
	paymentRequest(t, repo, tally, true, b.shop, team.RoleOwner, body, 200, `{"status":"stale"}`)
	stop()
	paymentRequest(t, repo, tally, true, b.shop, team.RoleOwner, body, 503, "")
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClaimRequiresOwnerScopeAndExplicitOptIn(t *testing.T) {
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected claim") }))
	defer srv.Close()
	client, err := memorusclient.New(memorusclient.Config{BaseURL: srv.URL + "/api/v1", APIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"customer_id":"%s"}`, b.customer)
	for _, tc := range []struct {
		name    string
		role    team.Role
		enabled bool
		payload string
		status  int
	}{
		{"disabled", team.RoleOwner, false, body, 503},
		{"clerk", team.RoleClerk, true, body, 403},
		{"override", team.RoleOwner, true, strings.TrimSuffix(body, "}") + `,"issuer":"other"}`, 400},
		{"duplicate", team.RoleOwner, true, strings.TrimSuffix(body, "}") + "," + body[1:], 400},
		{"inactive", team.RoleOwner, true, fmt.Sprintf(`{"customer_id":"%s"}`, uuid.New()), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(client).WithPaymentHandoff()
			if tc.enabled {
				o.WithPaymentInbox()
			}
			e := gin.New()
			e.Use(func(c *gin.Context) {
				c.Set(middleware.CtxKeyTenantID, b.shop)
				c.Set(middleware.CtxKeyShopRole, tc.role)
			})
			handlerai.New(o).RegisterRoutes(e.Group("/api/v1"))
			w := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/api/v1/ai/customer-memory/claim", strings.NewReader(tc.payload))
			req.Header.Set("Content-Type", "application/json")
			e.ServeHTTP(w, req)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || (w.Code == 200 && w.Body.String() != `{"status":"stale"}`) {
				t.Fatalf("unexpected result %d", w.Code)
			}
		})
	}
}
