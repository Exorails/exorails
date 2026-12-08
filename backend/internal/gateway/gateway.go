package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/upstream"
	"github.com/Exorails/exorails/backend/internal/vault"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

// Gateway is the MCP-facing service.
type Gateway struct {
	cfg        *config.Config
	st         *store.Store
	rdb        *redis.Client
	resolver   *Resolver
	creds      *creds.Resolver
	pool       *pool
	conns      *connPool // connector sessions (PostgreSQL, Redis, SSH…)
	dialer     *upstream.Dialer
	calls      *callLog
	usage      *usage
	servers    *serverCache
	handler    http.Handler
	metrics    *metrics
	mailer     mailer.Mailer
	webhooks   *webhooks.Dispatcher
	browser    BrowserRunner
	version    string
	appURL     string
	maxTimeout time.Duration

	statusMu sync.Mutex
	status   map[string]time.Time // last status write per server (debounce)
}

type ctxKey int

const envCtxKey ctxKey = 1

// New wires the gateway.
func New(cfg *config.Config, st *store.Store, rdb *redis.Client, v *vault.Vault, m mailer.Mailer) *Gateway {
	guard := &netguard.Guard{AllowPrivate: cfg.SSRFAllowPrivate}
	d := upstream.NewDialer(guard, cfg.GitSHA)
	res := NewResolver(st, rdb)
	res.selfHosted = cfg.SelfHosted
	g := &Gateway{
		cfg: cfg, st: st, rdb: rdb, dialer: d, mailer: m,
		resolver:   res,
		creds:      creds.New(v, guard, st, rdb),
		pool:       newPool(d, cfg.UpstreamIdleTimeout),
		conns:      newConnPool(5 * time.Minute),
		calls:      newCallLog(st, 20000),
		usage:      &usage{rdb: rdb},
		servers:    &serverCache{m: map[string]*envServer{}},
		metrics:    newMetrics(),
		webhooks:   webhooks.New(st, v, guard, cfg.PublicAppURL),
		version:    cfg.GitSHA,
		appURL:     cfg.PublicAppURL,
		maxTimeout: cfg.UpstreamTimeout,
		status:     map[string]time.Time{},
	}
	g.creds.OnGrantExpired = g.grantExpired
	g.creds.OnInvalidate = func(envID string) { InvalidateEnv(context.Background(), rdb, envID) }
	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		ec, _ := r.Context().Value(envCtxKey).(*EnvContext)
		if ec == nil {
			return nil
		}
		return g.build(ec).server
	}, &mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	g.handler = g.wrap(mcpHandler)
	return g
}

// Dialer exposes the upstream dialer (probes from the API share it).
func (g *Gateway) Dialer() *upstream.Dialer { return g.dialer }

// Run starts background loops until ctx ends.
func (g *Gateway) Run(ctx context.Context) {
	go g.calls.run(ctx)
	if g.rdb != nil {
		go cache.Subscribe(ctx, g.rdb, func(msg string) {
			g.resolver.Invalidate(msg)
			if strings.HasPrefix(msg, "env:") {
				g.creds.Forget(msg[4:])
				g.servers.mu.Lock()
				delete(g.servers.m, msg[4:])
				g.servers.mu.Unlock()
				g.conns.dropEnv(msg[4:])
			}
		})
	}
	go g.conns.reap(ctx)
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				g.pool.reap()
				g.metrics.poolSize.Set(float64(g.pool.size()))
				g.metrics.connSessions.Set(float64(g.conns.size()))
				g.metrics.dropped.Set(float64(g.calls.dropped.Load()))
			}
		}
	}()
}

// Shutdown drains the call log and closes upstream sessions.
func (g *Gateway) Shutdown() {
	g.pool.closeAll()
	g.calls.wait()
}

