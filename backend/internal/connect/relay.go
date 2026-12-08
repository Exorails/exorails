package connect

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/ids"
)

// RelayOptions configures a Relay.
type RelayOptions struct {
	Store Store
	// Redis holds presence (connect:online:<machine> = relay id); nil skips it.
	Redis *redis.Client
	// Secret is expected in X-Relay-Secret on internal dial requests.
	Secret string
	// ID identifies this relay in presence keys and events (hostname).
	ID     string
	Logger *slog.Logger
	// MaxStreams caps concurrent streams per machine (DefaultMaxStreams).
	MaxStreams int
	// OnDisconnected is invoked asynchronously when a machine goes offline
	// (not when replaced by a newer connection from the same machine).
	OnDisconnected func(orgID, machineID, machineName, reason string)
}

// Relay terminates agent connections and brokers streams for the gateway.
// One process holds the live sessions of the machines connected to it; the
// gateway finds a machine's relay through the Redis presence key.
type Relay struct {
	store          Store
	rdb            *redis.Client
	secret         string
	id             string
	log            *slog.Logger
	max            int
	onDisconnected func(orgID, machineID, machineName, reason string)

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	seq    atomic.Uint64

	mu       sync.Mutex
	sessions map[string]*agentConn // machine id → live session

	online  prometheus.Gauge
	streams *prometheus.CounterVec
	seconds prometheus.Histogram
}

type agentConn struct {
	id      uint64
	machine *Machine
	version string
	ws      *websocket.Conn
	sess    *yamux.Session
	stop    context.CancelFunc
	streams atomic.Int32
}

func (ac *agentConn) close() {
	ac.stop()
	_ = ac.sess.Close()
	_ = ac.ws.CloseNow()
}

// NewRelay builds a relay; call Handler to serve it and Shutdown to stop.
func NewRelay(o RelayOptions) *Relay {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.MaxStreams <= 0 {
		o.MaxStreams = DefaultMaxStreams
	}
	if o.ID == "" {
		o.ID, _ = os.Hostname()
		if o.ID == "" {
			o.ID = "relay"
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Relay{
		store: o.Store, rdb: o.Redis, secret: o.Secret, id: o.ID, log: o.Logger, max: o.MaxStreams,
		onDisconnected: o.OnDisconnected,
		ctx:            ctx, cancel: cancel, sessions: map[string]*agentConn{},
	}
	r.online, r.streams, r.seconds = relayMetrics()
	return r
}

var (
	metricsOnce sync.Once
	mOnline     prometheus.Gauge
	mStreams    *prometheus.CounterVec
	mSeconds    prometheus.Histogram
)

// relayMetrics registers the process-wide collectors once.
func relayMetrics() (prometheus.Gauge, *prometheus.CounterVec, prometheus.Histogram) {
	metricsOnce.Do(func() {
		mOnline = prometheus.NewGauge(prometheus.GaugeOpts{Name: "exorails_connect_machines_online", Help: "Agents connected to this relay"})
		mStreams = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "exorails_connect_streams_total", Help: "Stream open attempts by result"}, []string{"result"})
		mSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "exorails_connect_stream_seconds", Help: "Lifetime of proxied streams", Buckets: prometheus.ExponentialBuckets(0.05, 2, 16)})
		prometheus.MustRegister(mOnline, mStreams, mSeconds)
	})
	return mOnline, mStreams, mSeconds
}

// Handler serves the agent, internal dial, health and metrics endpoints.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+AgentPath, r.handleAgent)
	mux.HandleFunc("GET "+DialPath, r.handleDial)
	mux.HandleFunc("GET "+HealthPath, r.handleHealth)
	mux.Handle("GET /metrics", promhttp.Handler())
	return mux
}

// Online is the number of machines connected to this relay.
func (r *Relay) Online() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions)
}

// Connected reports whether machineID has a live session here.
func (r *Relay) Connected(machineID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.sessions[machineID]
	return ok
}

