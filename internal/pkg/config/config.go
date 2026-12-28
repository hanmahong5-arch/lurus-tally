// Package config loads and validates service configuration from environment variables.
// All required fields must be set before the service starts; missing fields cause Load to return
// a descriptive error so operators know exactly what to fix.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// defaultOIDCJWKSPath is the JWKS endpoint path appended to the issuer when
// OIDC_JWKS_PATH is unset. Canonically this should be discovered from
// <issuer>/.well-known/openid-configuration (the `jwks_uri` field); it is kept
// configurable here so the value is injected per-provider at deploy time rather
// than hardcoding any one vendor's endpoint, and so boot stays offline-safe (no
// synchronous discovery fetch). Override via OIDC_JWKS_PATH when the provider's
// discovery document advertises a different path.
const defaultOIDCJWKSPath = "/oauth/v2/keys"

// NormalizeIssuer returns the issuer as a full https:// URL. Operators may set
// OIDC_ISSUER to either a bare host (e.g. identity.lurus.cn) or a full URL
// (https://identity.lurus.cn); both normalise to the same issuer string used for
// JWKS derivation and strict `iss` matching.
func NormalizeIssuer(issuer string) string {
	if issuer == "" {
		return ""
	}
	if strings.HasPrefix(issuer, "http://") || strings.HasPrefix(issuer, "https://") {
		return issuer
	}
	return "https://" + issuer
}

// Config holds all runtime configuration for lurus-tally.
// Required fields must be set via environment variables before the service can start.
type Config struct {
	// Required
	DatabaseDSN string // DATABASE_DSN: PostgreSQL connection string
	RedisURL    string // REDIS_URL: Redis connection URL
	NATSURL     string // NATS_URL: NATS server URL

	// Optional with defaults
	Port            string        // PORT: HTTP listen port (default "18200")
	LogLevel        string        // LOG_LEVEL: log verbosity debug|info|warn|error (default "info")
	GinMode         string        // GIN_MODE: gin mode release|debug (default "release")
	ServiceVersion  string        // SERVICE_VERSION: build version label (default "dev")
	ShutdownTimeout time.Duration // SHUTDOWN_TIMEOUT: graceful shutdown deadline (default 5s)
	MigrateOnBoot   bool          // MIGRATE_ON_BOOT: run migrations on startup, default true

	// Billing — Tally calls into 2l-svc-platform /internal/v1/* for subscription
	// checkout. When PlatformInternalKey is empty the billing routes return 503
	// instead of failing fast at boot so dev clusters without platform stay
	// bootable.
	PlatformBaseURL     string // PLATFORM_BASE_URL: e.g. http://platform-core.lurus-platform.svc:18104
	PlatformInternalKey string // PLATFORM_INTERNAL_KEY: bearer token for platform internal API
	DevMode             bool   // TALLY_DEV_MODE: explicit local-development mode (header auth, local stand-ins for platform APIs)

	// Auth — when OIDCIssuer is empty, AuthMiddleware is skipped and the
	// service trusts X-Tenant-ID + X-IDP-Subject headers (dev only). In
	// production OIDCIssuer MUST be set so the JWT signature is validated
	// against the issuer's JWKS. Value is vendor-neutral: any OIDC provider
	// (issuer is injected at deploy time, never hardcoded to a vendor instance).
	OIDCIssuer string // OIDC_ISSUER: e.g. identity.lurus.cn or https://identity.lurus.cn — issuer + JWKS derived from this
	// OIDCAudience is Tally's own OIDC client/project id. The JWT aud
	// claim must contain it, so tokens minted for other apps on the shared
	// issuer are rejected. Required whenever OIDCIssuer is set (auth enabled);
	// when OIDCIssuer is empty it stays optional so dev clusters stay bootable.
	OIDCAudience string // OIDC_AUDIENCE: Tally's OIDC client/project id (expected aud claim)
	// OIDCJWKSPath is the path appended to the issuer to reach the JWKS endpoint.
	// Should come from <issuer>/.well-known/openid-configuration discovery
	// (jwks_uri); kept configurable so no vendor endpoint is hardcoded.
	OIDCJWKSPath string // OIDC_JWKS_PATH: JWKS path (default /oauth/v2/keys)

	// Notification service — Tally can publish events to platform notification.
	// When PlatformNotifyURL is empty it defaults to the in-cluster address.
	PlatformNotifyURL string // PLATFORM_NOTIFY_URL: e.g. http://notification.lurus-platform.svc:18900

	// AI assistant — routed through lurus newapi (address injected via NEWAPI_BASE_URL).
	// When NewAPIBaseURL is empty the AI routes return 501.
	NewAPIBaseURL    string // NEWAPI_BASE_URL: e.g. https://newapi.example.com/v1; empty = AI off
	NewAPIKey        string // NEWAPI_API_KEY: bearer token for newapi (injected via secret)
	DefaultAIModel   string // DEFAULT_AI_MODEL: model name (no default; empty keeps the AI assistant off)
	AIModelChat      string // AI_MODEL_CHAT: model for the chat loop (empty = DefaultAIModel)
	AIModelExtract   string // AI_MODEL_EXTRACT: model for spoken-order extraction (empty = DefaultAIModel)
	AIPlanTTLSeconds int    // AI_PLAN_TTL_SECONDS: destructive plan TTL (default 1800)
	// LLMModelPricesCNY is the per-1k-token price table, "name:prompt:completion,..."
	// (LLM_MODEL_PRICES_CNY). Empty = no priced models; cost metrics stay at 0.
	LLMModelPricesCNY string

	// Memory — memorus-r integration (http://memorus-r.lurus-system.svc:8880/api/v1).
	// Both must be set to enable memory recall in the AI Drawer.
	// When either is empty: log "memorus: disabled", AI still works without recall.
	// The client joins paths by concatenation, so the base MUST include /api/v1.
	MemoryJSONSearch bool
	MemoryReview     bool
	MemoryCorrect    bool
	MemoryForget     bool
	MemoryHandoff    bool
	MemoryInbox      bool
	MemoryBaseURL    string // MEMORUS_BASE_URL: e.g. http://memorus-r.lurus-system.svc:8880/api/v1
	MemoryAPIKey     string // MEMORUS_API_KEY: X-API-Key header value

	// Cloud receipt printing (Feie). USER/UKEY empty -> cloud-print disabled, till falls back to browser print.
	FeieUser   string // FEIE_USER (secret)
	FeieUKey   string // FEIE_UKEY (secret)
	FeieAPIURL string // FEIE_API_URL, default http://api.feieyun.cn/Api/Open/

	// Shopify webhook — HMAC-SHA256 secret for verifying inbound order pushes.
	// When empty the /webhooks/shopify/orders route still mounts but rejects
	// every request as misconfigured (handler logs once at startup).
	ShopifyWebhookSecret string // SHOPIFY_WEBHOOK_SECRET: raw secret from Shopify Partner Dashboard

	// PlanLimits is the plan quota mode (members / SKUs / warehouses): off | shadow | enforce.
	// shadow (default) only logs would-be refusals; enforce rejects with 403 plan_limit_reached.
	PlanLimits string // PLAN_LIMITS
}