// Routes returns the HTTP mux: MCP endpoint, health and metrics.
func (g *Gateway) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", g.health)
	mux.HandleFunc("GET /health/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"service": "gateway", "version": g.version})
	})
	mux.Handle("GET /metrics", promhttp.HandlerFor(prometheus.DefaultGatherer, promhttp.HandlerOpts{}))
	g.oauthRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.Method == http.MethodGet {
			target := g.cfg.PublicWebURL
			if target == "" {
				target = "https://exorails.net"
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	mux.Handle("/e/", g.handler)
	return mux
}

func (g *Gateway) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	status := map[string]any{"ok": true, "version": g.version}
	if err := g.st.Pool().Ping(ctx); err != nil {
		status["ok"], status["db"] = false, err.Error()
	}
	if g.rdb != nil {
		if err := g.rdb.Ping(ctx).Err(); err != nil {
			status["ok"], status["redis"] = false, err.Error()
		}
	}
	code := 200
	if status["ok"] != true {
		code = 503
	}
	writeJSON(w, code, status)
}

// rpcError is a minimal JSON-RPC error envelope for pre-protocol failures.
func rpcError(w http.ResponseWriter, code int, id any, rpcCode int, msg string, extra map[string]any) {
	body := map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": rpcCode, "message": msg}}
	if extra != nil {
		body["error"].(map[string]any)["data"] = extra
	}
	writeJSON(w, code, body)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// wrap resolves the environment, enforces rate limits and quotas, then
// hands the request to the MCP handler.
func (g *Gateway) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// /e/<public id>/<token>[/]  or  /e/<public id> with a Bearer token.
		parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/e/"), "/"), "/")
		if len(parts) < 1 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		envID := parts[0]
		token := ""
		if len(parts) >= 2 {
			token = parts[1]
		}
		viaBearer := token == ""
		w.Header().Set("Cache-Control", "no-store")

		if r.Method == http.MethodOptions {
			corsHeaders(w)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost {
			// Stateless MCP: GET/DELETE are not served; an OAuth-less client
			// probing with GET gets a clear hint.
			if r.Method == http.MethodGet {
				if viaBearer && bearerToken(r) == "" {
					g.unauthorized(w, envID, "authorization required")
					return
				}
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "MCP endpoint: send JSON-RPC over POST (Streamable HTTP)"})
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if viaBearer {
			token = bearerToken(r)
			if token == "" {
				g.metrics.requests.WithLabelValues("auth", "401").Inc()
				g.unauthorized(w, envID, "authorization required")
				return
			}
		}

		ec, err := g.resolver.Resolve(r.Context(), envID, token)
		if err != nil {
			g.metrics.requests.WithLabelValues("auth", "401").Inc()
			switch {
			case errors.Is(err, ErrSuspended):
				rpcError(w, http.StatusForbidden, nil, -32001, "This environment is paused: "+strings.TrimPrefix(err.Error(), ErrSuspended.Error()+": ")+". Manage it at "+g.appURL, nil)
			case errors.Is(err, ErrOrgSuspended):
				contact := "Contact support@exorails.net."
				if g.cfg.SelfHosted {
					contact = "Contact your instance administrator."
				}
				rpcError(w, http.StatusForbidden, nil, -32001, "This organization is suspended. "+contact, nil)
			case errors.Is(err, ErrExpired) && viaBearer:
				g.unauthorized(w, envID, "token expired: sign in again, or get the current URL from the dashboard")
			case errors.Is(err, ErrExpired):
				w.Header().Set("WWW-Authenticate", `Bearer realm="exorails", error="invalid_token", error_description="environment URL expired"`)
				rpcError(w, http.StatusUnauthorized, nil, -32001, g.expiredMessage(err), nil)
			case errors.Is(err, ErrUnauthorized) && viaBearer:
				g.unauthorized(w, envID, "token is invalid, expired or revoked")
			case errors.Is(err, ErrUnauthorized):
				w.Header().Set("WWW-Authenticate", `Bearer realm="exorails", error="invalid_token", error_description="unknown or rotated environment URL"`)
				rpcError(w, http.StatusUnauthorized, nil, -32001, "Unknown or rotated environment URL. Copy the current URL from the dashboard at "+g.appURL, nil)
			default:
				slog.Error("gateway: resolve", "err", err)
				rpcError(w, http.StatusServiceUnavailable, nil, -32000, "Exorails is temporarily unavailable", nil)
			}
			return
		}

		// Environment access rules: how the token was presented, and where from.
		if err := g.checkPolicy(ec, !viaBearer); err != nil {
			g.metrics.requests.WithLabelValues("policy", "401").Inc()
			g.unauthorized(w, envID, err.Error())
			return
		}
		if err := g.checkClientIP(r, ec); err != nil {
			g.metrics.requests.WithLabelValues("policy", "403").Inc()
			rpcError(w, http.StatusForbidden, nil, -32001, err.Error(), nil)
			return
		}

		// Per-token rate limit (all methods).
		if g.rdb != nil {
			ok, _ := cache.Allow(r.Context(), g.rdb, "tok:"+ec.Key.ID, int64(g.cfg.GatewayRatePerSecond), time.Second)
			if !ok {
				g.metrics.requests.WithLabelValues("ratelimit", "429").Inc()
				w.Header().Set("Retry-After", "1")
				rpcError(w, http.StatusTooManyRequests, nil, -32029, "Too many requests on this environment URL; slow down.", nil)
				return
			}
		}

		// Peek the method: quota applies to tools/call only.
		body, err := io.ReadAll(io.LimitReader(r.Body, g.cfg.MaxRequestBodyBytes+1))
		if err != nil || int64(len(body)) > g.cfg.MaxRequestBodyBytes {
			rpcError(w, http.StatusRequestEntityTooLarge, nil, -32600, "request too large", nil)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		method, id := peekMethod(body, r.Header.Get("Mcp-Method"))
		if method == "tools/call" {
			n, err := g.usage.count(r.Context(), ec.Org.ID)
			if err == nil && !ec.Limits.Allows(n) {
				g.metrics.requests.WithLabelValues(method, "429").Inc()
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter()))
				rpcError(w, http.StatusTooManyRequests, id, -32029, g.quotaMessage(ec), map[string]any{"plan": ec.Limits.PlanCode, "calls": n, "cap": ec.Limits.CallCap})
				g.calls.record(model.Call{TS: start, OrgID: ec.Org.ID, EnvID: ec.Env.ID, KeyID: &ec.Key.ID, ToolName: peekToolName(body, r.Header.Get("Mcp-Name")), Agent: prettyAgent(r.UserAgent()), Status: model.CallQuota, LatencyMs: int(time.Since(start).Milliseconds())})
				return
			}
		}

		ctx := context.WithValue(r.Context(), envCtxKey, ec)
		rec := &statusRecorder{ResponseWriter: w, code: 200}
		next.ServeHTTP(rec, r.WithContext(ctx))
		g.metrics.requests.WithLabelValues(method, strconv.Itoa(rec.code)).Inc()
		g.metrics.latency.WithLabelValues(method).Observe(time.Since(start).Seconds())
		g.touchKey(ec.Key.ID)
	})
}

