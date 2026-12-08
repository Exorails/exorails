package connect

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

// SystemConfigPath is where the agent keeps its enrollment on Linux.
const SystemConfigPath = "/etc/exorails/connect.json"

// AgentConfig is the persisted enrollment (0600).
type AgentConfig struct {
	MachineID    string `json:"machineId"`
	MachineToken string `json:"machineToken"`
	RelayURL     string `json:"relayUrl"`
	APIURL       string `json:"apiUrl"`
	Name         string `json:"name,omitempty"`
	// AllowLoopback lets routes target 127.0.0.1/::1 (agent on the database
	// host). Link-local and metadata addresses stay refused.
	AllowLoopback bool `json:"allowLoopback,omitempty"`
}

// DefaultConfigPath is /etc/exorails/connect.json for root (or when it
// already exists), else ~/.config/exorails/connect.json.
func DefaultConfigPath() string {
	if os.Geteuid() == 0 {
		return SystemConfigPath
	}
	// Any error other than "it is not there" — typically a service-user-only
	// /etc/exorails — still means the machine is enrolled system-wide. Keep
	// pointing at it so the commands say so, instead of falling back to the
	// home directory and reporting a machine that is running as not enrolled.
	if _, err := os.Stat(SystemConfigPath); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return SystemConfigPath
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return SystemConfigPath
	}
	return filepath.Join(home, ".config", "exorails", "connect.json")
}

// LoadAgentConfig reads and validates an enrollment file.
func LoadAgentConfig(path string) (*AgentConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c AgentConfig
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.MachineID == "" || !ValidToken(c.MachineToken) || c.RelayURL == "" || c.APIURL == "" {
		return nil, fmt.Errorf("%s: incomplete enrollment, run `exorails-connect up --token …` again", path)
	}
	return &c, nil
}

