package connect_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/coder/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/connect"
	"github.com/Exorails/exorails/backend/internal/ids"
)

// ---- fake control plane ---------------------------------------------------

type event struct {
	machine, kind string
	meta          map[string]any
}

type fakeStore struct {
	mu       sync.Mutex
	machines map[string]*connect.Machine // token hash → machine
	routes   map[string][]connect.Route  // machine id → routes
	envs     map[string]map[string]bool  // env id → attached machine ids
	events   []event
	touches  int
	network  map[string][]string // machine id → reported addresses
}

var errNotFound = errors.New("not found")

func (s *fakeStore) MachineByTokenHash(_ context.Context, hash string) (*connect.Machine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.machines[hash]; m != nil {
		return m, nil
	}
	return nil, errNotFound
}

func (s *fakeStore) MachineRoutes(_ context.Context, id string) ([]connect.Route, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routes[id], nil
}

func (s *fakeStore) AllowedRoute(_ context.Context, machineID, envID, target string) (*connect.Route, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.envs[envID][machineID] {
		return nil, errNotFound
	}
	if r := connect.MatchRoute(s.routes[machineID], target); r != nil {
		return r, nil
	}
	return nil, errNotFound
}

func (s *fakeStore) TouchMachine(_ context.Context, _, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touches++
	return nil
}

func (s *fakeStore) SetMachineNetwork(_ context.Context, machineID, _ string, addrs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.network == nil {
		s.network = map[string][]string{}
	}
	s.network[machineID] = addrs
	return nil
}

func (s *fakeStore) reported(machineID string) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.network[machineID]
	return a, ok
}

func (s *fakeStore) InsertMachineEvent(_ context.Context, machineID, kind string, meta map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event{machineID, kind, meta})
	return nil
}

// hasEvent reports whether machine has an event of kind whose reason
// contains substr (empty substr matches any).
func (s *fakeStore) hasEvent(machine, kind, substr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.events {
		if e.machine != machine || e.kind != kind {
			continue
		}
		reason, _ := e.meta["reason"].(string)
		if substr == "" || strings.Contains(reason, substr) {
			return true
		}
	}
	return false
}

// ---- harness --------------------------------------------------------------

type harness struct {
	store    *fakeStore
	mr       *miniredis.Miniredis
	relay    *connect.Relay
	relaySrv *httptest.Server
	agent    *connect.Agent
	machine  *connect.Machine
	token    string
	secret   string
	envID    string
	echoAddr string
	httpAddr string
	ghost    string // allowed by the store, unknown to the agent

	apiMu     sync.Mutex
	apiRoutes []connect.Route // what the fake control plane hands the agent
}

// setAPIRoutes changes the routes the fake control plane serves.
func (h *harness) setAPIRoutes(routes []connect.Route) {
	h.apiMu.Lock()
	defer h.apiMu.Unlock()
	h.apiRoutes = append([]connect.Route(nil), routes...)
}

var quiet = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

func hostPort(t *testing.T, rawURL string) string {
	t.Helper()
	u := strings.TrimPrefix(rawURL, "http://")
	if u == rawURL {
		t.Fatalf("unexpected url %s", rawURL)
	}
	return u
}

func newHarness(t *testing.T, allowLoopback bool) *harness {
	t.Helper()
	return newHarnessWith(t, allowLoopback, 100*time.Millisecond)
}