// Shutdown closes every agent session and waits for their bookkeeping.
func (r *Relay) Shutdown(ctx context.Context) {
	r.cancel()
	r.mu.Lock()
	conns := make([]*agentConn, 0, len(r.sessions))
	for _, ac := range r.sessions {
		conns = append(conns, ac)
	}
	r.mu.Unlock()
	for _, ac := range conns {
		ac.close()
	}
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// ---- agent side -----------------------------------------------------------

func (r *Relay) handleAgent(w http.ResponseWriter, req *http.Request) {
	tok := bearer(req)
	if !ValidToken(tok) {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	lctx, lcancel := context.WithTimeout(req.Context(), 5*time.Second)
	m, err := r.store.MachineByTokenHash(lctx, ids.Hash(tok))
	lcancel()
	if err != nil || m == nil {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if m.Status != "active" {
		jsonError(w, http.StatusForbidden, "machine disabled")
		return
	}
	version := clip(req.Header.Get(VersionHeader), 64)
	addrs := ParseAddrs(clip(req.Header.Get(AddrsHeader), 1024))
	hostname := CleanHostname(req.Header.Get(HostHeader))
	ip := clientIP(req)

	ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		r.log.Debug("agent accept", "machine", m.ID, "err", err)
		return
	}
	// The request context is unusable after the hijack: bind the session to
	// the relay's lifetime instead.
	ws.SetReadLimit(maxFrame)
	sctx, stop := context.WithCancel(r.ctx)
	nc := websocket.NetConn(sctx, ws, websocket.MessageBinary)
	sess, err := yamux.Client(nc, yamuxConfig())
	if err != nil {
		stop()
		_ = ws.Close(websocket.StatusInternalError, "mux")
		return
	}
	ac := &agentConn{id: r.seq.Add(1), machine: m, version: version, ws: ws, sess: sess, stop: stop}
	r.wg.Add(1)
	defer r.wg.Done()

	r.register(ac)
	r.touch(m.ID, version)
	if nr, ok := r.store.(NetworkReporter); ok {
		nctx, ncancel := context.WithTimeout(r.ctx, 5*time.Second)
		if err := nr.SetMachineNetwork(nctx, m.ID, hostname, addrs); err != nil {
			r.log.Warn("machine network", "machine", m.ID, "err", err)
		}
		ncancel()
	}
	r.event(m.ID, "connected", map[string]any{"relay": r.id, "version": version, "ip": ip})
	r.setPresence(m.ID)
	r.log.Info("agent connected", "machine", m.ID, "org", m.OrgID, "version", version)

	tick := time.NewTicker(PresenceRefresh)
	defer tick.Stop()
	reason, n := "closed", 0
loop:
	for {
		select {
		case <-sess.CloseChan():
			break loop
		case <-sctx.Done():
			reason = "relay shutdown"
			break loop
		case <-tick.C:
			if !r.current(ac) {
				continue
			}
			r.setPresence(m.ID)
			if n++; n%4 == 0 {
				r.touch(m.ID, version)
			}
		}
	}
	wentOffline := r.unregister(ac)
	if wentOffline {
		r.clearPresence(m.ID)
	} else {
		reason = "replaced"
	}
	ac.close()
	r.event(m.ID, "disconnected", map[string]any{"relay": r.id, "reason": reason})
	r.log.Info("agent disconnected", "machine", m.ID, "reason", reason)
	if wentOffline && r.onDisconnected != nil && reason != "relay shutdown" {
		go r.onDisconnected(m.OrgID, m.ID, m.Name, reason)
	}
}

// register installs ac as the machine's live session, replacing (and
// closing) a previous one: a reconnecting agent must not be blocked by its
// own stale connection.
func (r *Relay) register(ac *agentConn) {
	r.mu.Lock()
	old := r.sessions[ac.machine.ID]
	r.sessions[ac.machine.ID] = ac
	r.online.Set(float64(len(r.sessions)))
	r.mu.Unlock()
	if old != nil {
		old.close()
	}
}

// unregister removes ac if it is still the machine's current session.
func (r *Relay) unregister(ac *agentConn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[ac.machine.ID] != ac {
		return false
	}
	delete(r.sessions, ac.machine.ID)
	r.online.Set(float64(len(r.sessions)))
	return true
}

func (r *Relay) current(ac *agentConn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[ac.machine.ID] == ac
}

func (r *Relay) session(machineID string) *agentConn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[machineID]
}

// ---- gateway side ---------------------------------------------------------

func (r *Relay) handleDial(w http.ResponseWriter, req *http.Request) {
	if r.secret == "" || !ids.Equal(req.Header.Get(SecretHeader), r.secret) {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		jsonError(w, http.StatusBadRequest, "websocket upgrade required")
		return
	}
	q := req.URL.Query()
	machineID, envID := strings.TrimSpace(q.Get("machine")), strings.TrimSpace(q.Get("env"))
	target, err := NormalizeTarget(q.Get("target"))
	if machineID == "" || envID == "" || err != nil {
		jsonError(w, http.StatusBadRequest, "machine, env and target=host:port are required")
		return
	}
	actx, acancel := context.WithTimeout(req.Context(), 5*time.Second)
	route, err := r.store.AllowedRoute(actx, machineID, envID, target)
	acancel()
	if err != nil || route == nil {
		r.streams.WithLabelValues("denied").Inc()
		r.event(machineID, "stream_denied", map[string]any{"env": envID, "target": target, "reason": "not allowed"})
		jsonError(w, http.StatusForbidden, "route not allowed")
		return
	}
	ac := r.session(machineID)
	if ac == nil {
		r.streams.WithLabelValues("offline").Inc()
		jsonError(w, http.StatusServiceUnavailable, "machine offline")
		return
	}
	if int(ac.streams.Load()) >= r.max {
		r.streams.WithLabelValues("limited").Inc()
		jsonError(w, http.StatusTooManyRequests, "too many streams")
		return
	}
	ac.streams.Add(1)
	defer ac.streams.Add(-1)

	st, err := ac.sess.Open()
	if err != nil {
		r.streams.WithLabelValues("error").Inc()
		jsonError(w, http.StatusServiceUnavailable, "machine offline")
		return
	}
	_ = st.SetDeadline(time.Now().Add(openTimeout))
	br := bufio.NewReaderSize(st, 32<<10)
	var line string
	if err = writeLine(st, "OPEN "+target); err == nil {
		line, err = readLine(br)
	}
	if err != nil {
		_ = st.Close()
		r.streams.WithLabelValues("error").Inc()
		jsonError(w, http.StatusBadGateway, "agent did not answer")
		return
	}
	if line != "OK" {
		_ = st.Close()
		msg := strings.TrimSpace(strings.TrimPrefix(line, "ERR"))
		if msg == "" {
			msg = "refused"
		}
		r.streams.WithLabelValues("agent_refused").Inc()
		r.event(machineID, "stream_denied", map[string]any{"env": envID, "route": route.ID, "target": target, "reason": "agent: " + clip(msg, 200)})
		jsonError(w, http.StatusBadGateway, "agent refused: "+clip(msg, 200))
		return
	}
	_ = st.SetDeadline(time.Time{})
	r.streams.WithLabelValues("ok").Inc()
	r.event(machineID, "stream_open", map[string]any{"env": envID, "route": route.ID, "name": route.Name, "target": target})

	ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		_ = st.Close()
		return
	}
	ws.SetReadLimit(maxFrame)
	sctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	nc := websocket.NetConn(sctx, ws, websocket.MessageBinary)
	start := time.Now()
	_, _ = join(nc, nil, st, br)
	r.seconds.Observe(time.Since(start).Seconds())
}