// SaveAgentConfig writes the enrollment atomically with owner-only access.
func SaveAgentConfig(path string, c *AgentConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// StatePath picks where the agent publishes its status: /run/exorails when
// writable (systemd RuntimeDirectory), else next to the config file.
func StatePath(configPath string) string {
	dir := "/run/exorails"
	p := filepath.Join(dir, "connect.state.json")
	if _, err := os.Stat(p); err == nil || writableDir(dir) {
		return p
	}
	return strings.TrimSuffix(configPath, ".json") + ".state.json"
}

// CanWriteConfig reports whether an enrollment could be saved at path, so a
// command can refuse before spending a one-time token it would not be able
// to store.
func CanWriteConfig(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if !writableDir(dir) {
		return fmt.Errorf("%s is not writable", dir)
	}
	return nil
}

func writableDir(dir string) bool {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// ---- enrollment -----------------------------------------------------------

// EnrollRequest is what the agent posts to /v1/connect/enroll.
type EnrollRequest struct {
	Token   string `json:"token"`
	Name    string `json:"name"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Version string `json:"version"`
	// Replaces is the machine token this agent held before, so the control
	// plane can retire that registration instead of leaving a twin behind.
	Replaces string `json:"replaces,omitempty"`
}

// EnrollResponse is the control plane's answer.
type EnrollResponse struct {
	MachineID    string `json:"machineId"`
	MachineToken string `json:"machineToken"`
	RelayURL     string `json:"relayUrl"`
	APIURL       string `json:"apiUrl"`
	// Gateway is the name of the gateway the machine was attached to and
	// ConsoleURL its Private network page, where the routes are declared.
	// Both are optional and only ever shown to the person.
	Gateway    string `json:"gateway,omitempty"`
	ConsoleURL string `json:"consoleUrl,omitempty"`
}

// ErrEnrollmentGone means the control plane no longer knows the machine
// this enrollment describes: it was deleted, or its token was revoked.
var ErrEnrollmentGone = errors.New("this machine is no longer registered")

// CheckEnrollment asks the control plane whether a stored enrollment is
// still live. It answers the machine and how many environments use it when
// it is, ErrEnrollmentGone when the credential is refused, and any other
// error when the answer is unknown (offline, API down) so the caller can
// stay cautious.
func CheckEnrollment(ctx context.Context, cfg *AgentConfig) (*MeResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.APIURL, "/")+"/v1/connect/me", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.MachineToken)
	req.Header.Set("User-Agent", "exorails-connect")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusOK:
		var me MeResponse
		if err := json.Unmarshal(data, &me); err != nil {
			return nil, errors.New("unexpected response from the control plane")
		}
		return &me, nil
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusNotFound:
		return nil, ErrEnrollmentGone
	default:
		return nil, errors.New(apiMessage(resp.StatusCode, data))
	}
}

// Enroll exchanges a one-time enrollment token for a machine token.
func Enroll(ctx context.Context, apiURL, token, name, version, replaces string) (*EnrollResponse, error) {
	apiURL = strings.TrimRight(strings.TrimSpace(apiURL), "/")
	if apiURL == "" {
		return nil, errors.New("api URL is required")
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("enrollment token is required")
	}
	body, _ := json.Marshal(EnrollRequest{Token: strings.TrimSpace(token), Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, Version: version, Replaces: replaces})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/v1/connect/enroll", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "exorails")
	req.Header.Set("User-Agent", "exorails-connect/"+version)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach the Exorails API: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("enrollment failed: %s", apiMessage(resp.StatusCode, data))
	}
	var out EnrollResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errors.New("enrollment failed: unexpected response")
	}
	if out.MachineID == "" || !ValidToken(out.MachineToken) || out.RelayURL == "" {
		return nil, errors.New("enrollment failed: incomplete response")
	}
	if out.APIURL == "" {
		out.APIURL = apiURL
	}
	out.ConsoleURL = webLink(out.ConsoleURL)
	return &out, nil
}

// webLink keeps a link meant for the terminal only when it is a plain http(s)
// address: it is printed as received.
func webLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(raw) > 512 {
		return ""
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f || !unicode.IsPrint(r) {
			return ""
		}
	}
	return raw
}

// apiMessage extracts the human message from an API error. The API answers
// {"error":{"code":…,"message":…}}; older shapes put a string in "error" or
// a message at the top level. Falling through to the status text turns a
// precise reason ("token already used") into "Unauthorized", so all three
// shapes are read.
func apiMessage(code int, data []byte) string {
	var j struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(data, &j) == nil {
		var nested struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(j.Error, &nested) == nil && nested.Message != "" {
			return nested.Message
		}
		var flat string
		if json.Unmarshal(j.Error, &flat) == nil && flat != "" {
			return flat
		}
		if j.Message != "" {
			return j.Message
		}
	}
	return http.StatusText(code)
}

// ---- agent ----------------------------------------------------------------

// MeResponse is GET /v1/connect/me: the machine and its routes.
type MeResponse struct {
	Machine Machine `json:"machine"`
	Routes  []Route `json:"routes"`
	// EnvCount is how many environments use this machine. Zero means it was
	// detached from every one of them, which is what re-running the
	// installer with a fresh token is meant to repair.
	EnvCount int `json:"envCount"`
}

// AgentState is what the agent publishes for `exorails-connect status`.
type AgentState struct {
	MachineID     string    `json:"machineId"`
	Name          string    `json:"name,omitempty"`
	Version       string    `json:"version"`
	RelayURL      string    `json:"relayUrl"`
	Connected     bool      `json:"connected"`
	LastHandshake time.Time `json:"lastHandshake,omitzero"`
	LastError     string    `json:"lastError,omitempty"`
	Routes        []Route   `json:"routes"`
	StreamsOpen   int       `json:"streamsOpen"`
	StreamsTotal  int64        `json:"streamsTotal"`
	BytesIn       int64        `json:"bytesIn"`
	BytesOut      int64        `json:"bytesOut"`
	Metrics       *HostMetrics `json:"metrics,omitempty"`
	StartedAt     time.Time    `json:"startedAt,omitzero"`
	UpdatedAt     time.Time    `json:"updatedAt"`
}

// AgentOptions tunes an Agent.
type AgentOptions struct {
	Version string
	Logger  *slog.Logger
	// StatePath receives the AgentState JSON; empty disables it.
	StatePath string
	// AllowLoopback mirrors AgentConfig.AllowLoopback (either enables it).
	AllowLoopback bool
	MaxStreams    int
	RouteRefresh    time.Duration // default 60 s
	StateInterval   time.Duration // default 15 s
	MetricsInterval time.Duration // default 15 s
}

// Agent keeps the tunnel up and serves streams to its routes.
type Agent struct {
	cfg     *AgentConfig
	opt     AgentOptions
	log     *slog.Logger
	api     *http.Client
	ws      *http.Client
	dial    *net.Dialer
	metrics *hostMetricsReader

	routes  atomic.Pointer[[]Route]
	streams atomic.Int32
	// Counters for the live view: streams opened since start and the bytes
	// each way (in = towards the machine's targets, out = their answers).
	streamsTotal atomic.Int64
	bytesIn      atomic.Int64
	bytesOut     atomic.Int64

	missMu   sync.Mutex
	lastMiss time.Time // last refresh triggered by an unknown target

	startedAt time.Time

	mu    sync.Mutex
	state AgentState
}

// NewAgent builds an agent from an enrollment.
func NewAgent(cfg *AgentConfig, o AgentOptions) *Agent {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.MaxStreams <= 0 {
		o.MaxStreams = DefaultMaxStreams
	}
	if o.RouteRefresh <= 0 {
		o.RouteRefresh = time.Minute
	}
	if o.StateInterval <= 0 {
		o.StateInterval = 15 * time.Second
	}
	if o.MetricsInterval <= 0 {
		o.MetricsInterval = 15 * time.Second
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	o.AllowLoopback = o.AllowLoopback || cfg.AllowLoopback
	a := &Agent{
		cfg: cfg, opt: o, log: o.Logger,
		api:     &http.Client{Timeout: 15 * time.Second},
		metrics: newHostMetricsReader(),
		// The WebSocket handshake honours corporate proxies; the connection
		// itself is bounded by yamux keepalives, not by a client timeout.
		ws: &http.Client{Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		}},
		startedAt: time.Now(),
		state:     AgentState{MachineID: cfg.MachineID, Name: cfg.Name, Version: o.Version, RelayURL: cfg.RelayURL, Routes: []Route{}},
	}
	a.dial = &net.Dialer{Timeout: openTimeout, KeepAlive: 30 * time.Second, Control: a.control}
	a.routes.Store(&[]Route{})
	return a
}

// State returns a snapshot of the agent's status.
func (a *Agent) State() AgentState {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.state
	s.StreamsOpen = int(a.streams.Load())
	s.StreamsTotal = a.streamsTotal.Load()
	s.BytesIn, s.BytesOut = a.bytesIn.Load(), a.bytesOut.Load()
	s.StartedAt = a.startedAt
	s.UpdatedAt = time.Now().UTC()
	s.Routes = append([]Route(nil), *a.routes.Load()...)
	return s
}

// Run keeps the tunnel up until ctx is cancelled, reconnecting with
// exponential backoff (1 s → 60 s, jittered).
func (a *Agent) Run(ctx context.Context) error {
	go a.routeLoop(ctx)
	go a.stateLoop(ctx)
	go a.metricsLoop(ctx)
	backoff := time.Second
	for {
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			a.setConnected(false, "")
			a.writeState()
			return nil
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		a.setConnected(false, msg)
		a.writeState()
		wait := backoff
		if errors.Is(err, errAuth) {
			wait = time.Minute
		}
		wait = jitter(wait)
		a.log.Warn("disconnected", "err", err, "retry_in", wait.Round(time.Second))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

var errAuth = errors.New("machine token rejected")

// session runs one connection to the relay until it drops.
func (a *Agent) session(ctx context.Context) error {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+a.cfg.MachineToken)
	h.Set(VersionHeader, a.opt.Version)
	h.Set(AddrsHeader, strings.Join(LocalAddrs(), ","))
	if host, err := os.Hostname(); err == nil {
		h.Set(HostHeader, CleanHostname(host))
	}
	h.Set("User-Agent", "exorails-connect/"+a.opt.Version)
	hctx, hcancel := context.WithTimeout(ctx, 20*time.Second)
	ws, resp, err := websocket.Dial(hctx, a.cfg.RelayURL, &websocket.DialOptions{HTTPHeader: h, HTTPClient: a.ws, CompressionMode: websocket.CompressionDisabled})
	hcancel()
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				return fmt.Errorf("%w (re-enroll the machine)", errAuth)
			case http.StatusForbidden:
				return fmt.Errorf("%w: machine disabled in the dashboard", errAuth)
			default:
				return fmt.Errorf("relay answered %d", resp.StatusCode)
			}
		}
		return fmt.Errorf("connect to relay: %w", err)
	}
	ws.SetReadLimit(maxFrame)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	nc := websocket.NetConn(sctx, ws, websocket.MessageBinary)
	sess, err := yamux.Server(nc, yamuxConfig())
	if err != nil {
		_ = ws.CloseNow()
		return err
	}
	defer sess.Close()
	a.setConnected(true, "")
	a.writeState()
	a.log.Info("connected", "relay", a.cfg.RelayURL, "machine", a.cfg.MachineID)
	for {
		st, err := sess.Accept()
		if err != nil {
			return fmt.Errorf("session closed: %w", err)
		}
		go a.handleStream(st)
	}
}

// handleStream serves one OPEN request from the relay.
func (a *Agent) handleStream(st net.Conn) {
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(openTimeout))
	br := bufio.NewReaderSize(st, 32<<10)
	line, err := readLine(br)
	if err != nil {
		return
	}
	target, ok := strings.CutPrefix(line, "OPEN ")
	if !ok {
		_ = writeLine(st, "ERR bad request")
		return
	}
	if int(a.streams.Load()) >= a.opt.MaxStreams {
		_ = writeLine(st, "ERR too many streams")
		return
	}
	route, err := a.authorize(target)
	if err != nil {
		a.log.Warn("stream refused", "target", target, "reason", err)
		_ = writeLine(st, "ERR "+err.Error())
		return
	}
	dctx, cancel := context.WithTimeout(context.Background(), openTimeout)
	conn, err := a.dial.DialContext(dctx, "tcp", route.Target())
	cancel()
	if err != nil {
		msg := dialErrMessage(err)
		a.log.Warn("dial failed", "route", route.Name, "target", route.Target(), "err", err)
		_ = writeLine(st, "ERR "+msg)
		return
	}
	defer conn.Close()
	_ = st.SetDeadline(time.Time{})
	if err := writeLine(st, "OK"); err != nil {
		return
	}
	a.streams.Add(1)
	a.streamsTotal.Add(1)
	defer a.streams.Add(-1)
	a.log.Info("stream open", "route", route.Name, "target", route.Target())
	// a is the tunnel stream, b the local target: what the target sent back
	// leaves the machine, what the stream carried came in.
	out, in := join(st, br, conn, nil)
	a.bytesOut.Add(out)
	a.bytesIn.Add(in)
	a.log.Debug("stream closed", "route", route.Name)
}

// authorize matches the target against the current routes and applies the
// local address policy (defense in depth: the relay already checked).
func (a *Agent) authorize(target string) (*Route, error) {
	norm, err := NormalizeTarget(target)
	if err != nil {
		return nil, err
	}
	r := MatchRoute(*a.routes.Load(), norm)
	if r == nil {
		// A route declared a moment ago is not in the list yet: pull the
		// routes now (throttled) rather than refusing until the next tick.
		a.refreshOnMiss()
		r = MatchRoute(*a.routes.Load(), norm)
	}
	if r == nil {
		return nil, errors.New("no route for target")
	}
	if blockedHost(r.Host) {
		return nil, ErrTargetBlocked
	}
	if ip := net.ParseIP(r.Host); ip != nil && a.blockedIP(ip) {
		return nil, ErrTargetBlocked
	}
	return r, nil
}

// ErrTargetBlocked refuses loopback, link-local and metadata addresses even
// when a route names them.
var ErrTargetBlocked = errors.New("target address is not allowed")

func (a *Agent) blockedIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() {
		return !a.opt.AllowLoopback
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	// The same special ranges the public guard refuses, so the tunnel is not
	// the softer way in: 100.64.0.0/10 carries Alibaba's metadata service.
	for _, n := range specialRanges {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// specialRanges mirrors the guard's list of addresses no route may target,
// whatever the customer declared.
var specialRanges = func() []*net.IPNet {
	out := []*net.IPNet{}
	for _, cidr := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "2001:db8::/32"} {
		if _, n, err := net.ParseCIDR(cidr); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

func blockedHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return h == "metadata.google.internal" || h == "metadata" || h == "instance-data" ||
		h == "metadata.goog" || h == "169.254.169.254" || h == "fd00:ec2::254"
}

// control vets the resolved address right before the socket connects, so a
// DNS name can never rebind a route to a blocked address.
func (a *Agent) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip != nil && a.blockedIP(ip) {
		return ErrTargetBlocked
	}
	return nil
}

// dialErrMessage classifies a dial failure without echoing the address.
func dialErrMessage(err error) string {
	var ne net.Error
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, ErrTargetBlocked):
		return ErrTargetBlocked.Error()
	case errors.As(err, &dnsErr):
		return "dns lookup failed"
	case errors.As(err, &ne) && ne.Timeout():
		return "connection timed out"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "host unreachable"
	}
	return "dial failed"
}

// ---- routes and state -----------------------------------------------------

func (a *Agent) routeLoop(ctx context.Context) {
	a.refreshRoutes(ctx)
	t := time.NewTicker(a.opt.RouteRefresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.refreshRoutes(ctx)
		}
	}
}

// missRefreshMin bounds how often an unknown target may trigger a refresh,
// so a flood of bad targets cannot hammer the control plane.
const missRefreshMin = 3 * time.Second

// refreshOnMiss refreshes the routes because a stream asked for a target
// the agent does not know, at most once per missRefreshMin.
func (a *Agent) refreshOnMiss() {
	a.missMu.Lock()
	if time.Since(a.lastMiss) < missRefreshMin {
		a.missMu.Unlock()
		return
	}
	a.lastMiss = time.Now()
	a.missMu.Unlock()
	a.refreshRoutes(context.Background())
}

// refreshRoutes pulls the machine's routes from the control plane. Failures
// keep the last known list: a control-plane blip must not cut streams.
func (a *Agent) refreshRoutes(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, strings.TrimRight(a.cfg.APIURL, "/")+"/v1/connect/me", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.MachineToken)
	req.Header.Set("User-Agent", "exorails-connect/"+a.opt.Version)
	resp, err := a.api.Do(req)
	if err != nil {
		a.log.Warn("routes refresh", "err", err)
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		a.log.Warn("routes refresh", "status", resp.StatusCode)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			a.setError("control plane rejected the machine token: " + apiMessage(resp.StatusCode, data))
		}
		return
	}
	var me MeResponse
	if err := json.Unmarshal(data, &me); err != nil {
		a.log.Warn("routes refresh", "err", "unexpected response")
		return
	}
	routes := me.Routes
	if routes == nil {
		routes = []Route{}
	}
	a.routes.Store(&routes)
	a.mu.Lock()
	if me.Machine.Name != "" {
		a.state.Name = me.Machine.Name
	}
	a.mu.Unlock()
	a.log.Debug("routes refreshed", "count", len(routes))
}

func (a *Agent) stateLoop(ctx context.Context) {
	if a.opt.StatePath == "" {
		return
	}
	t := time.NewTicker(a.opt.StateInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.writeState()
		}
	}
}

func (a *Agent) metricsLoop(ctx context.Context) {
	if a.metrics == nil || strings.TrimSpace(a.cfg.APIURL) == "" {
		return
	}
	// Short initial wait so /proc/stat measures a real 2s delta on first report.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}
	a.reportMetrics(ctx)
	t := time.NewTicker(a.opt.MetricsInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.reportMetrics(ctx)
		}
	}
}

func (a *Agent) reportMetrics(ctx context.Context) {
	m := a.metrics.read()
	a.mu.Lock()
	a.state.Metrics = &m
	a.mu.Unlock()
	if m.MemTotalMB == 0 && m.DiskTotalGB == 0 {
		return
	}
	body, err := json.Marshal(m)
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, strings.TrimRight(a.cfg.APIURL, "/")+"/v1/connect/metrics", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.MachineToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "exorails")
	req.Header.Set("User-Agent", "exorails-connect/"+a.opt.Version)
	resp, err := a.api.Do(req)
	if err != nil {
		a.log.Debug("metrics report", "err", err)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

func (a *Agent) setConnected(on bool, lastErr string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Connected = on
	if on {
		a.state.LastHandshake = time.Now().UTC()
		a.state.LastError = ""
	} else if lastErr != "" {
		a.state.LastError = lastErr
	}
}

func (a *Agent) setError(msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.LastError = msg
}

// writeState publishes the status file atomically (best effort).
func (a *Agent) writeState() {
	if a.opt.StatePath == "" {
		return
	}
	b, err := json.MarshalIndent(a.State(), "", "  ")
	if err != nil {
		return
	}
	tmp := a.opt.StatePath + ".tmp"
	// World-readable on purpose: `exorails-connect status` must work for the
	// person administering the machine, not only for the service user. The
	// state carries no credential — machine id, routes and counters only.
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		a.log.Debug("state write", "err", err)
		return
	}
	_ = os.Rename(tmp, a.opt.StatePath)
}

// ReadState loads the status file written by a running agent.
func ReadState(path string) (*AgentState, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s AgentState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func jitter(d time.Duration) time.Duration {
	f := 0.75 + rand.Float64()/2 // 0.75 … 1.25
	return time.Duration(float64(d) * f)
}