// peekMethod extracts the JSON-RPC method (and id) from a request body.
func peekMethod(body []byte, headerMethod string) (string, any) {
	var msg struct {
		Method string `json:"method"`
		ID     any    `json:"id"`
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []json.RawMessage
		if json.Unmarshal(trimmed, &arr) == nil && len(arr) > 0 {
			trimmed = arr[0]
		}
	}
	if json.Unmarshal(trimmed, &msg) == nil && msg.Method != "" {
		return msg.Method, msg.ID
	}
	return headerMethod, msg.ID
}

func peekToolName(body []byte, headerName string) string {
	var msg struct {
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if json.Unmarshal(bytes.TrimSpace(body), &msg) == nil && msg.Params.Name != "" {
		return msg.Params.Name
	}
	return headerName
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(c int) {
	s.code = c
	s.ResponseWriter.WriteHeader(c)
}

// Flush keeps SSE streaming working through the recorder.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// touchKey debounces last_used_at writes per key.
func (g *Gateway) touchKey(keyID string) {
	g.statusMu.Lock()
	last, ok := g.status["key:"+keyID]
	if ok && time.Since(last) < time.Minute {
		g.statusMu.Unlock()
		return
	}
	g.status["key:"+keyID] = time.Now()
	g.statusMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = g.st.TouchEnvKeys(ctx, []string{keyID})
	}()
}

// markStatus updates a tool server status, debounced to one write/minute.
func (g *Gateway) markStatus(serverID, status, reason string) {
	g.statusMu.Lock()
	key := "srv:" + serverID + ":" + status
	if last, ok := g.status[key]; ok && time.Since(last) < time.Minute {
		g.statusMu.Unlock()
		return
	}
	g.status[key] = time.Now()
	if len(g.status) > 100000 {
		g.status = map[string]time.Time{}
	}
	g.statusMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := g.st.SetToolServerStatus(ctx, serverID, status, reason); err != nil {
			slog.Warn("gateway: status update", "server", serverID, "err", err)
		}
	}()
}

