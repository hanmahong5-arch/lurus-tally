// Package lifecycle manages the application startup and shutdown sequence.
// App is the dependency injection root: it owns the HTTP server and logger,
// and coordinates ordered start/stop across all subsystems.
package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	handleracct "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/account"
	handlerai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/ai"
	handleraudit "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/audit"
	handlerAuth "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/auth"
	handlerbill "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/bill"
	handlerbilling "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/billing"
	handlercurrency "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/currency"
	handlercust "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/customer"
	handlerdigest "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/digest"
	handlerexport "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/export"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/health"
	handlerhorticulture "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/horticulture"
	handlerimporting "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/importing"
	handlerinvoice "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/invoice"
	handlermetrics "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/metrics"
	handleronboarding "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/onboarding"
	handlerpayment "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/payment"
	handlerprint "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/print"
	handlerprivacy "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/privacy"
	handlerproduct "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/product"
	handlerproject "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/project"
	handlerreplenish "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/replenish"
	handlerreports "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/reports"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/router"
	handlersearch "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/search"
	handlershopify "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/shopify"
	handlerstock "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/stock"
	handlersupp "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/supplier"
	handlerteam "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/team"
	handlertelemetry "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/telemetry"
	handlerunit "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/unit"
	handlerwarehouse "github.com/hanmahong5-arch/lurus-tally/internal/adapter/handler/warehouse"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/middleware"
	adapternats "github.com/hanmahong5-arch/lurus-tally/internal/adapter/nats"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/platform"
	adapterprint "github.com/hanmahong5-arch/lurus-tally/internal/adapter/print"
	repoacct "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/account"
	repoai "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/ai"
	repoaudit "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/audit"
	repoauth "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/auth"
	repobill "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/bill"
	repocurrency "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/currency"
	repocustomer "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/customer"
	repodau "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/dau"
	repodigest "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/digest"
	repoerasure "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/erasure"
	repooutbox "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/event_outbox"
	repohorticulture "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/horticulture"
	repoimporting "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/importing"
	repoinvoice "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/invoice"
	repoonboarding "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/onboarding"
	repopayment "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/payment"
	repoproduct "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/product"
	repoprojectrepo "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/project"
	reporepl "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/replenish"
	reporeports "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/reports"
	reposearch "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/search"
	reposhopify "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/shopify"
	reposku "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/sku"
	repostock "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/stock"
	reposupplier "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/supplier"
	repoteam "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/team"
	repotenant "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/tenant"
	repotodo "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/todo"
	repounit "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/unit"
	repousage "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/usage"
	repousageoutbox "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/usage_report_outbox"
	repowarehouse "github.com/hanmahong5-arch/lurus-tally/internal/adapter/repo/warehouse"
	"github.com/hanmahong5-arch/lurus-tally/internal/adapter/usagereport"
	appacct "github.com/hanmahong5-arch/lurus-tally/internal/app/account"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	appaudit "github.com/hanmahong5-arch/lurus-tally/internal/app/audit"
	appauth "github.com/hanmahong5-arch/lurus-tally/internal/app/auth"
	appbill "github.com/hanmahong5-arch/lurus-tally/internal/app/bill"
	appbilling "github.com/hanmahong5-arch/lurus-tally/internal/app/billing"
	appcurrency "github.com/hanmahong5-arch/lurus-tally/internal/app/currency"
	appcust "github.com/hanmahong5-arch/lurus-tally/internal/app/customer"
	appdigest "github.com/hanmahong5-arch/lurus-tally/internal/app/digest"
	appentitlement "github.com/hanmahong5-arch/lurus-tally/internal/app/entitlement"
	apperasure "github.com/hanmahong5-arch/lurus-tally/internal/app/erasure"
	appexport "github.com/hanmahong5-arch/lurus-tally/internal/app/export"
	apphorticulture "github.com/hanmahong5-arch/lurus-tally/internal/app/horticulture"
	appimporting "github.com/hanmahong5-arch/lurus-tally/internal/app/importing"
	appinvoice "github.com/hanmahong5-arch/lurus-tally/internal/app/invoice"
	apppayment "github.com/hanmahong5-arch/lurus-tally/internal/app/payment"
	appprint "github.com/hanmahong5-arch/lurus-tally/internal/app/print"
	appproduct "github.com/hanmahong5-arch/lurus-tally/internal/app/product"
	appprojectuc "github.com/hanmahong5-arch/lurus-tally/internal/app/project"
	appreplenish "github.com/hanmahong5-arch/lurus-tally/internal/app/replenish"
	appreports "github.com/hanmahong5-arch/lurus-tally/internal/app/reports"
	appsearch "github.com/hanmahong5-arch/lurus-tally/internal/app/search"
	appshopify "github.com/hanmahong5-arch/lurus-tally/internal/app/shopify"
	appstock "github.com/hanmahong5-arch/lurus-tally/internal/app/stock"
	appsupp "github.com/hanmahong5-arch/lurus-tally/internal/app/supplier"
	appteam "github.com/hanmahong5-arch/lurus-tally/internal/app/team"
	apptenant "github.com/hanmahong5-arch/lurus-tally/internal/app/tenant"
	apptodo "github.com/hanmahong5-arch/lurus-tally/internal/app/todo"
	appunit "github.com/hanmahong5-arch/lurus-tally/internal/app/unit"
	appwarehouse "github.com/hanmahong5-arch/lurus-tally/internal/app/warehouse"
	domainauth "github.com/hanmahong5-arch/lurus-tally/internal/domain/auth"
	domainteam "github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/config"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/llmclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/llmgateway"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/logger"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	_ "github.com/jackc/pgx/v5/stdlib" // pgx driver for database/sql
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

// Connection-pool ceilings. Sized for a single 18200 pod against a Postgres
// with the default max_connections=100: 50 open leaves headroom for migrations,
// the outbox/audit workers, and operator psql sessions. Because TenantDB pins a
// connection for the request's duration, max-open also caps concurrent
// tenant-scoped requests; excess requests queue on the pool rather than failing.
const (
	dbMaxOpenConns    = 50
	dbMaxIdleConns    = 25
	dbConnMaxLifetime = 30 * time.Minute
	dbConnMaxIdleTime = 5 * time.Minute
)

// App is the application root. It holds all wired dependencies and manages
// the HTTP server lifecycle. No global variables; all state lives here.
type App struct {
	cfg            *config.Config
	log            *slog.Logger
	engine         *gin.Engine
	srv            *http.Server
	db             *sql.DB
	stopOutbox     context.CancelFunc // cancels the outbox worker goroutine on Stop
	stopUsageRetry context.CancelFunc // cancels the usage durable-retry worker on Stop
	auditSub       *adapternats.AuditSubscriber
	usageReporter  *usagereport.Reporter // nil when AI or platform integration is off
	// startBG launches outbox + audit subscribers. Called from Start() AFTER
	// migrations so a fresh DB never races the drain poll against missing tables.
	startBG func()
}