// newHarnessWith also sets the agent's periodic route refresh.
func newHarnessWith(t *testing.T, allowLoopback bool, routeRefresh time.Duration) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	// Targets: a TCP echo and an HTTP server, both on loopback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/hi", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "hi")
	}))

	h := &harness{
		store:    &fakeStore{machines: map[string]*connect.Machine{}, routes: map[string][]connect.Route{}, envs: map[string]map[string]bool{}},
		token:    connect.NewMachineToken(),
		secret:   "s3cret",
		envID:    "env-1",
		echoAddr: ln.Addr().String(),
		httpAddr: hostPort(t, web.URL),
		ghost:    "127.0.0.1:1",
	}
	h.machine = &connect.Machine{ID: "m-1", OrgID: "org-1", Name: "bastion", Status: "active"}
	h.store.machines[ids.Hash(h.token)] = h.machine
	h.store.machines[ids.Hash("exm_"+strings.Repeat("a", 32))] = &connect.Machine{ID: "m-off", OrgID: "org-1", Name: "laptop", Status: "active"}
	h.store.machines[ids.Hash("exm_"+strings.Repeat("b", 32))] = &connect.Machine{ID: "m-dis", OrgID: "org-1", Name: "old", Status: "disabled"}
	echoHost, echoPort, _ := net.SplitHostPort(h.echoAddr)
	webHost, webPort, _ := net.SplitHostPort(h.httpAddr)
	routes := []connect.Route{
		{ID: "r-echo", MachineID: "m-1", Name: "echo", Host: echoHost, Port: atoi(echoPort)},
		{ID: "r-web", MachineID: "m-1", Name: "web", Host: webHost, Port: atoi(webPort)},
	}
	h.store.routes["m-1"] = append(routes, connect.Route{ID: "r-ghost", MachineID: "m-1", Name: "ghost", Host: "127.0.0.1", Port: 1})
	h.store.routes["m-off"] = []connect.Route{{ID: "r-off", MachineID: "m-off", Name: "db", Host: "10.0.0.5", Port: 5432}}
	h.store.envs[h.envID] = map[string]bool{"m-1": true, "m-off": true}
	h.store.envs["env-other"] = map[string]bool{}

	h.mr = miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: h.mr.Addr()})

	h.relay = connect.NewRelay(connect.RelayOptions{Store: h.store, Redis: rdb, Secret: h.secret, ID: "relay-test", Logger: quiet})
	h.relaySrv = httptest.NewServer(h.relay.Handler())

	// The fake API hands the agent its routes (without the ghost one).
	h.setAPIRoutes(routes)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/connect/me" || r.Header.Get("Authorization") != "Bearer "+h.token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		h.apiMu.Lock()
		current := append([]connect.Route(nil), h.apiRoutes...)
		h.apiMu.Unlock()
		_ = json.NewEncoder(w).Encode(connect.MeResponse{Machine: *h.machine, Routes: current})
	}))

	h.agent = connect.NewAgent(&connect.AgentConfig{
		MachineID: "m-1", MachineToken: h.token, APIURL: api.URL,
		RelayURL: "ws://" + hostPort(t, h.relaySrv.URL) + connect.AgentPath,
	}, connect.AgentOptions{Version: "test", Logger: quiet, AllowLoopback: allowLoopback, RouteRefresh: routeRefresh, StatePath: filepath.Join(t.TempDir(), "state.json"), StateInterval: 50 * time.Millisecond})
	go func() { _ = h.agent.Run(ctx) }()

	t.Cleanup(func() {
		cancel()
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		h.relay.Shutdown(sctx)
		scancel()
		h.relaySrv.Close()
		api.Close()
		web.Close()
		_ = ln.Close()
		_ = rdb.Close()
	})

	waitFor(t, "agent online", func() bool { return h.relay.Connected("m-1") })
	waitFor(t, "agent routes", func() bool { return len(h.agent.State().Routes) == 2 })
	return h
}

