// Package config loads and validates the process configuration from the
// environment. Every binary (api, gateway, worker, relay) shares the same
// struct so a single .env file drives the whole stack.
package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the fully resolved configuration of one process.
type Config struct {
	Env      string // development | test | production
	GitSHA   string
	LogLevel string

	APIAddr     string
	GatewayAddr string
	MetricsAddr string

	DatabaseURL string
	RedisURL    string

	// Vault master key (KEK), 32 bytes. Previous key is only needed while a
	// KEK rotation is in flight.
	VaultMasterKey         []byte
	VaultMasterKeyPrevious []byte
	// VaultKeyVersion is stamped on new DEKs; bump it with the key on rotation.
	VaultKeyVersion int

	PublicWebURL string // https://mcp.example.com
	PublicAppURL string // https://mcp.example.com
	PublicAPIURL string // https://mcp.example.com
	PublicMCPURL string // https://mcp.example.com
	CookieDomain string // empty in single-domain self-hosted mode
	TrustProxy   bool   // read client IP from X-Forwarded-For / CF-Connecting-IP
	// SelfHosted enables single-domain / self-hosted ergonomics: unlimited
	// org limits, host-only cookies, auto-verified first admin user, and
	// copyable invite links in the console. Defaults to true.
	SelfHosted bool

	MailTransport string // log | resend | smtp
	ResendAPIKey  string
	MailFrom      string
	SMTPHost      string
	SMTPPort      int
	SMTPUser      string
	SMTPPass      string
	SMTPTLS       string // starttls | tls | none

	GitHubClientID     string
	GitHubClientSecret string
	// GitHubAPIToken is optional; it raises the GitHub API rate limit from
	// 60/h to 5 000/h and enables GraphQL batching for catalogue star counts.
	GitHubAPIToken        string
	GoogleClientID        string
	GoogleClientSecret    string
	XClientID             string
	XClientSecret         string
	MicrosoftClientID     string
	MicrosoftClientSecret string
	// Generic OpenID Connect SSO (Authentik, Authelia, Pocket ID, Keycloak, Okta, Entra…).
	OIDCIssuerURL    string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCDisplayName  string
	OIDCScopes       []string

	// StatsReadOnlyToken is an optional bearer token for read-only access to
	// /v1/stats/daily (staff access always works).
	StatsReadOnlyToken string

	// PDFiumCacheDir holds PDFium's compiled module (extract.Runner.PDFium):
	// a PDF the default reader cannot read is read again by PDFium.
	// PDFIUM_CACHE_DIR=off: no second reading.
	PDFiumCacheDir string

	// Emails that are granted staff on sign-up / sign-in (bootstrap).
	StaffEmails      []string
	AdminIPAllowlist []string
	// EgressIPs are the addresses connectors dial from (shown to users
	// so they can allow-list the gateway on their firewall).
	EgressIPs []string
	// Internal URLs of the gateway replicas, for the admin health page.
	GatewayInternalURLs []string

	EnableCron bool

	// Exorails Connect (private network tunnel). RelayInternalURL empty
	// means Connect is disabled: tool servers cannot be reached via a machine.
	RelayAddr         string // :4200, where cmd/relay listens
	RelayInternalURL  string // ws://relay:4200, how the gateway reaches the relay
	RelaySharedSecret string // X-Relay-Secret between gateway and relay
	RelayID           string // relay identity in presence keys (hostname)

	// Gateway tuning.
	UpstreamTimeout      time.Duration
	UpstreamIdleTimeout  time.Duration
	MaxRequestBodyBytes  int64
	MaxUpstreamRespBytes int64
	GatewayRatePerSecond int
	// Allow private/loopback upstreams (self-hosted internal networks / tests).
	SSRFAllowPrivate bool

	// SocialConnectors controls visibility of LinkedIn, Meta and X connectors
	// ("on", "staff", or "off").
	SocialConnectors string

	// Isolated browser workers. Feature stays disabled when BrowserWorkerURL is empty
	// and no workers are registered in Admin -> Browsers.
	BrowserWorkerURL     string
	BrowserControlSecret string
	BrowserViewerURL     string
	BrowserSessionKey    ed25519.PrivateKey
}