// NewApp wires all dependencies together and returns a ready-to-start App.
// Call Start to begin serving HTTP traffic and Stop to drain and close the server.
func NewApp(cfg *config.Config) (*App, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config must not be nil")
	}

	if cfg.GinMode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}

	l := logger.New(cfg.LogLevel, "lurus-tally", cfg.ServiceVersion, nil)

	// Open shared database connection pool.
	db, err := sql.Open("pgx", cfg.DatabaseDSN)
	if err != nil {
		return nil, fmt.Errorf("lifecycle: cannot open database: %w; check DATABASE_DSN", err)
	}
	// Bound the pool. middleware.TenantDB pins one connection for the whole
	// request (to carry app.tenant_id for the RLS backstop), so an unbounded
	// pool could open a connection per in-flight request and exhaust Postgres's
	// max_connections. These ceilings cap concurrency and recycle connections so
	// a leaked GUC can never outlive ConnMaxLifetime.
	db.SetMaxOpenConns(dbMaxOpenConns)
	db.SetMaxIdleConns(dbMaxIdleConns)
	db.SetConnMaxLifetime(dbConnMaxLifetime)
	db.SetConnMaxIdleTime(dbConnMaxIdleTime)

	// Wire product use cases.
	productRepo := repoproduct.New(db)
	skuRepo := reposku.New(db)
	productCreateUC := appproduct.NewCreateUseCase(productRepo).WithPriceWriter(skuRepo).WithTx(skuRepo)
	productUpdateUC := appproduct.NewUpdateUseCase(productRepo).WithPriceWriter(skuRepo).WithTx(skuRepo)
	productHandler := handlerproduct.New(
		productCreateUC,
		appproduct.NewListUseCase(productRepo),
		appproduct.NewGetUseCase(productRepo),
		productUpdateUC,
		appproduct.NewDeleteUseCase(productRepo),
		appproduct.NewRestoreUseCase(productRepo),
	).WithPriceLookup(skuRepo) // retail_price on product rows feeds the POS cart

	// Wire unit use cases.
	unitRepo := repounit.New(db)
	unitHandler := handlerunit.New(
		appunit.NewCreateUseCase(unitRepo),
		appunit.NewListUseCase(unitRepo),
		appunit.NewDeleteUseCase(unitRepo),
	).WithProductUnits(unitRepo)

	// Wire tenant onboarding store. The BootstrapStore wraps *sql.DB and
	// provides the atomic tenant+mapping+profile creation needed for first
	// login. Both ChooseProfileUseCase and GetMeUseCase share this store.
	tenantStore := repotenant.NewSQLBootstrapStore(db)

	// Build the platform client up front so the same client serves both
	// ChooseProfile (account provisioning) and the billing handler. Empty
	// PLATFORM_INTERNAL_KEY → nil client → both code paths degrade gracefully.
	var platClient *platform.Client
	if cfg.PlatformInternalKey != "" && cfg.PlatformBaseURL == "" {
		l.Warn("platform integration disabled (PLATFORM_INTERNAL_KEY set but PLATFORM_BASE_URL empty)")
	} else if cfg.PlatformInternalKey != "" {
		pc, perr := platform.New(platform.Config{
			BaseURL: cfg.PlatformBaseURL,
			APIKey:  cfg.PlatformInternalKey,
		})
		if perr != nil {
			return nil, fmt.Errorf("lifecycle: cannot init platform client: %w", perr)
		}
		platClient = pc
		l.Info("platform client initialised",
			slog.String("platform_url", cfg.PlatformBaseURL))
	} else {
		l.Warn("platform integration disabled (PLATFORM_INTERNAL_KEY not set)")
	}

	// Plan quota guard (members / SKUs / warehouses). PLAN_LIMITS=off|shadow|enforce;
	// needs the platform client to read the plan's limits, so without it there is no guard.
	planMode := appentitlement.ParseMode(cfg.PlanLimits)
	var planGuard *appentitlement.Guard
	if platClient != nil && planMode != appentitlement.ModeOff {
		planGuard = appentitlement.NewGuard(
			appentitlement.NewService(repotenant.NewTenantRepo(db), platClient, l),
			planMode, repousage.New(db), l)
		productCreateUC.WithPlanGuard(planGuard)
		productUpdateUC.WithPlanGuard(planGuard)
	}
	l.Info("plan limits: " + string(planMode))

	// Wire NATS publisher + notification client. When NATS_URL is empty or
	// unreachable, NoOpFallback keeps the service bootable in dev.
	natsNoOp := cfg.NATSURL == ""
	natsPub, natsPubErr := adapternats.NewPublisher(adapternats.Config{
		URL:          cfg.NATSURL,
		NoOpFallback: natsNoOp,
	})
	if natsPubErr != nil {
		// NATS is non-critical — degrade to noop and log the failure.
		l.Warn("NATS publisher unavailable, falling back to noop",
			slog.String("nats_url", cfg.NATSURL),
			slog.String("error", natsPubErr.Error()))
		natsPub, _ = adapternats.NewPublisher(adapternats.Config{NoOpFallback: true})
	}
	notifyMode := "nats"
	if natsNoOp {
		notifyMode = "noop"
	}
	notifyClient := platform.NewNotificationClient(platform.NotificationConfig{
		NATSPublisher: natsPub,
		NotifyURL:     cfg.PlatformNotifyURL,
		APIKey:        cfg.PlatformInternalKey,
	})
	l.Info("notification: enabled", slog.String("mode", notifyMode))
	_ = notifyClient // capability ready; business events wired in subsequent stories

	// Wire account-center (Phase 3): user_session + account_audit_log + user_profile.
	// All three share a single repo pool against the shared *sql.DB.
	acctSessionRepo := repoacct.NewSessionRepo(db)
	acctAuditRepo := repoacct.NewAuditRepo(db)
	acctProfileRepo := repoacct.NewProfileRepo(db)

	acctListSessions := appacct.NewListSessions(acctSessionRepo)
	acctRevokeSession := appacct.NewRevokeSession(acctSessionRepo)
	acctRecordSession := appacct.NewRecordSession(acctSessionRepo)
	acctAppendAudit := appacct.NewAppendAuditLog(acctAuditRepo)
	acctListAudit := appacct.NewListAuditLog(acctAuditRepo)
	acctGetProfile := appacct.NewGetProfile(acctProfileRepo)
	acctUpdateProfile := appacct.NewUpdateProfile(acctProfileRepo)
	acctSetAvatar := appacct.NewSetAvatar(acctProfileRepo)
	acctGetAvatar := appacct.NewGetAvatar(acctProfileRepo)

	accountHandler := handleracct.New(
		acctListSessions,
		acctRevokeSession,
		acctListAudit,
		acctGetProfile,
		acctUpdateProfile,
		acctSetAvatar,
		acctGetAvatar,
	)
	// Cloud receipt printer (Feie). No FEIE_USER/FEIE_UKEY -> nil: till prints through the browser.
	cloudPrinter, err := adapterprint.NewPrinter(adapterprint.Config{User: cfg.FeieUser, UKey: cfg.FeieUKey, APIURL: cfg.FeieAPIURL})
	if err != nil {
		return nil, fmt.Errorf("cloud-print: %w", err)
	}
	var printBinder appacct.PrinterBinder
	if cloudPrinter != nil {
		printBinder = cloudPrinter
		l.Info("cloud-print: enabled")
	} else {
		l.Info("cloud-print: disabled (FEIE_USER/FEIE_UKEY not set)")
	}
	acctPrintRepo := repoacct.NewPrintSettingsRepo(db)
	accountHandler.WithPrintSettings(appacct.NewGetPrintSettings(acctPrintRepo), appacct.NewPutPrintSettings(acctPrintRepo).WithBinder(printBinder))
	accountHandler.WithCashierMode(appacct.NewGetCashierMode(acctPrintRepo), appacct.NewSetCashierMode(acctPrintRepo))

	// Shop team (members, roles, invites). Membership truth is the platform
	// organization behind each shop: the real client when the platform internal
	// key is configured, the local stand-in only under explicit TALLY_DEV_MODE,
	// otherwise no client and the team endpoints answer 503 (everything else is
	// unaffected). Role resolution then falls back to the stored role.
	var teamOrg appteam.OrgClient
	var teamAccounts appteam.AccountResolver
	switch {
	case platClient != nil:
		teamOrg = platform.NewOrgClient(platClient)
		teamAccounts = platform.NewAccountResolver(platClient)
		l.Info("team: enabled (mode=platform)")
	case cfg.DevMode:
		devOrg, derr := platform.NewDevOrgClient(db, true)
		if derr != nil {
			return nil, fmt.Errorf("lifecycle: cannot init dev team stand-in: %w", derr)
		}
		teamOrg, teamAccounts = devOrg, devOrg
		l.Warn("team: enabled (mode=dev-local) — local stand-in for platform organizations, never prod")
	default:
		l.Warn("team: disabled (PLATFORM_INTERNAL_KEY not set); team endpoints return 503")
	}
	teamSvc := appteam.NewService(repoteam.New(db), teamOrg, teamAccounts, l)
	if planGuard != nil {
		teamSvc.WithPlanGuard(planGuard)
	}

	authHandler := handlerAuth.New(
		apptenant.NewChooseProfileUseCase(tenantStore, platClient, l).WithOrgProvisioner(teamSvc),
		apptenant.NewGetMeUseCase(tenantStore).WithProfileGetter(acctGetProfile).WithRoleResolver(teamSvc).WithShopNamer(teamSvc),
	).WithTeam(handlerteam.New(teamSvc))

	// Wire transactional outbox store. Shared between the use case (Enqueue) and
	// the background drain worker. Using the same *sql.DB pool is safe — Enqueue
	// participates in the caller's tx, while Drain opens its own tx per poll.
	outboxStore := repooutbox.New(db)

	// Wire stock use cases. MVP: single WAC calculator (FIFO routing per-tenant
	// is deferred to V1.5 — a calculator factory keyed on profile.InventoryMethod()
	// will be invoked inside the use case).
	stockRepo := repostock.New(db)
	stockCalculator := appstock.NewCalculator(nil, stockRepo) // nil profile → WAC default
	recordMovementUC := appstock.NewRecordMovementUseCase(stockRepo, stockCalculator, outboxStore, l)
	stockHandler := handlerstock.New(
		recordMovementUC,
		appstock.NewGetSnapshotUseCase(stockRepo),
		appstock.NewListSnapshotsUseCase(stockRepo),
		appstock.NewListMovementsUseCase(stockRepo),
		// Low-stock alert = products at/below their auto-computed reorder point,
		// reusing the replenish engine's learned demand + lead-time intelligence
		// (zero-config). Same tenant-pinned RLS access as /replenish/suggestions.
		appreplenish.NewListLowStockUseCase(reporepl.NewSQLSuggestionRepo(db)),
	).WithAdjust(appstock.NewAdjustUseCase(stockRepo, recordMovementUC)).
		WithSetSafetyQty(appstock.NewSetSafetyQtyUseCase(stockRepo, repowarehouse.New(db))).
		WithProductNames(stockRepo) // stock count + safety-qty override; names the unpriced products in a clerk's refusal

	// Bulk product import (POST /products/import): product + default SKU + barcode + opening
	// stock per row in one transaction. The route rides the stock handler's router group so
	// router.New keeps its signature; it still passes auth, tenant-DB and idempotency middleware.
	productImportUC := appproduct.NewImportUseCase(
		appproduct.NewCreateUseCase(productRepo).WithPriceWriter(skuRepo).WithTx(skuRepo),
		productRepo,
		importUnits{repo: unitRepo},
		importWarehouses{repo: repowarehouse.New(db)},
		importOpeningStock{uc: recordMovementUC},
		skuRepo,
	)
	if planGuard != nil {
		productImportUC.WithPlanGuard(planGuard)
	}
	productHandler.WithImporter(productImportUC)
	stockHandler.WithExtraRoutes(productHandler.RegisterImportRoutes)

	// Wire bill use cases (Story 6.1: purchase receipt baseline).
	billRepo := repobill.New(db)
	// Cloud receipt printing: POST /print/receipts + /tenant/printer/{status,test} ride the stock
	// handler's router group (auth, tenant-DB, permission middleware) so router.New keeps its signature.
	printUC := appprint.New(billRepo, stockRepo, appacct.NewGetPrintSettings(acctPrintRepo), cloudPrinter).
		WithReceiptExtras(repopayment.New(db), repoteam.New(db))
	stockHandler.WithExtraRoutes(handlerprint.New(printUC).RegisterRoutes)
	paymentRepo := repopayment.New(db)
	billHandler := handlerbill.New(
		appbill.NewCreatePurchaseDraftUseCase(billRepo),
		appbill.NewUpdatePurchaseDraftUseCase(billRepo).WithUnitRepo(unitRepo),
		appbill.NewApprovePurchaseUseCase(billRepo, recordMovementUC, unitRepo).WithPayments(paymentRepo),
		appbill.NewCancelPurchaseUseCase(billRepo),
		appbill.NewListPurchasesUseCase(billRepo),
		appbill.NewGetPurchaseUseCase(billRepo),
		appbill.NewRestorePurchaseUseCase(billRepo),
	).WithReceivables(appbill.NewReceivablesUseCase(billRepo)).
		WithPurchaseReturn(appbill.NewPurchaseReturnUseCase(billRepo, recordMovementUC).WithUnitRepo(unitRepo).WithPayments(paymentRepo)).
		WithLastPrices(appbill.NewLastPricesUseCase(billRepo).WithDefaultPrices(skuRepo)).
		WithProductNames(stockRepo) // names the products in a 422 zero_price_lines refusal

	// Wire currency use cases (Story 9.1: multi-currency + manual exchange rate entry).
	currencyRepo := repocurrency.New(db)
	currencyHandler := handlercurrency.New(
		appcurrency.NewListCurrenciesUseCase(currencyRepo),
		appcurrency.NewGetRateUseCase(currencyRepo),
		appcurrency.NewCreateRateUseCase(currencyRepo),
		appcurrency.NewListRateHistoryUseCase(currencyRepo),
	)

	// Wire sale + payment use cases (Story 7.1: sales shipment + POS checkout).
	approveSaleUC := appbill.NewApproveSaleUseCase(billRepo, recordMovementUC, unitRepo, paymentRepo)
	quickCheckoutUC := appbill.NewQuickCheckoutUseCase(billRepo, approveSaleUC)
	recordPaymentUC := apppayment.NewRecordPaymentUseCase(billRepo, paymentRepo)
	listPaymentsUC := apppayment.NewListPaymentsUseCase(paymentRepo)

	saleReturnUC := appbill.NewReturnSaleUseCase(
		billRepo,
		appbill.NewCreateReturnBillUseCase(billRepo).WithUnitRepo(unitRepo),
		appbill.NewApproveReturnBillUseCase(billRepo, recordMovementUC).WithUnitRepo(unitRepo),
	).WithUnitRepo(unitRepo)
	saleHandler := handlerbill.NewSaleHandler(
		appbill.NewCreateSaleUseCase(billRepo),
		approveSaleUC,
		appbill.NewCancelPurchaseUseCase(billRepo),
		appbill.NewListPurchasesUseCase(billRepo),
		billRepo,
		quickCheckoutUC,
		listPaymentsUC,
	).WithReturn(saleReturnUC).WithRefunds(appbill.NewSaleRefundUseCase(billRepo, saleReturnUC, paymentRepo)).
		WithMemberNames(repoteam.New(db))
	paymentHandler := handlerpayment.New(recordPaymentUC, listPaymentsUC).
		WithReceipts(apppayment.NewReceiptUseCase(billRepo, billRepo, paymentRepo), apppayment.NewStatementUseCase(billRepo))

	// Wire billing → platform integration. Uses the same platClient already
	// built above for account provisioning. nil client → 501 on /billing/*.
	subLock := buildSubscriptionLock(cfg.DevMode, platClient, db)
	// The handler is always mounted: /subscription/state must answer without a
	// platform (never locked); the platform-backed routes answer 501 until it is wired.
	billingHandler := handlerbilling.New(handlerbilling.UnconfiguredSubscribe{}, handlerbilling.UnconfiguredOverview{}, handlerbilling.UnconfiguredOrderStatus{}).WithLock(subLock)
	if platClient != nil {
		// Billing is per-tenant: the plan lives on tenant.platform_account_id,
		// the same pin the entitlement gate and usage reporter resolve through.
		billingStore := billingTenantStore{SQLBootstrapStore: tenantStore, TenantRepo: repotenant.NewTenantRepo(db)}
		billingHandler = handlerbilling.New(
			appbilling.NewSubscribeUseCase(platClient, billingStore),
			appbilling.NewOverviewUseCase(platClient, billingStore),
			appbilling.NewOrderStatusUseCase(platClient, billingStore),
		).WithLock(subLock)
		l.Info("billing integration enabled")
	}

	if planGuard != nil {
		billingHandler = billingHandler.WithLimits(planGuard)
	}

	// Hoisted Redis client. Per-user DAU counting, the idempotency dedup layer,
	// and the AI plan store all share one connection. Created whenever REDIS_URL
	// is set (it is a required config field in production); nil only in degraded
	// dev/test configs where REDIS_URL is blank — in that case DAU, idempotency,
	// and AI all degrade gracefully rather than failing boot.
	var rdb *redis.Client
	if cfg.RedisURL != "" {
		rdbOpts, rerr := redis.ParseURL(cfg.RedisURL)
		if rerr != nil {
			return nil, fmt.Errorf("lifecycle: cannot parse REDIS_URL: %w; check REDIS_URL", rerr)
		}
		rdb = redis.NewClient(rdbOpts)
	}

	// Wire AI assistant. Requires NEWAPI_API_KEY; when absent, AI routes return 503 ai_not_configured.
	// The AI plan store reuses the hoisted Redis client above.
	var aiHandler *handlerai.Handler
	var usageReporter *usagereport.Reporter
	var usageRetryCancel context.CancelFunc // cancels the usage durable-retry worker on Stop
	llmgateway.SetModelPrices(cfg.LLMModelPricesCNY)
	// The model name has no built-in default: key set but model unset stays off.
	if cfg.NewAPIKey != "" && cfg.DefaultAIModel != "" && cfg.NewAPIBaseURL == "" {
		l.Warn("AI assistant disabled (NEWAPI_API_KEY set but NEWAPI_BASE_URL empty)")
	} else if cfg.NewAPIKey != "" && cfg.DefaultAIModel != "" {
		if rdb == nil {
			return nil, fmt.Errorf("lifecycle: AI assistant requires REDIS_URL (NEWAPI_API_KEY is set but Redis is unavailable)")
		}
		planTTL := time.Duration(cfg.AIPlanTTLSeconds) * time.Second
		planStore := repoai.New(repoai.NewGoRedisAdapter(rdb), planTTL)

		llmClient, lerr := llmclient.New(llmclient.Config{
			BaseURL:      cfg.NewAPIBaseURL,
			APIKey:       cfg.NewAPIKey,
			DefaultModel: cfg.DefaultAIModel,
		})
		if lerr != nil {
			return nil, fmt.Errorf("lifecycle: cannot init LLM client: %w", lerr)
		}

		aiProductRepo := repoai.NewSQLProductRepo(db)
		aiSaleRepo := repoai.NewSQLSaleRepo(db)
		registry := appai.NewRegistry(
			aiProductRepo,
			repoai.NewSQLStockRepo(db),
			aiSaleRepo,
			repoai.NewSQLExchangeRateRepo(db),
		)
		orchestrator := appai.NewOrchestrator(llmClient, registry, planStore, cfg.DefaultAIModel)
		// Per-task model routing (AI_MODEL_CHAT / AI_MODEL_EXTRACT). Both unset
		// → nil-equivalent router → every task uses DefaultAIModel as before.
		if modelRouter := llmclient.NewRouter(map[llmclient.Task]string{
			llmclient.TaskChat:    cfg.AIModelChat,
			llmclient.TaskExtract: cfg.AIModelExtract,
		}); modelRouter.Configured() {
			orchestrator.WithModelRouter(modelRouter)
			chatModel := cfg.AIModelChat
			if chatModel == "" {
				chatModel = cfg.DefaultAIModel
			}
			l.Info("AI model routing enabled", slog.String("chat", chatModel))
			// Dictated purchase drafts are cross-checked against a second,
			// schema-bound reading on the extract model.
			if cfg.AIModelExtract != "" {
				orchestrator.WithExtractor(appai.NewExtractor(llmClient, modelRouter, cfg.DefaultAIModel))
				l.Info("AI draft cross-check enabled", slog.String("extract", cfg.AIModelExtract))
			}
		}
		// Attribute AI-drawer memories to the customer a message names, so
		// recall about one customer never carries another's notes.
		orchestrator.WithCustomerResolver(aiSaleRepo)

		// Wire the plan executor so confirming an AI plan performs real side
		// effects (PO draft / price change / stock adjust) instead of a no-op.
		executor := buildPlanExecutor(db, billRepo, recordMovementUC, aiProductRepo)
		// Attach price-before snapshot so price_change plans can be undone within 30 s.
		executor.WithPriceSnapshot(buildPriceCapturerAdapter(db), newAIPriceSnapshotStore(rdb))
		orchestrator.WithExecutor(executor)
		// Audit every AI plan execution into the account activity log (red-line:
		// each AI write must be auditable).
		orchestrator.WithAudit(newAIAuditWriter(acctAuditRepo, l))

		// Wire memorus memory client when both env vars are set.
		// Returns (nil, nil) when either is empty — orchestrator degrades gracefully.
		if cfg.MemoryAPIKey != "" {
			memClient, merr := memorusclient.New(memorusclient.Config{
				JSONSearch: cfg.MemoryJSONSearch,
				BaseURL:    cfg.MemoryBaseURL,
				APIKey:     cfg.MemoryAPIKey,
			})
			if merr != nil {
				return nil, fmt.Errorf("lifecycle: cannot init memorus client: %w", merr)
			}
			if memClient != nil {
				orchestrator.WithMemory(memClient)
				if cfg.MemoryReview {
					orchestrator.WithCustomerReview(teamSvc.CurrentOwner)
					if cfg.MemoryCorrect {
						orchestrator.WithCustomerCorrect()
					}
				}
				if cfg.MemoryForget {
					orchestrator.WithCustomerForget()
				}
				if cfg.MemoryHandoff {
					orchestrator.WithPaymentHandoff()
					if cfg.MemoryInbox {
						orchestrator.WithPaymentInbox()
					}
				}
				l.Info("memorus memory enabled",
					slog.String("memorus_url", cfg.MemoryBaseURL))
			}
		} else {
			l.Info("memorus: disabled (MEMORUS_API_KEY not set)")
		}

		// Per-tenant LLM rate limiter (W0.A5). Backed by the AI Redis client we
		// already opened; degrades open on Redis failure. Limit/window are
		// hard-coded for now — operator override via cfg lands once a clear
		// per-tier budget surface exists.
		var limiterStore llmgateway.RedisIncrer
		if rdb != nil {
			limiterStore = newRedisLimiterAdapter(rdb)
		}
		limiter := llmgateway.NewRateLimiter(
			limiterStore,
			llmgateway.DefaultRateLimit,
			llmgateway.DefaultRateWindow,
		)
		reverter := buildReverter(db, repostock.New(db), recordMovementUC, planStore, rdb)
		aiHandler = handlerai.NewWithLimiter(orchestrator, limiter).WithReverter(reverter)
		// Gate the AI assistant on the `ai_assistant` plan entitlement so free
		// accounts cannot spend LLM budget reserved for paid tiers. Only when
		// platform is wired — otherwise the gate fails open anyway, so skip.
		if platClient != nil {
			// Tenant-keyed: tally's plan is per-tenant (the bootstrap owner's
			// account, migration 000051), so resolve via tenant->account — the same
			// mapping the usage reporter uses — not per-user sub. This makes the gate
			// correct for non-owner members and PAT/automation callers too.
			entSvc := appentitlement.NewService(repotenant.NewTenantRepo(db), platClient, l)
			aiHandler = aiHandler.WithEntitlementGate(middleware.RequireEntitlementCode(entSvc, "ai_assistant", handlerai.ErrCodeNotEntitled))
		}
		// Attach LLM span tracer (env LANGFUSE_* → OTLP exporter; missing → no-op).
		WireTracer(orchestrator, BuildTracer(cfg))

		// Unified-billing Wave 2 (shadow): fan LLM token usage out to platform's
		// metering ingest. Only when platform is wired — without a key the
		// reporter has nowhere to post, so we leave the sink unset and the AI
		// path is unchanged. The reporter is fail-open: a platform outage or an
		// unprovisioned tenant never blocks or errors a chat response.
		if platClient != nil {
			usageOutboxStore := repousageoutbox.New(db)
			usageReporter = usagereport.New(
				platClient,
				repotenant.NewTenantRepo(db),
				usagereport.Config{Logger: l, Store: usageOutboxStore},
			)
			usageReporter.Start()
			llmgateway.SetUsageSink(usageReporter)

			// Durable-retry worker: re-resolves the account + re-POSTs queued
			// usage events, so an unprovisioned-tenant / platform-down drop is
			// back-reported instead of lost. Cancelled by Stop().
			var usageRetryCtx context.Context
			usageRetryCtx, usageRetryCancel = context.WithCancel(context.Background())
			go usagereport.NewRetryWorker(
				usageOutboxStore, platClient, repotenant.NewTenantRepo(db),
				usagereport.Config{Logger: l},
			).Run(usageRetryCtx)

			l.Info("LLM usage reporter enabled (unified-billing shadow, durable retry)",
				slog.String("product_id", usagereport.ProductID))
		}

		l.Info("AI assistant enabled",
			slog.String("model", cfg.DefaultAIModel),
			slog.String("newapi_url", cfg.NewAPIBaseURL),
			slog.Int("llm_rate_limit_per_min", limiter.Limit()))
	} else {
		l.Warn("AI assistant disabled (NEWAPI_API_KEY or DEFAULT_AI_MODEL not set)")
	}

	// Build AuthMiddleware when OIDC_ISSUER is set. In dev it can be empty;
	// the router will then leave /api/v1 unauthenticated and handlers will
	// surface 401 on identity-required calls.
	var authMW gin.HandlerFunc
	if cfg.OIDCIssuer != "" {
		issuer := config.NormalizeIssuer(cfg.OIDCIssuer)
		// jwksURL is the OIDC JWKS endpoint. Canonically this should come from
		// <issuer>/.well-known/openid-configuration discovery (jwks_uri); we
		// keep it as a configurable path (OIDC_JWKS_PATH, default below) instead
		// of a synchronous discovery fetch so boot stays offline-safe and the
		// integration harness (which boots against an unreachable dummy issuer
		// but only exercises the PAT path) doesn't block. See config.OIDCJWKSPath.
		jwksURL := strings.TrimRight(issuer, "/") + cfg.OIDCJWKSPath
		// Resolve tenant_id from user_identity_mapping for already-onboarded
		// users. uuid.Nil is returned for first-time users (no mapping yet) —
		// in that case the middleware lets the request through and only
		// /me + /tenant/profile work; business handlers will return 401.
		tenantLookup := func(ctx context.Context, sub string) (uuid.UUID, error) {
			mapping, err := tenantStore.GetMappingBySub(ctx, sub)
			if err != nil {
				return uuid.Nil, err
			}
			if mapping == nil {
				return uuid.Nil, nil
			}
			return mapping.TenantID, nil
		}
		// PAT resolver — short-circuits before JWT path when bearer starts
		// with tally_pat_. See domain/auth and migration 000031.
		patRepo := repoauth.New(db)
		patResolver := func(ctx context.Context, bearer string) (uuid.UUID, error) {
			prefix, secret, ok := domainauth.ParseBearer(bearer)
			if !ok {
				return uuid.Nil, middleware.ErrInvalidPAT
			}
			pat, err := patRepo.GetByPrefix(ctx, prefix)
			if err != nil {
				if errors.Is(err, appauth.ErrNotFound) {
					return uuid.Nil, middleware.ErrInvalidPAT
				}
				return uuid.Nil, err
			}
			if !domainauth.Verify(prefix, secret, pat.Hash) {
				return uuid.Nil, middleware.ErrInvalidPAT
			}
			if !pat.IsActive(time.Now()) {
				return uuid.Nil, middleware.ErrInvalidPAT
			}
			// Best-effort last_used_at touch — don't block the request, don't
			// fail the auth on a transient DB hiccup. Detached context so the
			// goroutine survives request cancellation.
			go func(id uuid.UUID) {
				bg, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := patRepo.TouchLastUsed(bg, id); err != nil {
					slog.Debug("auth: touch last_used_at failed", slog.Any("error", err))
				}
			}(pat.ID)
			return pat.TenantID, nil
		}

		authMW = middleware.NewAuthMiddleware(jwksURL, issuer, cfg.OIDCAudience, tenantLookup, patResolver)
		l.Info("auth middleware enabled",
			slog.String("issuer", issuer),
			slog.String("jwks_url", jwksURL))

		// Chain session-record after auth so every authenticated request
		// upserts a tally.user_session row. Best-effort: a session repo
		// hiccup must not interrupt the request path (recorder swallows err).
		sessionMW := middleware.SessionRecord(acctRecordSession.Execute)
		baseAuthMW := authMW
		authMW = func(c *gin.Context) {
			baseAuthMW(c)
			if c.IsAborted() {
				return
			}
			sessionMW(c)
		}
	} else {
		// Dev mode: config.Load rejects an empty OIDC_ISSUER unless
		// TALLY_DEV_MODE=true, so reaching this branch means dev is explicitly on.
		// Inject identity from trusted headers (X-IDP-Subject / X-Email /
		// X-Display-Name / X-Tenant-ID) so EVERY handler reading
		// middleware.GetIDPSubject / GetTenantID works consistently — previously
		// only the billing handler's ad-hoc callerSub() honoured the header, so
		// /tenant/profile (ChooseProfile) and other setup endpoints 401'd in dev,
		// making first-time onboarding impossible to exercise locally.
		// NEVER reachable in prod (OIDC_ISSUER is always set there).
		l.Warn("auth middleware: DEV header-injection mode (X-IDP-Subject / X-Tenant-ID trusted) — local only, never prod")
		authMW = func(c *gin.Context) {
			if sub := c.GetHeader("X-IDP-Subject"); sub != "" {
				c.Set(middleware.CtxKeyIDPSubject, sub)
			}
			if email := c.GetHeader("X-Email"); email != "" {
				c.Set(middleware.CtxKeyEmail, email)
			}
			if name := c.GetHeader("X-Display-Name"); name != "" {
				c.Set(middleware.CtxKeyDisplayName, name)
			}
			var tenantID uuid.UUID
			if tid := c.GetHeader("X-Tenant-ID"); tid != "" {
				if parsed, err := uuid.Parse(tid); err == nil {
					tenantID = parsed
				}
			}
			// No explicit tenant header: resolve via the same user_identity_mapping
			// lookup the real middleware uses, so onboarded dev users get their
			// tenant_id without having to pass it on every call.
			if tenantID == uuid.Nil {
				if sub := c.GetHeader("X-IDP-Subject"); sub != "" {
					if m, err := tenantStore.GetMappingBySub(c.Request.Context(), sub); err == nil && m != nil {
						tenantID = m.TenantID
					}
				}
			}
			if tenantID != uuid.Nil {
				c.Set(middleware.CtxKeyTenantID, tenantID)
			}
			c.Next()
		}
	}

	// Wire horticulture nursery dictionary (Story 28.1).
	dictRepo := repohorticulture.New(db)
	dictHandler := handlerhorticulture.NewDictHandler(
		apphorticulture.NewCreateUseCase(dictRepo),
		apphorticulture.NewGetByIDUseCase(dictRepo),
		apphorticulture.NewListUseCase(dictRepo),
		apphorticulture.NewUpdateUseCase(dictRepo),
		apphorticulture.NewDeleteUseCase(dictRepo),
		apphorticulture.NewRestoreUseCase(dictRepo),
	)

	// Wire project CRUD (Story 28.2).
	projectRepo := repoprojectrepo.New(db)
	projectHandler := handlerproject.NewProjectHandler(
		appprojectuc.NewCreateUseCase(projectRepo),
		appprojectuc.NewGetByIDUseCase(projectRepo),
		appprojectuc.NewListUseCase(projectRepo),
		appprojectuc.NewUpdateUseCase(projectRepo),
		appprojectuc.NewDeleteUseCase(projectRepo),
		appprojectuc.NewRestoreUseCase(projectRepo),
	)

	// Wire supplier CRUD (W3.D1).
	suppRepo := reposupplier.New(db)
	supplierHandler := handlersupp.New(
		appsupp.NewCreateUseCase(suppRepo),
		appsupp.NewGetByIDUseCase(suppRepo),
		appsupp.NewListUseCase(suppRepo),
		appsupp.NewUpdateUseCase(suppRepo),
		appsupp.NewDeleteUseCase(suppRepo),
		appsupp.NewRestoreUseCase(suppRepo),
	).WithImporter(appsupp.NewImportUseCase(suppRepo, appsupp.NewCreateUseCase(suppRepo)))

	// Wire customer CRUD (rows of tally.partner, partner_type='customer').
	custRepo := repocustomer.New(db)
	customerHandler := handlercust.New(
		appcust.NewCreateUseCase(custRepo),
		appcust.NewGetByIDUseCase(custRepo),
		appcust.NewListUseCase(custRepo),
		appcust.NewUpdateUseCase(custRepo),
		appcust.NewDeleteUseCase(custRepo),
		appcust.NewRestoreUseCase(custRepo),
	).WithImporter(appcust.NewImportUseCase(custRepo, appcust.NewCreateUseCase(custRepo)))

	// Wire the invoice registry (offline-issued tax invoices linked to approved bills).
	invRepo := repoinvoice.New(db)
	invoiceHandler := handlerinvoice.New(
		appinvoice.NewCreateUseCase(invRepo),
		appinvoice.NewGetUseCase(invRepo),
		appinvoice.NewListUseCase(invRepo),
		appinvoice.NewVoidUseCase(invRepo),
		appinvoice.NewRedUseCase(invRepo),
	)

	// Wire warehouse CRUD (W3.D1).
	whRepo := repowarehouse.New(db)
	warehouseCreateUC := appwarehouse.NewCreateUseCase(whRepo)
	if planGuard != nil {
		warehouseCreateUC.WithPlanGuard(planGuard)
	}
	warehouseHandler := handlerwarehouse.New(
		warehouseCreateUC,
		appwarehouse.NewGetByIDUseCase(whRepo),
		appwarehouse.NewListUseCase(whRepo),
		appwarehouse.NewUpdateUseCase(whRepo),
		appwarehouse.NewDeleteUseCase(whRepo),
		appwarehouse.NewRestoreUseCase(whRepo),
	)

	// Wire CSV export (W5.F3). All three use cases read directly from the
	// shared DB pool; the handler streams CSV through io.Pipe so memory is
	// bounded regardless of tenant size.
	exportHandler := handlerexport.New(
		appexport.NewBillsExportUseCase(db, l),
		appexport.NewStockExportUseCase(db, l),
		appexport.NewPaymentsExportUseCase(db, l),
		l,
	).WithAllExporter(appexport.NewAllExportUseCase(db, l))

	// Build readiness probe deps. DB is required (service can't function without it);
	// Redis is optional — only present when AI is enabled, and even then a Redis
	// outage should not pull the pod from k8s endpoints because non-AI endpoints
	// are still serviceable.
	healthDeps := []health.Dep{
		{Name: "db", Pinger: dbPinger{db}, Required: true},
	}
	if rdb != nil {
		healthDeps = append(healthDeps, health.Dep{Name: "redis", Pinger: redisPinger{rdb}, Required: false})
	}
	h := health.New(cfg.ServiceVersion, healthDeps...)

	// Idempotency middleware is opt-in based on Redis availability. Without
	// Redis the dedup layer is a no-op and the Idempotency-Key header from
	// the frontend is silently ignored — request semantics are unchanged.
	var idempotencyMW gin.HandlerFunc
	if rdb != nil {
		idempotencyMW = middleware.Idempotency(middleware.NewIdempotencyRedisStore(rdb))
	}
	// /me tells the web whether the offline checkout queue may be used: it needs the Redis idempotency store.
	authHandler.WithOfflineQueueAvailable(idempotencyMW != nil)

	// PAT CRUD handler — reuses the same patRepo wired into the auth middleware.
	patHandler := handlerAuth.NewPATHandler(repoauth.New(db))

	// /internal/v1/metrics — LLM cost + token counters (S0.Q2). Bearer-gated when
	// PLATFORM_INTERNAL_KEY is set; open when blank for dev/test.
	metricsHandler := handlermetrics.NewMetricsHandler(cfg.PlatformInternalKey)

	// Swarm batch handlers — replenishment (Req 3), reports (Req 10), entity
	// search (Req 6), multi-platform import (Req 5).
	replenishRepo := reporepl.NewSQLSuggestionRepo(db)
	replenishHandler := handlerreplenish.NewWithBatch(
		// Suggestions read upserts today's actionable rows into the result
		// ledger (W2.F3) best-effort — a ledger failure never fails the read.
		appreplenish.NewListSuggestionsUseCase(replenishRepo).WithLedger(replenishRepo, l),
		// Draft-batch: groups suggestions by supplier and creates one purchase
		// draft per group. Supplier name resolver is nil — names are resolved
		// client-side from the suggestions list, avoiding an extra round-trip.
		// PriceLookup backfills draft line prices from the latest approved
		// purchase bill (same-supplier preferred) in one batch query (W1.F1).
		// AdoptionMarker stamps ledger rows adopted per created draft (W2.F3).
		appreplenish.NewCreateDraftBatchUseCase(
			appbill.NewCreatePurchaseDraftUseCase(billRepo),
			nil, // no server-side name resolution needed (client has the names)
		).WithPriceLookup(replenishRepo).WithAdoptionMarker(replenishRepo, l),
	).WithScorecard(appreplenish.NewGetScorecardUseCase(replenishRepo))
	reportsHandler := handlerreports.New(appreports.New(reporeports.New(db)))
	searchHandler := handlersearch.New(appsearch.NewSearchEntitiesUseCase(reposearch.New(db)))
	importUC := appimporting.NewImportOrdersUseCase(
		repoimporting.New(db),
		importSaleCreator{uc: appbill.NewCreateSaleUseCase(billRepo)},
		importSaleApprover{uc: approveSaleUC},
		importStockChecker{uc: appstock.NewGetSnapshotUseCase(stockRepo)},
		importWarehouseChecker{repo: whRepo},
		importCurrencyRater{uc: appcurrency.NewGetRateUseCase(currencyRepo)},
		"CNY",
	)
	importUC.WithReturnHandlers(
		importReturnCreator{uc: appbill.NewCreateReturnBillUseCase(billRepo).WithUnitRepo(unitRepo)},
		importReturnApprover{uc: appbill.NewApproveReturnBillUseCase(billRepo, recordMovementUC).WithUnitRepo(unitRepo)},
	)
	importHandler := handlerimporting.New(importUC, uuid.Nil)

	// Wave-2 handlers — weekly digest (Req 9) + onboarding wizard (Req 7).
	// Monday digest reuses the replenish suggestion repo so its replenishment
	// count + amount match the dashboard low-stock alert (one ROP definition).
	digestHandler := handlerdigest.New(appdigest.NewWeeklySummaryUseCase(repodigest.New(db), replenishRepo)).
		WithTodo(apptodo.New(
			billRepo,
			appreplenish.NewListLowStockUseCase(replenishRepo),
			appbill.NewReceivablesUseCase(billRepo),
			repotodo.New(db),
		).WithNegativeStock(repotodo.New(db))).
		WithAIEnabled(func() bool { return aiHandler != nil }).
		WithCloudPrintAvailable(printUC.Available)
	onboardingHandler := handleronboarding.New(
		appproduct.NewCreateUseCase(productRepo),
		recordMovementUC,
		repoonboarding.New(db),
	)

	// Per-request tenant pin. Sets app.tenant_id on a dedicated connection so the
	// RLS policies (migration 000042) enforce isolation at the database. Mounted
	// after auth (needs tenant_id) and before idempotency.
	// The shop role (owner/manager/clerk/cashier/finance) is resolved in the same slot:
	// auth middleware calls Next() itself, so the role step is composed in front of the
	// tenant pin. A person who is no longer a member loses the tenant here.
	tenantDBMW := middleware.WithShopRole(func(ctx context.Context, tenantID uuid.UUID, sub string) (domainteam.Role, error) {
		role, err := teamSvc.ResolveRole(ctx, tenantID, sub)
		if errors.Is(err, appteam.ErrNotMember) {
			return "", middleware.ErrNotShopMember
		}
		return role, err
	}, middleware.TenantDB(db))

	// Operation log (who approved / voided / changed which bill): the recorder is a
	// guard on the main /api/v1 group; the read route hangs off its own group below.
	auditRepo := repoaudit.New(db)

	r := router.New(h, authMW, tenantDBMW, idempotencyMW, productHandler, unitHandler, authHandler, patHandler, stockHandler,
		billHandler, currencyHandler, saleHandler, paymentHandler, billingHandler, aiHandler, dictHandler, projectHandler, metricsHandler, supplierHandler, warehouseHandler, exportHandler, accountHandler,
		replenishHandler, reportsHandler, searchHandler, importHandler, digestHandler, onboardingHandler, customerHandler, invoiceHandler,
		middleware.SubscriptionGuard(subLock), handleraudit.Recorder(auditRepo))

	// Per-user DAU (S0.C1). Backed by the hoisted Redis client; when Redis is
	// absent the telemetry handler skips counting and the collector is not
	// registered, so tally_*_dau report no data rather than a fabricated zero.
	var dauRecorder handlertelemetry.DAURecorder
	if rdb != nil {
		dauStore := repodau.New(rdb)
		dauRecorder = dauStore
		// Expose tally_palette_invocation_dau / tally_ai_drawer_open_dau /
		// tally_total_dau on /internal/v1/metrics (default Prometheus registry).
		// Register (not MustRegister) and tolerate duplicate registration so
		// repeated NewApp calls in tests don't panic.
		dauCollector := handlermetrics.NewDAUCollector(dauStore, l)
		if regErr := prometheus.Register(dauCollector); regErr != nil {
			var already prometheus.AlreadyRegisteredError
			if !errors.As(regErr, &already) {
				l.Warn("dau collector registration failed; tally_*_dau will be absent",
					slog.String("error", regErr.Error()))
			}
		}
	}

	// POST /internal/v1/telemetry/web — browser-side product telemetry → NATS
	// PSI_TELEMETRY.web.* (S0.Q3). Bearer-gated via the same key as metrics.
	telemetryHandler := handlertelemetry.New(natsPub, cfg.PlatformInternalKey, "anonymous", dauRecorder)
	telemetryHandler.Register(r)

	// POST /internal/v1/privacy/erase — PIPL §47 erasure cascade driven by
	// lurus-platform's account-purge worker. Mounted on the root engine (bypasses
	// the OIDC /api/v1 stack) and fail-closed behind the shared internal key, the
	// symmetric counterpart of the key tally sends platform. Redacts the data
	// subject's identity PII; the tenant's business records are untouched.
	erasureSvc := apperasure.NewService(repoerasure.New(db), l)
	privacyHandler := handlerprivacy.NewHandler(erasureSvc)
	privacyGroup := r.Group("/internal/v1/privacy")
	privacyGroup.Use(middleware.RequireInternalKey(cfg.PlatformInternalKey))
	privacyGroup.POST("/erase", privacyHandler.Erase)

	// POST /webhooks/shopify/orders — public (HMAC-verified) e-commerce ingest.
	// Mounted on the root engine so it bypasses the /api/v1 auth middleware.
	shopifyHandler := BuildShopifyHandler(db, importUC, cfg.ShopifyWebhookSecret, l)
	shopifyHandler.RegisterRoutes(r)

	// /api/v1/shopify/shops — tenant-scoped shop-binding admin (auth-gated).
	// Mounted via a dedicated /api/v1 group so the route inherits the same
	// authMW + idempotencyMW stack that router.New attaches to its own group.
	shopifyAdminGroup := r.Group("/api/v1")
	if authMW != nil {
		shopifyAdminGroup.Use(authMW)
	}
	shopifyAdminGroup.Use(tenantDBMW) // after auth, before idempotency (same order as the main group)
	shopifyAdminGroup.Use(middleware.EnforceRoutePerms())
	shopifyAdminGroup.Use(middleware.SubscriptionGuard(subLock)) // same checker as the main group: lapsed plan => read-only
	if idempotencyMW != nil {
		shopifyAdminGroup.Use(idempotencyMW)
	}
	shopRepo := newShopRepoAdapter(reposhopify.New(db))
	whGetter := appwarehouse.NewGetByIDUseCase(whRepo)
	shopifyAdminHandler := handlershopify.New(
		appshopify.NewBindShopUseCase(shopRepo, appshopify.NewWarehouseCheckerAdapter(whGetter)),
		appshopify.NewListShopsUseCase(shopRepo),
		appshopify.NewUnbindShopUseCase(shopRepo),
	)
	shopifyAdminHandler.RegisterRoutes(shopifyAdminGroup)

	// /api/v1/audit — operation log (audit.view). Same middleware order as the main group.
	auditGroup := r.Group("/api/v1")
	if authMW != nil {
		auditGroup.Use(authMW)
	}
	auditGroup.Use(tenantDBMW)
	auditGroup.Use(middleware.EnforceRoutePerms())
	auditGroup.Use(middleware.SubscriptionGuard(subLock)) // read-only today; keeps any future write route under the same lock
	handleraudit.New(appaudit.NewListUseCase(auditRepo, repoteam.New(db))).RegisterRoutes(auditGroup)

	srv := newServer(":"+cfg.Port, r)

	app := &App{
		cfg:            cfg,
		log:            l,
		engine:         r,
		srv:            srv,
		db:             db,
		stopUsageRetry: usageRetryCancel,
		usageReporter:  usageReporter,
	}

	// Defer outbox + audit subscribers until Start() finishes migrations.
	// Starting them here used to race a fresh DB: the first 30s poll logged
	// "relation event_outbox does not exist" before MigrateOnBoot ran.
	app.startBG = func() {
		if app.stopOutbox != nil {
			return
		}
		outboxCtx, outboxCancel := context.WithCancel(context.Background())
		app.stopOutbox = outboxCancel
		go adapternats.NewOutboxWorker(outboxStore, natsPub, l).Run(outboxCtx)
		l.Info("outbox worker started", slog.String("poll_interval", "30s"))

		if cfg.NATSURL == "" {
			return
		}
		nc, ncErr := nats.Connect(cfg.NATSURL)
		if ncErr != nil {
			l.Warn("audit subscriber: NATS connect failed, account_audit_log will not be populated",
				slog.String("error", ncErr.Error()))
			return
		}
		if teamSvc.Available() {
			if _, evErr := platform.SubscribeOrgMemberEvents(nc, teamSvc, l); evErr != nil {
				l.Warn("team: member event subscription failed, roles refresh via the 60s cache TTL",
					slog.String("error", evErr.Error()))
			}
		}
		sub, subErr := adapternats.NewAuditSubscriber(nc, acctAppendAudit, l)
		if subErr != nil {
			l.Warn("audit subscriber: init failed", slog.String("error", subErr.Error()))
			return
		}
		if sub == nil {
			return
		}
		if startErr := sub.Start(outboxCtx); startErr != nil {
			l.Warn("audit subscriber: start failed", slog.String("error", startErr.Error()))
			return
		}
		app.auditSub = sub
	}

	return app, nil
}