// required reads an environment variable and returns a descriptive error when absent.
func required(name, hint string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf(
			"%s is required: set it to %s (e.g. %s)",
			name, hint, hint,
		)
	}
	return v, nil
}

// optional reads an environment variable and returns the default value when absent.
func optional(name, defaultVal string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return defaultVal
}

// Load reads configuration from the environment, validates all required fields,
// and returns a fully populated Config or a descriptive error.
func Load() (*Config, error) {
	dbDSN, err := required("DATABASE_DSN",
		"PostgreSQL DSN (e.g. postgres://user:pass@host/dbname?sslmode=disable)")
	if err != nil {
		return nil, err
	}

	redisURL, err := required("REDIS_URL",
		"Redis URL (e.g. redis://localhost:6379/5)")
	if err != nil {
		return nil, err
	}

	natsURL, err := required("NATS_URL",
		"NATS URL (e.g. nats://localhost:4222)")
	if err != nil {
		return nil, err
	}

	aiPlanTTL := 1800
	if v := os.Getenv("AI_PLAN_TTL_SECONDS"); v != "" {
		fmt.Sscanf(v, "%d", &aiPlanTTL) //nolint:errcheck
	}

	// SHUTDOWN_TIMEOUT bounds the graceful-shutdown deadline. Parse + validate at
	// boot so an operator's typo fails fast here instead of being silently ignored
	// (the value was previously read into Config but never used by the server).
	shutdownTimeoutRaw := optional("SHUTDOWN_TIMEOUT", "5s")
	shutdownTimeout, err := time.ParseDuration(shutdownTimeoutRaw)
	if err != nil || shutdownTimeout <= 0 {
		return nil, fmt.Errorf(
			"SHUTDOWN_TIMEOUT is invalid (%q): set a positive Go duration such as 5s or 30s",
			shutdownTimeoutRaw)
	}

	// Auth — when OIDC_ISSUER is set, auth is enabled and OIDC_AUDIENCE
	// MUST also be set so the JWT aud claim is enforced; without it tokens
	// minted for other apps on the shared issuer would be accepted. When
	// OIDC_ISSUER is empty, auth is disabled (dev) and audience is optional.
	oidcIssuer := optional("OIDC_ISSUER", "")
	oidcAudience := optional("OIDC_AUDIENCE", "")
	if oidcIssuer != "" && oidcAudience == "" {
		return nil, fmt.Errorf(
			"OIDC_AUDIENCE is required when OIDC_ISSUER is set: " +
				"set it to Tally's OIDC client/project id (the expected JWT aud claim)",
		)
	}

	// Auth-boundary fast-fail. An empty OIDC_ISSUER disables JWT validation
	// entirely — the /api/v1 group then serves every business endpoint
	// UNAUTHENTICATED (it trusts dev headers). That is only safe in local
	// development, and only when the operator opts in explicitly: a missing or
	// mistyped OIDC_ISSUER in a stage/prod manifest must never silently strip
	// the auth boundary. Require TALLY_DEV_MODE=true to run without auth.
	devMode := optional("TALLY_DEV_MODE", "") == "true"
	if oidcIssuer == "" && !devMode {
		return nil, fmt.Errorf(
			"OIDC_ISSUER is required: with it unset the entire /api/v1 surface runs " +
				"UNAUTHENTICATED. Set OIDC_ISSUER (and OIDC_AUDIENCE) to enable JWT auth, " +
				"or set TALLY_DEV_MODE=true to explicitly run without auth in local development",
		)
	}

	memoryReview := optional("MEMORUS_REVIEW", "false") == "true"
	return &Config{
		DatabaseDSN:          dbDSN,
		RedisURL:             redisURL,
		NATSURL:              natsURL,
		Port:                 optional("PORT", "18200"),
		LogLevel:             optional("LOG_LEVEL", "info"),
		GinMode:              optional("GIN_MODE", "release"),
		ServiceVersion:       optional("SERVICE_VERSION", "dev"),
		ShutdownTimeout:      shutdownTimeout,
		MigrateOnBoot:        optional("MIGRATE_ON_BOOT", "true") != "false",
		PlatformBaseURL:      optional("PLATFORM_BASE_URL", ""),
		PlatformInternalKey:  optional("PLATFORM_INTERNAL_KEY", ""),
		DevMode:              devMode,
		PlatformNotifyURL:    optional("PLATFORM_NOTIFY_URL", ""),
		OIDCIssuer:           oidcIssuer,
		OIDCAudience:         oidcAudience,
		OIDCJWKSPath:         optional("OIDC_JWKS_PATH", defaultOIDCJWKSPath),
		NewAPIBaseURL:        optional("NEWAPI_BASE_URL", ""),
		NewAPIKey:            optional("NEWAPI_API_KEY", ""),
		DefaultAIModel:       optional("DEFAULT_AI_MODEL", ""),
		AIModelChat:          optional("AI_MODEL_CHAT", ""),
		AIModelExtract:       optional("AI_MODEL_EXTRACT", ""),
		AIPlanTTLSeconds:     aiPlanTTL,
		LLMModelPricesCNY:    optional("LLM_MODEL_PRICES_CNY", ""),
		MemoryJSONSearch:     optional("MEMORUS_JSON_SEARCH", "false") == "true",
		MemoryReview:         memoryReview,
		MemoryCorrect:        memoryReview && optional("MEMORUS_CORRECT", "false") == "true",
		MemoryForget:         optional("MEMORUS_FORGET", "false") == "true",
		MemoryInbox:          optional("MEMORUS_INBOX", "false") == "true",
		MemoryHandoff:        optional("MEMORUS_HANDOFF", "false") == "true",
		MemoryBaseURL:        optional("MEMORUS_BASE_URL", ""),
		MemoryAPIKey:         optional("MEMORUS_API_KEY", ""),
		FeieUser:             optional("FEIE_USER", ""),
		FeieUKey:             optional("FEIE_UKEY", ""),
		FeieAPIURL:           optional("FEIE_API_URL", "http://api.feieyun.cn/Api/Open/"),
		ShopifyWebhookSecret: optional("SHOPIFY_WEBHOOK_SECRET", ""),
		PlanLimits:           optional("PLAN_LIMITS", "shadow"),
	}, nil
}