// billingCurrency is what an organization pays in: its subscription's
// currency, else the deployment's base currency.
func (g *Gateway) billingCurrency(org *model.Org) string {
	if org.BillingCurrency != "" {
		return org.BillingCurrency
	}
	return "eur"
}

// onCapReached emails the org owners once per month.
func (g *Gateway) onCapReached(ec *EnvContext) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		members, err := g.st.Members(ctx, ec.Org.ID)
		if err != nil {
			return
		}
		link := g.appURL + "/billing"
		for _, m := range members {
			if m.Role != model.RoleOwner {
				continue
			}
			var msg mailer.Message
			if ec.Limits.SpendCapCents != nil && ec.Limits.Features.Overage {
				msg = mailer.SpendCapReached(m.Email, plans.Money(*ec.Limits.SpendCapCents, g.billingCurrency(&ec.Org)), link)
			} else {
				msg = mailer.FreeExhausted(m.Email, link)
			}
			if err := g.mailer.Send(ctx, msg); err != nil {
				slog.Warn("gateway: cap email", "err", err)
			}
		}
	}()
}

// ---- metrics ----

type metrics struct {
	requests       *prometheus.CounterVec
	latency        *prometheus.HistogramVec
	toolCalls      *prometheus.CounterVec
	connectorCalls *prometheus.CounterVec
	connectorOpen  *prometheus.HistogramVec
	poolSize       prometheus.Gauge
	connSessions   prometheus.Gauge
	dropped        prometheus.Gauge
}

func newMetrics() *metrics {
	m := &metrics{
		requests:       prometheus.NewCounterVec(prometheus.CounterOpts{Name: "exorails_gateway_requests_total", Help: "MCP HTTP requests by method and status"}, []string{"method", "status"}),
		latency:        prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "exorails_gateway_request_seconds", Help: "MCP request latency", Buckets: prometheus.ExponentialBuckets(0.005, 2, 14)}, []string{"method"}),
		toolCalls:      prometheus.NewCounterVec(prometheus.CounterOpts{Name: "exorails_gateway_tool_calls_total", Help: "Proxied tool calls by outcome"}, []string{"status"}),
		connectorCalls: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "exorails_gateway_connector_calls_total", Help: "Connector tool calls by connector type and outcome"}, []string{"connector", "status"}),
		connectorOpen:  prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "exorails_gateway_connector_open_seconds", Help: "Time to open a connector session", Buckets: prometheus.ExponentialBuckets(0.01, 2, 12)}, []string{"connector"}),
		poolSize:       prometheus.NewGauge(prometheus.GaugeOpts{Name: "exorails_gateway_upstream_sessions", Help: "Open upstream sessions"}),
		connSessions:   prometheus.NewGauge(prometheus.GaugeOpts{Name: "exorails_gateway_connector_sessions", Help: "Open connector sessions"}),
		dropped:        prometheus.NewGauge(prometheus.GaugeOpts{Name: "exorails_gateway_calllog_dropped_total", Help: "Call log rows dropped under pressure"}),
	}
	for _, c := range []prometheus.Collector{m.requests, m.latency, m.toolCalls, m.connectorCalls, m.connectorOpen, m.poolSize, m.connSessions, m.dropped} {
		_ = prometheus.Register(c)
	}
	return m
}

// SetBrowser overrides the browser service (used in tests).
func (g *Gateway) SetBrowser(b BrowserRunner) { g.browser = b }