// Handler returns the app's fully-wired HTTP handler. It lets a caller mount the
// app on a custom server or exercise it in-process (httptest) without binding a
// TCP listener via Start — used by the RLS end-to-end integration test, which
// drives real endpoints through the auth → tenant-pin → repo → RLS chain.
func (a *App) Handler() http.Handler {
	if a == nil {
		return nil
	}
	return a.engine
}

// dbPinger adapts *sql.DB to the health.Pinger interface.
type dbPinger struct{ db *sql.DB }

func (d dbPinger) Ping(ctx context.Context) error { return d.db.PingContext(ctx) }

// redisPinger adapts *redis.Client to the health.Pinger interface.
type redisPinger struct{ c *redis.Client }

func (p redisPinger) Ping(ctx context.Context) error { return p.c.Ping(ctx).Err() }

// redisLimiterAdapter satisfies llmgateway.RedisIncrer using *redis.Client.
// A nil underlying client yields a nil adapter so the limiter degrades to a
// permissive (no-op) implementation in dev.
type redisLimiterAdapter struct{ c *redis.Client }

func newRedisLimiterAdapter(c *redis.Client) *redisLimiterAdapter {
	if c == nil {
		return nil
	}
	return &redisLimiterAdapter{c: c}
}

func (a *redisLimiterAdapter) Incr(ctx context.Context, key string) (int64, error) {
	if a == nil || a.c == nil {
		return 0, fmt.Errorf("redis client unavailable")
	}
	return a.c.Incr(ctx, key).Result()
}

func (a *redisLimiterAdapter) Expire(ctx context.Context, key string, ttl time.Duration) error {
	if a == nil || a.c == nil {
		return fmt.Errorf("redis client unavailable")
	}
	return a.c.Expire(ctx, key, ttl).Err()
}

// billingTenantStore composes the two tenant repos billing needs: membership
// and pin writes from the bootstrap store, the pin read from the tenant repo.
type billingTenantStore struct {
	*repotenant.SQLBootstrapStore
	*repotenant.TenantRepo
}
