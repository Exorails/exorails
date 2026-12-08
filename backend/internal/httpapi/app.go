// Package httpapi is the REST API serving the console, admin back-office,
// and CLI/CI tokens. Handlers are thin; use cases live in internal/service.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/auth"
	"github.com/Exorails/exorails/backend/internal/browser"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

// API holds the dependencies of the HTTP layer.
type API struct {
	cfg       *config.Config
	st        *store.Store
	rdb       *redis.Client
	svc       *service.Service
	github    *auth.Provider
	google    *auth.Provider
	x         *auth.X
	microsoft *auth.Provider
	oidc      *auth.OIDC
	browser   *browser.Service
	version   string
}

// Option adjusts the API (tests, or a process that shares its services).
type Option func(*API)

// WithBrowser serves isolated browsers with this service instead of one built from config.
func WithBrowser(br *browser.Service) Option { return func(a *API) { a.browser = br } }

// New builds the Fiber application.
func New(cfg *config.Config, st *store.Store, rdb *redis.Client, svc *service.Service, opts ...Option) *fiber.App {
	a := &API{cfg: cfg, st: st, rdb: rdb, svc: svc, version: cfg.GitSHA}
	for _, o := range opts {
		if o != nil {
			o(a)
		}
	}
	if a.browser == nil {
		a.browser = browser.New(cfg, st, rdb, svc.Vault, func(ctx context.Context, envID string) {
			gateway.InvalidateEnv(ctx, rdb, envID)
		})
	}
	if svc != nil {
		svc.OnMemberRemoved = a.browser.RevokeMember
		svc.OnEnvDeleted = a.browser.RevokeEnv
	}
	if cfg.GitHubConfigured() {
		a.github = auth.NewGitHub(cfg.GitHubClientID, cfg.GitHubClientSecret, cfg.PublicAPIURL+"/v1/auth/github/callback")
	}
	if cfg.GoogleConfigured() {
		a.google = auth.NewGoogle(cfg.GoogleClientID, cfg.GoogleClientSecret, cfg.PublicAPIURL+"/v1/auth/google/callback")
	}
	if cfg.XConfigured() {
		a.x = auth.NewX(cfg.XClientID, cfg.XClientSecret, cfg.PublicAPIURL+"/v1/auth/x/callback")
	}
	if cfg.MicrosoftConfigured() {
		a.microsoft = auth.NewMicrosoft(cfg.MicrosoftClientID, cfg.MicrosoftClientSecret, cfg.PublicAPIURL+"/v1/auth/microsoft/callback")
	}
	if cfg.OIDCConfigured() {
		a.oidc = auth.NewOIDC(auth.OIDCConfig{
			IssuerURL:    cfg.OIDCIssuerURL,
			ClientID:     cfg.OIDCClientID,
			ClientSecret: cfg.OIDCClientSecret,
			RedirectURL:  cfg.PublicAPIURL + "/v1/auth/oidc/callback",
			DisplayName:  cfg.OIDCDisplayName,
			Scopes:       cfg.OIDCScopes,
		})
	}

	app := fiber.New(fiber.Config{
		AppName:            "exorails-api",
		BodyLimit:          int(cfg.MaxRequestBodyBytes),
		ReadTimeout:        30 * time.Second,
		WriteTimeout:       60 * time.Second,
		IdleTimeout:        120 * time.Second,
		ProxyHeader:        proxyHeader(cfg),
		TrustProxy:         cfg.TrustProxy,
		TrustProxyConfig:   fiber.TrustProxyConfig{Private: true, Loopback: true, LinkLocal: true},
		ErrorHandler:       a.errorHandler,
		DisableDefaultDate: true,
		StrictRouting:      false,
		CaseSensitive:      true,
		JSONEncoder:        json.Marshal,
		JSONDecoder:        json.Unmarshal,
	})
	app.Use(recover.New())
	app.Use(requestid.New())
	app.Use(a.securityHeaders)
	app.Use(cors.New(cors.Config{
		AllowOrigins:     []string{cfg.PublicAppURL, cfg.PublicWebURL},
		AllowCredentials: true,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Content-Type", "Authorization", "X-Org-Id", "X-Requested-With"},
		ExposeHeaders:    []string{"X-Request-Id"},
		MaxAge:           600,
	}))
	app.Use(a.accessLog)

	a.routes(app)
	return app
}

func proxyHeader(cfg *config.Config) string {
	if !cfg.TrustProxy {
		return ""
	}
	return "CF-Connecting-IP"
}

// ---- responses ----

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

func fail(c fiber.Ctx, status int, code, msg string) error {
	return c.Status(status).JSON(fiber.Map{"error": apiError{Code: code, Message: msg}})
}

func failField(c fiber.Ctx, field, msg string) error {
	return c.Status(400).JSON(fiber.Map{"error": apiError{Code: "validation", Message: msg, Field: field}})
}

// handle maps service/store errors to responses.
func handle(c fiber.Ctx, err error) error {
	if se, ok := service.AsError(err); ok {
		return c.Status(se.Status).JSON(fiber.Map{"error": apiError{Code: se.Code, Message: se.Message, Field: se.Field}})
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fail(c, 404, "not_found", "Not found.")
	case errors.Is(err, store.ErrConflict):
		return fail(c, 409, "conflict", "This already exists.")
	}
	slog.Error("api: unhandled", "err", err, "path", c.Path(), "rid", requestid.FromContext(c))
	return fail(c, 500, "internal", "Something went wrong on our side. It was logged.")
}

func (a *API) errorHandler(c fiber.Ctx, err error) error {
	var fe *fiber.Error
	if errors.As(err, &fe) {
		code := "error"
		switch fe.Code {
		case 404:
			code = "not_found"
		case 405:
			code = "method_not_allowed"
		case 413:
			code = "too_large"
		}
		return fail(c, fe.Code, code, fe.Message)
	}
	return handle(c, err)
}

// parse decodes a JSON body.
func parse(c fiber.Ctx, v any) error {
	if len(c.Body()) == 0 {
		return nil
	}
	if err := json.Unmarshal(c.Body(), v); err != nil {
		return fail(c, 400, "bad_json", "The request body is not valid JSON.")
	}
	return nil
}

func ok(c fiber.Ctx, v any) error { return c.JSON(v) }

func (a *API) securityHeaders(c fiber.Ctx) error {
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("X-Frame-Options", "DENY")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("Cache-Control", "no-store")
	if a.cfg.IsProduction() {
		c.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
	return c.Next()
}

func (a *API) accessLog(c fiber.Ctx) error {
	start := time.Now()
	err := c.Next()
	status := c.Response().StatusCode()
	if status >= 500 || a.cfg.LogLevel == "debug" {
		slog.Info("http", "m", c.Method(), "p", c.Path(), "s", status, "ms", time.Since(start).Milliseconds(), "ip", c.IP(), "rid", requestid.FromContext(c))
	}
	return err
}

// ctxOf returns a request-scoped context.
func ctxOf(c fiber.Ctx) context.Context { return c.Context() }

// ip returns the client IP.
func ip(c fiber.Ctx) string { return c.IP() }

func ua(c fiber.Ctx) string {
	s := c.Get("User-Agent")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func clientWants(c fiber.Ctx, mime string) bool {
	return strings.Contains(c.Get("Accept"), mime)
}