func (h *harness) dialer(env string) *connect.RelayDialer {
	return connect.NewRelayDialer(h.relaySrv.URL, h.secret, "m-1", env)
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---- end to end -----------------------------------------------------------

func TestTunnel(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()

	// On connecting, the agent reports its machine's addresses: kept, and
	// never a loopback or link-local one.
	t.Run("reports its network", func(t *testing.T) {
		addrs, ok := h.store.reported("m-1")
		if !ok {
			t.Fatal("the relay kept no network for the machine")
		}
		for _, a := range addrs {
			ip := net.ParseIP(a)
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				t.Fatalf("reported address %q", a)
			}
		}
	})

	t.Run("tcp echo", func(t *testing.T) {
		conn, err := h.dialer(h.envID).DialContext(ctx, "tcp", h.echoAddr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "hello\n"); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil || line != "hello\n" {
			t.Fatalf("echo = %q, %v", line, err)
		}
		if !h.store.hasEvent("m-1", "stream_open", "") {
			t.Error("stream_open event missing")
		}
	})

	t.Run("large payload", func(t *testing.T) {
		conn, err := h.dialer(h.envID).DialContext(ctx, "tcp", h.echoAddr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		payload := make([]byte, 3<<20)
		_, _ = rand.Read(payload)
		go func() { _, _ = conn.Write(payload) }()
		got := make([]byte, len(payload))
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		if _, err := io.ReadFull(conn, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatal("payload corrupted through the tunnel")
		}
	})

	t.Run("http through transport", func(t *testing.T) {
		d := h.dialer(h.envID)
		client := &http.Client{Transport: d.Transport(), CheckRedirect: d.CheckRedirect, Timeout: 10 * time.Second}
		for i := 0; i < 3; i++ { // pooled connections survive the dial context
			resp, err := client.Get("http://" + h.httpAddr + "/hi")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || string(body) != "hi" {
				t.Fatalf("got %d %q", resp.StatusCode, body)
			}
		}
		resp, err := client.Get("http://" + h.httpAddr + "/redirect")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("same-host redirect: %d", resp.StatusCode)
		}
	})

	t.Run("concurrent streams", func(t *testing.T) {
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				conn, err := h.dialer(h.envID).DialContext(ctx, "tcp", h.echoAddr)
				if err != nil {
					errs <- err
					return
				}
				defer conn.Close()
				msg := fmt.Sprintf("stream-%d\n", i)
				_, _ = io.WriteString(conn, msg)
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				line, err := bufio.NewReader(conn).ReadString('\n')
				if err != nil || line != msg {
					errs <- fmt.Errorf("stream %d: %q %v", i, line, err)
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
	})

	t.Run("environment not attached", func(t *testing.T) {
		_, err := h.dialer("env-other").DialContext(ctx, "tcp", h.echoAddr)
		if !errors.Is(err, connect.ErrRouteDenied) {
			t.Fatalf("err = %v", err)
		}
		if !h.store.hasEvent("m-1", "stream_denied", "not allowed") {
			t.Error("stream_denied event missing")
		}
	})

	t.Run("target not routed", func(t *testing.T) {
		_, err := h.dialer(h.envID).DialContext(ctx, "tcp", "10.9.9.9:5432")
		if !errors.Is(err, connect.ErrRouteDenied) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("agent refuses a route it does not know", func(t *testing.T) {
		_, err := h.dialer(h.envID).DialContext(ctx, "tcp", h.ghost)
		if err == nil || !strings.Contains(err.Error(), "agent refused") || !strings.Contains(err.Error(), "no route") {
			t.Fatalf("err = %v", err)
		}
		if !h.store.hasEvent("m-1", "stream_denied", "agent:") {
			t.Error("stream_denied (agent) event missing")
		}
	})

	t.Run("machine offline", func(t *testing.T) {
		_, err := connect.NewRelayDialer(h.relaySrv.URL, h.secret, "m-off", h.envID).DialContext(ctx, "tcp", "10.0.0.5:5432")
		if !errors.Is(err, connect.ErrMachineOffline) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("wrong relay secret", func(t *testing.T) {
		_, err := connect.NewRelayDialer(h.relaySrv.URL, "nope", "m-1", h.envID).DialContext(ctx, "tcp", h.echoAddr)
		if !errors.Is(err, connect.ErrRelayAuth) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("agent auth", func(t *testing.T) {
		agentURL := "ws://" + hostPort(t, h.relaySrv.URL) + connect.AgentPath
		for _, tc := range []struct {
			token string
			want  int
		}{
			{"exm_" + strings.Repeat("0", 32), http.StatusUnauthorized},
			{"garbage", http.StatusUnauthorized},
			{"exm_" + strings.Repeat("b", 32), http.StatusForbidden},
		} {
			hdr := http.Header{}
			hdr.Set("Authorization", "Bearer "+tc.token)
			c, resp, err := websocket.Dial(ctx, agentURL, &websocket.DialOptions{HTTPHeader: hdr})
			if err == nil {
				c.CloseNow()
				t.Fatalf("%s: handshake accepted", tc.token)
			}
			if resp == nil || resp.StatusCode != tc.want {
				t.Fatalf("%s: resp = %v, want %d", tc.token, resp, tc.want)
			}
		}
	})

	t.Run("presence, events and health", func(t *testing.T) {
		if v, err := h.mr.Get(connect.PresenceKey("m-1")); err != nil || v != "relay-test" {
			t.Fatalf("presence = %q, %v", v, err)
		}
		if ttl := h.mr.TTL(connect.PresenceKey("m-1")); ttl <= 0 || ttl > connect.PresenceTTL {
			t.Fatalf("presence ttl = %v", ttl)
		}
		if !h.store.hasEvent("m-1", "connected", "") {
			t.Error("connected event missing")
		}
		if h.store.touches == 0 {
			t.Error("machine never touched")
		}
		resp, err := http.Get(h.relaySrv.URL + connect.HealthPath)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(body), `"machines":1`) {
			t.Fatalf("health = %d %s", resp.StatusCode, body)
		}
		st := h.agent.State()
		if !st.Connected || st.LastHandshake.IsZero() || len(st.Routes) != 2 {
			t.Fatalf("agent state = %+v", st)
		}
	})

	t.Run("reconnect replaces the session", func(t *testing.T) {
		// A second agent with the same token takes over; the first one is
		// closed by the relay and reconnects on its own.
		ctx2, cancel2 := context.WithCancel(ctx)
		defer cancel2()
		second := connect.NewAgent(&connect.AgentConfig{MachineID: "m-1", MachineToken: h.token, APIURL: "http://127.0.0.1:1", RelayURL: "ws://" + hostPort(t, h.relaySrv.URL) + connect.AgentPath}, connect.AgentOptions{Version: "test2", Logger: quiet})
		go func() { _ = second.Run(ctx2) }()
		waitFor(t, "second agent online", func() bool { return second.State().Connected })
		if !h.relay.Connected("m-1") || h.relay.Online() != 1 {
			t.Fatalf("online = %d", h.relay.Online())
		}
		if !h.store.hasEvent("m-1", "disconnected", "replaced") {
			t.Error("replaced event missing")
		}
		cancel2()
		// The first agent comes back within its backoff window.
		waitFor(t, "first agent back", func() bool { return h.agent.State().Connected && h.relay.Connected("m-1") })
		conn, err := h.dialer(h.envID).DialContext(ctx, "tcp", h.echoAddr)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	})
}

func TestAgentRefusesLoopbackByDefault(t *testing.T) {
	h := newHarness(t, false)
	_, err := h.dialer(h.envID).DialContext(context.Background(), "tcp", h.echoAddr)
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("err = %v", err)
	}
	if !h.store.hasEvent("m-1", "stream_denied", "agent:") {
		t.Error("stream_denied event missing")
	}
}

func TestDisconnectClearsPresence(t *testing.T) {
	h := newHarness(t, true)
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.relay.Shutdown(sctx)
	waitFor(t, "offline", func() bool { return h.relay.Online() == 0 })
	if h.mr.Exists(connect.PresenceKey("m-1")) {
		t.Fatal("presence key still present after disconnect")
	}
	if !h.store.hasEvent("m-1", "disconnected", "") {
		t.Error("disconnected event missing")
	}
}

// ---- units ----------------------------------------------------------------

func TestNormalizeTarget(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.5:5432": "10.0.0.5:5432", " DB.Internal:3306 ": "db.internal:3306", "[fd00::1]:22": "[fd00::1]:22",
	} {
		got, err := connect.NormalizeTarget(in)
		if err != nil || got != want {
			t.Errorf("%q → %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "host", "host:0", "host:70000", ":5432", "host:abc"} {
		if _, err := connect.NormalizeTarget(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	routes := []connect.Route{{ID: "a", Host: "DB.internal", Port: 5432}, {ID: "b", Host: "10.0.0.9", Port: 6379}}
	if r := connect.MatchRoute(routes, "db.internal:5432"); r == nil || r.ID != "a" {
		t.Errorf("match = %+v", r)
	}
	if r := connect.MatchRoute(routes, "10.0.0.9:6380"); r != nil {
		t.Errorf("port mismatch matched %+v", r)
	}
}

func TestTokens(t *testing.T) {
	tok := connect.NewMachineToken()
	if !connect.ValidToken(tok) || len(tok) != 36 || !strings.HasPrefix(tok, "exm_") {
		t.Fatalf("token %q", tok)
	}
	if connect.NewMachineToken() == tok {
		t.Fatal("tokens repeat")
	}
	for _, bad := range []string{"", "exm_", "exm_" + strings.Repeat("z", 32), "k_" + strings.Repeat("a", 32)} {
		if connect.ValidToken(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDialerURLPolicy(t *testing.T) {
	d := connect.NewRelayDialer("ws://relay:4200", "s", "m", "e")
	for _, ok := range []string{"https://10.0.0.5:8443/api", "http://db.internal/", "https://[fd00::1]/"} {
		if _, err := d.ValidateURL(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x", "https://user:pw@x/", "https:///path", "not a url"} {
		if _, err := d.ValidateURL(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	first, _ := http.NewRequest("GET", "http://10.0.0.5/a", nil)
	same, _ := http.NewRequest("GET", "http://10.0.0.5/b", nil)
	other, _ := http.NewRequest("GET", "http://10.0.0.6/b", nil)
	if err := d.CheckRedirect(same, []*http.Request{first}); err != nil {
		t.Errorf("same host: %v", err)
	}
	if err := d.CheckRedirect(other, []*http.Request{first}); err == nil {
		t.Error("cross host redirect accepted")
	}
	if err := d.CheckRedirect(same, make([]*http.Request, 5)); err == nil {
		t.Error("redirect chain not capped")
	}
	if _, err := d.DialContext(context.Background(), "udp", "10.0.0.5:53"); err == nil {
		t.Error("udp accepted")
	}
}

func TestAgentConfigAndEnroll(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "etc", "connect.json")
	cfg := &connect.AgentConfig{MachineID: "m-1", MachineToken: connect.NewMachineToken(), RelayURL: "wss://mcp.example/connect/agent", APIURL: "https://api.example", Name: "bastion"}
	if err := connect.SaveAgentConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", st.Mode(), err)
	}
	got, err := connect.LoadAgentConfig(path)
	if err != nil || *got != *cfg {
		t.Fatalf("load = %+v, %v", got, err)
	}
	if _, err := connect.LoadAgentConfig(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing config accepted")
	}
	if sp := connect.StatePath(path); sp != filepath.Join(dir, "etc", "connect.state.json") && !strings.HasPrefix(sp, "/run/exorails/") {
		t.Fatalf("state path = %s", sp)
	}

	var seen connect.EnrollRequest
	consoleURL := "https://app.example/gateways/payroll/network"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/connect/enroll" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&seen)
		if seen.Token != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"enrollment token is invalid or expired"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(connect.EnrollResponse{MachineID: "m-9", MachineToken: connect.NewMachineToken(), RelayURL: "wss://mcp.example/connect/agent", Gateway: "Payroll", ConsoleURL: consoleURL})
	}))
	defer api.Close()
	res, err := connect.Enroll(context.Background(), api.URL+"/", "good", "bastion", "1.0", "exm_previous")
	if err != nil {
		t.Fatal(err)
	}
	if res.MachineID != "m-9" || res.APIURL != api.URL || seen.Name != "bastion" || seen.OS == "" || seen.Version != "1.0" || seen.Replaces != "exm_previous" {
		t.Fatalf("enroll = %+v, seen %+v", res, seen)
	}
	// Where the person goes next is kept as received, when it is a link.
	if res.Gateway != "Payroll" || res.ConsoleURL != "https://app.example/gateways/payroll/network" {
		t.Fatalf("next step = %q %q", res.Gateway, res.ConsoleURL)
	}
	for _, bad := range []string{"javascript:alert(1)", "https://app.example/\x1b[2J", "app.example/gateways", "https://app.example/a b"} {
		consoleURL = bad
		if res, err := connect.Enroll(context.Background(), api.URL, "good", "bastion", "1.0", ""); err != nil || res.ConsoleURL != "" {
			t.Fatalf("console link %q kept: %+v, %v", bad, res, err)
		}
	}
	if _, err := connect.Enroll(context.Background(), api.URL, "bad", "x", "1.0", ""); err == nil || !strings.Contains(err.Error(), "invalid or expired") {
		t.Fatalf("bad token: %v", err)
	}
}

// A route declared after the agent connected must be usable right away: the
// agent pulls the routes when it sees an unknown target instead of waiting
// for the periodic refresh.
func TestAgentRefreshesRoutesOnUnknownTarget(t *testing.T) {
	h := newHarnessWith(t, true, time.Hour) // periodic refresh effectively off
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	fresh := connect.Route{ID: "r-fresh", MachineID: "m-1", Name: "fresh", Host: host, Port: atoi(port)}

	// Declared in the control plane (store for the relay, API for the agent).
	h.store.mu.Lock()
	h.store.routes["m-1"] = append(h.store.routes["m-1"], fresh)
	h.store.mu.Unlock()
	h.apiMu.Lock()
	known := append([]connect.Route(nil), h.apiRoutes...)
	h.apiMu.Unlock()
	h.setAPIRoutes(append(known, fresh))
	if len(h.agent.State().Routes) != 2 {
		t.Fatalf("agent should not know the new route yet")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := h.dialer(h.envID).DialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial through a just-declared route: %v", err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo through the fresh route: %q %v", buf, err)
	}
	if len(h.agent.State().Routes) != 3 {
		t.Fatalf("agent routes after the miss: %d", len(h.agent.State().Routes))
	}
	if h.store.hasEvent("m-1", "stream_denied", "") {
		t.Fatalf("the fresh route must not have been refused")
	}
}

// A stored enrollment is checked against the control plane: still known,
// forgotten, or unreachable are three different answers, because `up` only
// spends a one-time token in the second case.
func TestCheckEnrollment(t *testing.T) {
	token := connect.NewMachineToken()
	var status int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, `{"error":{"message":"unknown machine"}}`, http.StatusUnauthorized)
			return
		}
		if status != 0 {
			http.Error(w, `{"error":{"message":"nope"}}`, status)
			return
		}
		_ = json.NewEncoder(w).Encode(connect.MeResponse{Machine: connect.Machine{ID: "m-1", Name: "bastion", Status: "active"}, EnvCount: 2})
	}))
	defer api.Close()
	ctx := context.Background()

	cfg := &connect.AgentConfig{MachineID: "m-1", MachineToken: token, APIURL: api.URL, RelayURL: "ws://x/connect/agent"}
	me, err := connect.CheckEnrollment(ctx, cfg)
	if err != nil || me == nil || me.Machine.Name != "bastion" || me.EnvCount != 2 {
		t.Fatalf("live enrollment: %+v %v", me, err)
	}

	// A machine that was deleted: its token is refused.
	gone := &connect.AgentConfig{MachineID: "m-1", MachineToken: connect.NewMachineToken(), APIURL: api.URL, RelayURL: cfg.RelayURL}
	if _, err := connect.CheckEnrollment(ctx, gone); !errors.Is(err, connect.ErrEnrollmentGone) {
		t.Fatalf("deleted machine: want ErrEnrollmentGone, got %v", err)
	}

	// Anything else is "unknown", never mistaken for gone.
	status = http.StatusInternalServerError
	if _, err := connect.CheckEnrollment(ctx, cfg); err == nil || errors.Is(err, connect.ErrEnrollmentGone) {
		t.Fatalf("server error: %v", err)
	}
	status = 0
	api.Close()
	if _, err := connect.CheckEnrollment(ctx, cfg); err == nil || errors.Is(err, connect.ErrEnrollmentGone) {
		t.Fatalf("unreachable API: %v", err)
	}
}

// TestParseAddrs: the relay keeps IPs only, no loopback, link-local,
// multicast or unspecified address, no duplicate, at most MaxAddrs.
func TestParseAddrs(t *testing.T) {
	got := connect.ParseAddrs(" 192.168.1.21, 127.0.0.1,fe80::1, ::1, 0.0.0.0, 224.0.0.1, 10.0.0.5, 192.168.1.21, not-an-ip, 2001:db8::7, fd00::5 ")
	want := []string{"192.168.1.21", "10.0.0.5", "2001:db8::7", "fd00::5"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ParseAddrs = %v, want %v", got, want)
	}
	many := make([]string, 20)
	for i := range many {
		many[i] = fmt.Sprintf("10.0.0.%d", i+1)
	}
	if n := len(connect.ParseAddrs(strings.Join(many, ","))); n != connect.MaxAddrs {
		t.Fatalf("kept %d addresses, want %d", n, connect.MaxAddrs)
	}
	for _, a := range connect.LocalAddrs() {
		if ip := net.ParseIP(a); ip == nil || ip.IsLoopback() {
			t.Fatalf("LocalAddrs gave %q", a)
		}
	}
	for in, want := range map[string]string{"Micro-01.lan.": "micro-01.lan", "saas": "saas", "bad host": "", "<script>": "", "": ""} {
		if got := connect.CleanHostname(in); got != want {
			t.Errorf("CleanHostname(%q) = %q, want %q", in, got, want)
		}
	}
}