func (r *Relay) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "relay": r.id, "machines": r.Online()})
}

// ---- bookkeeping ----------------------------------------------------------

func (r *Relay) touch(machineID, version string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.store.TouchMachine(ctx, machineID, version); err != nil {
		r.log.Warn("touch machine", "machine", machineID, "err", err)
	}
}

func (r *Relay) event(machineID, kind string, meta map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.store.InsertMachineEvent(ctx, machineID, kind, meta); err != nil {
		r.log.Warn("machine event", "machine", machineID, "kind", kind, "err", err)
	}
}

func (r *Relay) setPresence(machineID string) {
	if r.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.rdb.Set(ctx, PresenceKey(machineID), r.id, PresenceTTL).Err(); err != nil {
		r.log.Warn("presence", "machine", machineID, "err", err)
	}
}

// delIfOwner deletes the presence key only when it still points at this
// relay, so a stale session never erases a newer one held elsewhere.
var delIfOwner = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`)

func (r *Relay) clearPresence(machineID string) {
	if r.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := delIfOwner.Run(ctx, r.rdb, []string{PresenceKey(machineID)}, r.id).Err(); err != nil && err != redis.Nil {
		r.log.Warn("presence clear", "machine", machineID, "err", err)
	}
}

// ---- helpers --------------------------------------------------------------

func bearer(req *http.Request) string {
	h := req.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func clientIP(req *http.Request) string {
	if v := req.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}
	if v := req.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n]
	}
	return s
}
