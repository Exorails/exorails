package browserd

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// EgressSession describes an active container allowed to use the egress proxy.
type EgressSession struct {
	ProfileID     string
	ContainerIP   string
	ProxyToken    string // optional Basic auth password for non-IP-bound test mode
	Policy        DomainPolicy
	HumanActive   bool // in allowlist mode, lets human complete SSO login while MCP remains restricted
}

// EgressProxy is the sole outbound gateway for browser containers.
// Every HTTP request and HTTPS CONNECT tunnel is:
//  1. Authenticated by container source IP (on the --internal icc=false Docker
//     bridge) or per-session Proxy-Authorization token (in tests).
//  2. Checked against the session's domain policy (blacklist always enforced;
//     allowlist enforced unless human is actively signing in via noVNC).
//  3. Dialed exclusively through netguard.Guard so DNS-resolved private IPs,
//     loopback, link-local metadata (169.254.169.254) and internal hosts are
//     always blocked.
type EgressProxy struct {
	guard    *netguard.Guard
	dialFunc func(ctx context.Context, network, addr string) (net.Conn, error) // optional override for tests

	mu        sync.RWMutex
	byIP      map[string]*EgressSession
	byToken   map[string]*EgressSession
	byProfile map[string]*EgressSession

	ln  net.Listener
	srv *http.Server
}

// NewEgressProxy creates an egress proxy backed by netguard.Guard.
func NewEgressProxy(guard *netguard.Guard) *EgressProxy {
	if guard == nil {
		guard = &netguard.Guard{}
	}
	p := &EgressProxy{
		guard:     guard,
		byIP:      map[string]*EgressSession{},
		byToken:   map[string]*EgressSession{},
		byProfile: map[string]*EgressSession{},
	}
	p.srv = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 15 * time.Second,
	}
	return p
}

// Register binds a container IP (and optional proxy token) to a session policy.
func (p *EgressProxy) Register(sess EgressSession) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := sess
	if old, ok := p.byProfile[cp.ProfileID]; ok {
		delete(p.byIP, old.ContainerIP)
		delete(p.byToken, old.ProxyToken)
	}
	p.byProfile[cp.ProfileID] = &cp
	if cp.ContainerIP != "" {
		p.byIP[cp.ContainerIP] = &cp
	}
	if cp.ProxyToken != "" {
		p.byToken[cp.ProxyToken] = &cp
	}
}

// UpdatePolicy replaces the domain policy of an active session immediately.
func (p *EgressProxy) UpdatePolicy(profileID string, pol DomainPolicy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.byProfile[profileID]; ok {
		s.Policy = pol
	}
}

// SetHumanActive toggles whether a human is currently controlling noVNC.
func (p *EgressProxy) SetHumanActive(profileID string, active bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.byProfile[profileID]; ok {
		s.HumanActive = active
	}
}

// Unregister removes a stopped session so its IP can no longer egress.
func (p *EgressProxy) Unregister(profileID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.byProfile[profileID]; ok {
		delete(p.byIP, old.ContainerIP)
		delete(p.byToken, old.ProxyToken)
		delete(p.byProfile, profileID)
	}
}

// Start listens on addr (e.g. "<docker-bridge-ip>:18080") and serves in the background.
func (p *EgressProxy) Start(addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	p.ln = ln
	go func() {
		if err := p.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("browserd: egress proxy stopped", "err", err)
		}
	}()
	return ln.Addr().String(), nil
}

// Addr returns the bound listener address.
func (p *EgressProxy) Addr() string {
	if p.ln == nil {
		return ""
	}
	return p.ln.Addr().String()
}

// Close shuts down the egress proxy.
func (p *EgressProxy) Close(ctx context.Context) error {
	return p.srv.Shutdown(ctx)
}

func (p *EgressProxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.dialFunc != nil {
		return p.dialFunc(ctx, network, addr)
	}
	return p.guard.DialContext(ctx, network, addr)
}