// Load reads the environment. It returns an error describing every problem
// found so a misconfigured process never starts half-working.
func Load() (*Config, error) {
	c := &Config{
		Env:                  get("APP_ENV", "development"),
		GitSHA:               get("GIT_SHA", "dev"),
		LogLevel:             get("LOG_LEVEL", "info"),
		APIAddr:              get("API_ADDR", ":4000"),
		GatewayAddr:          get("GATEWAY_ADDR", ":4100"),
		MetricsAddr:          get("METRICS_ADDR", ""),
		DatabaseURL:          get("DATABASE_URL", ""),
		RedisURL:             get("REDIS_URL", "redis://127.0.0.1:6379/0"),
		PublicWebURL:         strings.TrimRight(get("PUBLIC_WEB_URL", "http://localhost:3000"), "/"),
		PublicAppURL:         strings.TrimRight(get("PUBLIC_APP_URL", "http://localhost:3000"), "/"),
		PublicAPIURL:         strings.TrimRight(get("PUBLIC_API_URL", "http://localhost:4000"), "/"),
		PublicMCPURL:         strings.TrimRight(get("PUBLIC_MCP_URL", "http://localhost:4100"), "/"),
		CookieDomain:         get("COOKIE_DOMAIN", ""),
		TrustProxy:           getBool("TRUST_PROXY", false),
		SelfHosted:           getBool("SELF_HOSTED", true),
		MailTransport:        strings.ToLower(get("MAIL_TRANSPORT", "log")),
		ResendAPIKey:         get("RESEND_API_KEY", ""),
		MailFrom:             get("MAIL_FROM", "Exorails <no-reply@localhost>"),
		SMTPHost:             get("SMTP_HOST", ""),
		SMTPPort:             int(getInt64("SMTP_PORT", 587)),
		SMTPUser:             get("SMTP_USER", ""),
		SMTPPass:             get("SMTP_PASS", ""),
		SMTPTLS:              strings.ToLower(get("SMTP_TLS", "starttls")),
		GitHubClientID:       get("GITHUB_CLIENT_ID", ""),
		GitHubClientSecret:   get("GITHUB_CLIENT_SECRET", ""),
		GitHubAPIToken:       get("GITHUB_API_TOKEN", ""),
		GoogleClientID:       get("GOOGLE_CLIENT_ID", ""),
		GoogleClientSecret:   get("GOOGLE_CLIENT_SECRET", ""),
		XClientID:            get("X_CLIENT_ID", ""),
		XClientSecret:        get("X_CLIENT_SECRET", ""),
		MicrosoftClientID:    get("MICROSOFT_CLIENT_ID", ""),
		MicrosoftClientSecret: get("MICROSOFT_CLIENT_SECRET", ""),
		OIDCIssuerURL:        strings.TrimRight(get("OIDC_ISSUER_URL", ""), "/"),
		OIDCClientID:         get("OIDC_CLIENT_ID", ""),
		OIDCClientSecret:     get("OIDC_CLIENT_SECRET", ""),
		OIDCDisplayName:      get("OIDC_DISPLAY_NAME", "SSO"),
		OIDCScopes:           fieldsOrList("OIDC_SCOPES"),
		StatsReadOnlyToken:   get("STATS_READ_ONLY_TOKEN", ""),
		StaffEmails:          list("STAFF_EMAILS"),
		AdminIPAllowlist:     list("ADMIN_IP_ALLOWLIST"),
		EgressIPs:            list("EGRESS_IPS"),
		GatewayInternalURLs:  list("GATEWAY_INTERNAL_URLS"),
		VaultKeyVersion:      int(getInt64("VAULT_KEY_VERSION", 1)),
		EnableCron:           getBool("ENABLE_CRON", true),
		RelayAddr:            get("RELAY_ADDR", ":4200"),
		RelayInternalURL:     strings.TrimRight(get("RELAY_INTERNAL_URL", ""), "/"),
		RelaySharedSecret:    get("RELAY_SHARED_SECRET", ""),
		RelayID:              get("RELAY_ID", hostname()),
		UpstreamTimeout:      getDuration("UPSTREAM_TIMEOUT", 120*time.Second),
		UpstreamIdleTimeout:  getDuration("UPSTREAM_IDLE_TIMEOUT", 10*time.Minute),
		MaxRequestBodyBytes:  getInt64("MAX_REQUEST_BODY_BYTES", 1<<20),
		MaxUpstreamRespBytes: getInt64("MAX_UPSTREAM_RESPONSE_BYTES", 10<<20),
		GatewayRatePerSecond: int(getInt64("GATEWAY_RATE_PER_SECOND", 100)),
		SSRFAllowPrivate:     getBool("SSRF_ALLOW_PRIVATE", false),
		SocialConnectors:     strings.ToLower(get("SOCIAL_CONNECTORS", "on")),
		BrowserWorkerURL:     strings.TrimRight(get("BROWSER_WORKER_URL", ""), "/"),
		BrowserControlSecret: get("BROWSER_CONTROL_SECRET", ""),
		BrowserViewerURL:     strings.TrimRight(get("BROWSER_VIEWER_URL", ""), "/"),
	}

	var errs []error
	switch v := strings.TrimSpace(os.Getenv("PDFIUM_CACHE_DIR")); {
	case v == "":
		c.PDFiumCacheDir = filepath.Join(os.TempDir(), "exorails-pdfium")
	case v == "off":
		c.PDFiumCacheDir = ""
	case !filepath.IsAbs(v):
		errs = append(errs, fmt.Errorf("PDFIUM_CACHE_DIR must be an absolute path or off, not %q", v))
	default:
		c.PDFiumCacheDir = filepath.Clean(v)
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	for _, u := range []struct{ name, val string }{
		{"PUBLIC_WEB_URL", c.PublicWebURL}, {"PUBLIC_APP_URL", c.PublicAppURL},
		{"PUBLIC_API_URL", c.PublicAPIURL}, {"PUBLIC_MCP_URL", c.PublicMCPURL},
	} {
		if _, err := url.ParseRequestURI(u.val); err != nil {
			errs = append(errs, fmt.Errorf("%s is not a valid URL: %q", u.name, u.val))
		}
	}
	var err error
	if c.VaultMasterKey, err = key("VAULT_MASTER_KEY", true); err != nil {
		errs = append(errs, err)
	}
	if c.VaultMasterKeyPrevious, err = key("VAULT_MASTER_KEY_PREVIOUS", false); err != nil {
		errs = append(errs, err)
	}
	switch c.MailTransport {
	case "log", "resend", "smtp":
	default:
		errs = append(errs, fmt.Errorf("MAIL_TRANSPORT must be log, resend or smtp, got %q", c.MailTransport))
	}
	if c.MailTransport == "resend" && c.ResendAPIKey == "" {
		errs = append(errs, errors.New("RESEND_API_KEY is required when MAIL_TRANSPORT=resend"))
	}
	if c.MailTransport == "smtp" {
		if c.SMTPHost == "" {
			errs = append(errs, errors.New("SMTP_HOST is required when MAIL_TRANSPORT=smtp"))
		}
		if c.SMTPPort < 1 || c.SMTPPort > 65535 {
			errs = append(errs, fmt.Errorf("SMTP_PORT must be between 1 and 65535, got %d", c.SMTPPort))
		}
		switch c.SMTPTLS {
		case "starttls", "tls", "none":
		default:
			errs = append(errs, fmt.Errorf("SMTP_TLS must be starttls, tls or none, got %q", c.SMTPTLS))
		}
	}
	if c.OIDCIssuerURL != "" || c.OIDCClientID != "" {
		if c.OIDCIssuerURL == "" || c.OIDCClientID == "" {
			errs = append(errs, errors.New("OIDC_ISSUER_URL and OIDC_CLIENT_ID go together"))
		} else if u, err := url.ParseRequestURI(c.OIDCIssuerURL); err != nil || (u.Scheme != "https" && (c.Env == "production" || u.Scheme != "http")) {
			errs = append(errs, fmt.Errorf("OIDC_ISSUER_URL must be a valid https:// URL: %q", c.OIDCIssuerURL))
		}
	}
	if c.RelayInternalURL != "" {
		if u, err := url.ParseRequestURI(c.RelayInternalURL); err != nil || (u.Scheme != "ws" && u.Scheme != "wss" && u.Scheme != "http" && u.Scheme != "https") {
			errs = append(errs, fmt.Errorf("RELAY_INTERNAL_URL is not a valid ws(s):// URL: %q", c.RelayInternalURL))
		}
		if c.RelaySharedSecret == "" {
			errs = append(errs, errors.New("RELAY_SHARED_SECRET is required when RELAY_INTERNAL_URL is set"))
		}
	}
	if c.BrowserSessionKey, err = sessionKey("BROWSER_SESSION_PRIVATE_KEY"); err != nil {
		errs = append(errs, err)
	}
	if c.Env == "production" {
		if c.CookieDomain == "" && !c.SelfHosted && !sameOriginHost(c.PublicAppURL, c.PublicAPIURL) {
			errs = append(errs, errors.New("COOKIE_DOMAIN is required in production"))
		}
		if c.SSRFAllowPrivate && !c.SelfHosted {
			errs = append(errs, errors.New("SSRF_ALLOW_PRIVATE must be false in production"))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

// IsProduction reports whether the process runs with production settings.
func (c *Config) IsProduction() bool { return c.Env == "production" }

// GitHubConfigured reports whether "Continue with GitHub" is available.
func (c *Config) GitHubConfigured() bool { return c.GitHubClientID != "" && c.GitHubClientSecret != "" }

// GoogleConfigured reports whether "Continue with Google" is available.
func (c *Config) GoogleConfigured() bool { return c.GoogleClientID != "" && c.GoogleClientSecret != "" }

// XConfigured reports whether "Continue with X" is available.
func (c *Config) XConfigured() bool { return c.XClientID != "" && c.XClientSecret != "" }

// MicrosoftConfigured reports whether "Continue with Microsoft" is available.
func (c *Config) MicrosoftConfigured() bool {
	return c.MicrosoftClientID != "" && c.MicrosoftClientSecret != ""
}

// OIDCConfigured reports whether generic OpenID Connect SSO is enabled.
func (c *Config) OIDCConfigured() bool {
	return c.OIDCIssuerURL != "" && c.OIDCClientID != ""
}

// ConnectEnabled reports whether tool servers may reach private routes
// through Exorails Connect (a relay is configured).
func (c *Config) ConnectEnabled() bool { return c.RelayInternalURL != "" && c.RelaySharedSecret != "" }

// ConnectAgentURL is the public WebSocket URL agents connect to, derived
// from the MCP host (wss://mcp.example.com/connect/agent).
func (c *Config) ConnectAgentURL() string {
	u := c.PublicMCPURL
	switch {
	case strings.HasPrefix(u, "https://"):
		u = "wss://" + strings.TrimPrefix(u, "https://")
	case strings.HasPrefix(u, "http://"):
		u = "ws://" + strings.TrimPrefix(u, "http://")
	}
	return u + "/connect/agent"
}

// BrowserEnabled reports whether an isolated browser worker is configured via env.
func (c *Config) BrowserEnabled() bool {
	return c.BrowserWorkerURL != ""
}

func sameOriginHost(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil || ua.Host == "" || ub.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Hostname(), ub.Hostname())
}

func fieldsOrList(name string) []string {
	raw := get(name, "")
	if raw == "" {
		return nil
	}
	var out []string
	for _, s := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "relay"
	}
	return h
}

func get(name, def string) string {
	if v, ok := os.LookupEnv(name); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func getBool(name string, def bool) bool {
	v := get(name, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func getInt64(name string, def int64) int64 {
	v := get(name, "")
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

func getDuration(name string, def time.Duration) time.Duration {
	v := get(name, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

func list(name string) []string {
	var out []string
	for _, s := range strings.Split(get(name, ""), ",") {
		if s = strings.TrimSpace(strings.ToLower(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// key decodes a base64 (std or url) 32-byte key.
func key(name string, required bool) ([]byte, error) {
	v := get(name, "")
	if v == "" {
		if required {
			return nil, fmt.Errorf("%s is required (32 random bytes, base64)", name)
		}
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(v)
	}
	if err != nil {
		return nil, fmt.Errorf("%s is not valid base64", name)
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("%s must decode to 32 bytes, got %d", name, len(b))
	}
	return b, nil
}

// sessionKey decodes an Ed25519 private key given as base64 (std or url):
// the 32-byte seed or the 64-byte private key.
func sessionKey(name string) (ed25519.PrivateKey, error) {
	v := get(name, "")
	if v == "" {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(v, "="))
	}
	if err != nil {
		return nil, fmt.Errorf("%s is not valid base64", name)
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		k := ed25519.PrivateKey(b)
		if !ed25519.NewKeyFromSeed(k.Seed()).Equal(k) {
			return nil, fmt.Errorf("%s is not a consistent Ed25519 private key", name)
		}
		return k, nil
	}
	return nil, fmt.Errorf("%s must decode to a 32-byte Ed25519 seed or a 64-byte private key, got %d bytes", name, len(b))
}