func (p *EgressProxy) lookupSession(r *http.Request) (*EgressSession, bool) {
	remoteIP, _, _ := net.SplitHostPort(r.RemoteAddr)
	p.mu.RLock()
	defer p.mu.RUnlock()
	if s, ok := p.byIP[remoteIP]; ok {
		cp := *s
		return &cp, true
	}
	if auth := r.Header.Get("Proxy-Authorization"); strings.HasPrefix(auth, "Basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
		if err == nil {
			parts := strings.SplitN(string(raw), ":", 2)
			if len(parts) == 2 && parts[1] != "" {
				if s, ok := p.byToken[parts[1]]; ok {
					cp := *s
					return &cp, true
				}
			}
		}
	}
	return nil, false
}

func (p *EgressProxy) checkPolicy(s *EgressSession, host string) error {
	// Blacklist is always enforced, even while human uses noVNC.
	if s.Policy.Mode == PolicyBlacklist {
		return s.Policy.CheckHost(host)
	}
	// In allowlist mode, allow human to complete SSO login redirects (e.g. Okta/Google)
	// while MCP top-level navigation remains strictly confined to the allowlist.
	if s.Policy.Mode == PolicyAllowlist && !s.HumanActive {
		return s.Policy.CheckHost(host)
	}
	return nil
}

func (p *EgressProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sess, ok := p.lookupSession(r)
	if !ok {
		http.Error(w, "proxy access denied", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r, sess)
		return
	}
	p.handleHTTP(w, r, sess)
}

func allowedWebPort(port string) bool {
	switch port {
	case "443", "80", "8443", "8080":
		return true
	default:
		return false
	}
}

func (p *EgressProxy) handleConnect(w http.ResponseWriter, r *http.Request, sess *EgressSession) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host, port = r.Host, "443"
	}
	if port == "" {
		port = "443"
	}
	if !allowedWebPort(port) {
		http.Error(w, "port is not allowed by browser egress policy", http.StatusForbidden)
		return
	}
	if err := p.checkPolicy(sess, host); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	target := net.JoinHostPort(host, port)
	dialCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	upstream, err := p.dial(dialCtx, "tcp", target)
	if err != nil {
		if isBlockedNetguard(err) {
			http.Error(w, "blocked by network policy", http.StatusForbidden)
			return
		}
		http.Error(w, "upstream unreachable", http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, buf, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = upstream.Close()
		_ = clientConn.Close()
		return
	}
	// Drain any buffered bytes read by net/http before switching to raw copy.
	if buf != nil && buf.Reader.Buffered() > 0 {
		if _, err := io.CopyN(upstream, buf, int64(buf.Reader.Buffered())); err != nil {
			_ = upstream.Close()
			_ = clientConn.Close()
			return
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	pipe := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}
	go pipe(upstream, clientConn)
	go pipe(clientConn, upstream)
	wg.Wait()
	_ = upstream.Close()
	_ = clientConn.Close()
}

func (p *EgressProxy) handleHTTP(w http.ResponseWriter, r *http.Request, sess *EgressSession) {
	if r.URL.Scheme != "http" && r.URL.Scheme != "https" {
		http.Error(w, "unsupported proxy scheme", http.StatusForbidden)
		return
	}
	host := r.URL.Hostname()
	if host == "" {
		http.Error(w, "missing host", http.StatusBadRequest)
		return
	}
	port := r.URL.Port()
	if port == "" {
		if r.URL.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if !allowedWebPort(port) {
		http.Error(w, "port is not allowed by browser egress policy", http.StatusForbidden)
		return
	}
	if err := p.checkPolicy(sess, host); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	stripHopHeaders(outReq.Header)
	tr := &http.Transport{
		DialContext:           p.dial,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
	}
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		if isBlockedNetguard(err) {
			http.Error(w, "blocked by network policy", http.StatusForbidden)
			return
		}
		http.Error(w, "upstream unreachable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	copyHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

var hopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Proxy-Connection":    true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

func stripHopHeaders(h http.Header) {
	for k := range hopHeaders {
		h.Del(k)
	}
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		if hopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func isBlockedNetguard(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "private") || strings.Contains(s, "refused") || strings.Contains(s, "loopback") || strings.Contains(s, "not allowed") || strings.Contains(s, "blocked")
}

// helper unused-import guard for bufio
var _ = bufio.NewReader
