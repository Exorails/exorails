// Package connect implements Exorails Connect: a reverse, application-level
// tunnel between a customer's private network and the Exorails execution
// plane.
//
// The customer runs the agent (cmd/connect) on a machine inside their
// network. The agent keeps one outbound WebSocket to the relay (cmd/relay)
// and multiplexes TCP streams over it with yamux. When a tool server is
// marked "reach via machine", the gateway asks the relay for a stream to an
// allowed route (host:port) and gets a net.Conn back, so a connector reaches
// a private database exactly as it reaches a public one. Nothing listens on
// the customer side; only declared routes are reachable.
//
// Roles: the agent is the yamux server (it accepts streams), the relay is the
// yamux client (it opens one stream per proxied connection).
//
// Stream protocol: the relay writes one line "OPEN host:port\n"; the agent
// checks the target against its routes, dials it and answers "OK\n" or
// "ERR message\n"; from then on bytes flow both ways until either side
// closes. TLS to the private target (sslmode=require, rediss://) is end to
// end between the gateway driver and the target: the agent only sees
// ciphertext and never touches credentials.
package connect

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

const (
	// TokenPrefix prefixes machine tokens: exm_<32 hex>.
	TokenPrefix = "exm_"

	// AgentPath is the WebSocket endpoint agents connect to (public).
	AgentPath = "/connect/agent"
	// DialPath is the endpoint the gateway uses to open a stream (internal).
	DialPath = "/connect/internal/dial"
	// HealthPath answers liveness probes.
	HealthPath = "/connect/health"

	// SecretHeader carries the shared secret on internal dial requests.
	SecretHeader = "X-Relay-Secret"
	// VersionHeader carries the agent build version on the handshake.
	VersionHeader = "X-Exorails-Connect-Version"
	// AddrsHeader carries the machine's own network addresses (IPs, comma
	// separated) and HostHeader its host name, on the handshake: the console
	// offers them as destinations (SSH to the machine itself).
	AddrsHeader = "X-Exorails-Connect-Addrs"
	HostHeader  = "X-Exorails-Connect-Host"
	// MaxAddrs bounds the addresses kept per machine.
	MaxAddrs = 8

	// PresenceTTL bounds how long a machine stays "online" in Redis after
	// its relay stopped refreshing it.
	PresenceTTL = 45 * time.Second
	// PresenceRefresh is how often a relay refreshes presence.
	PresenceRefresh = 15 * time.Second

	// DefaultMaxStreams caps concurrent streams per machine.
	DefaultMaxStreams = 64

	openTimeout = 10 * time.Second
	maxFrame    = 4 << 20 // a yamux frame body is at most the stream window (256 KiB)
	maxLine     = 512
)

// Machine is the relay's view of an enrolled agent.
type Machine struct {
	ID      string `json:"id"`
	OrgID   string `json:"orgId"`
	Name    string `json:"name"`
	Status  string `json:"status"` // pending | active | disabled
	Version string `json:"version"`
}

// Route is one host:port a machine may reach on behalf of Exorails.
type Route struct {
	ID        string `json:"id"`
	MachineID string `json:"machineId"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
}

// Target returns the route as host:port.
func (r Route) Target() string { return net.JoinHostPort(r.Host, strconv.Itoa(r.Port)) }

// Store is what the relay needs from the control plane database.
type Store interface {
	// MachineByTokenHash resolves a machine from the SHA-256 of its token;
	// it returns an error when unknown.
	MachineByTokenHash(ctx context.Context, hash string) (*Machine, error)
	// MachineRoutes lists the routes declared on a machine.
	MachineRoutes(ctx context.Context, machineID string) ([]Route, error)
	// AllowedRoute returns the route of machineID that environment envID may
	// use whose host:port equals target, or an error.
	AllowedRoute(ctx context.Context, machineID, envID, target string) (*Route, error)
	// TouchMachine records a heartbeat (last_seen_at = now(), version).
	TouchMachine(ctx context.Context, machineID, version string) error
	// InsertMachineEvent appends to the machine's event log.
	InsertMachineEvent(ctx context.Context, machineID, kind string, meta map[string]any) error
}

// NetworkReporter is the optional part of Store that keeps what an agent
// reported of its machine (host name, addresses).
type NetworkReporter interface {
	SetMachineNetwork(ctx context.Context, machineID, hostname string, addrs []string) error
}

// ParseAddrs reads AddrsHeader: valid IPs only, never loopback, link-local,
// multicast or unspecified, without duplicates, at most MaxAddrs.
func ParseAddrs(header string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(header, ",") {
		ip := net.ParseIP(strings.TrimSpace(part))
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		s := ip.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) == MaxAddrs {
			break
		}
	}
	return out
}

// CleanHostname keeps a reported host name only when it is a plain DNS
// name (letters, digits, dots, hyphens), at most 253 characters.
func CleanHostname(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	if h == "" || len(h) > 253 {
		return ""
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return ""
		}
	}
	return h
}

// virtualIface names the interfaces whose addresses mean nothing to the
// rest of the network (containers, VMs, bridges).
func virtualIface(name string) bool {
	for _, p := range []string{"docker", "br-", "veth", "virbr", "vnet", "cni", "flannel", "cali", "lxc", "lxd", "podman", "kube"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// LocalAddrs lists this machine's addresses worth reaching it on: the IPs
// of its up, non-loopback, non-virtual interfaces, IPv4 first.
func LocalAddrs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var v4, v6 []string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || virtualIface(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if ip4 := ipn.IP.To4(); ip4 != nil {
				v4 = append(v4, ip4.String())
			} else {
				v6 = append(v6, ipn.IP.String())
			}
		}
	}
	return ParseAddrs(strings.Join(append(v4, v6...), ","))
}

// NewMachineToken returns a fresh machine token (exm_ + 32 hex).
func NewMachineToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("connect: crypto/rand: " + err.Error())
	}
	return TokenPrefix + hex.EncodeToString(b)
}

// ValidToken reports whether tok has the shape of a machine token.
func ValidToken(tok string) bool {
	if !strings.HasPrefix(tok, TokenPrefix) || len(tok) != len(TokenPrefix)+32 {
		return false
	}
	_, err := hex.DecodeString(tok[len(TokenPrefix):])
	return err == nil
}

// PresenceKey is the Redis key holding the relay id a machine is connected to.
func PresenceKey(machineID string) string { return "connect:online:" + machineID }

// NormalizeTarget validates a host:port and returns its canonical form
// (lower-case host, numeric port in 1..65535).
func NormalizeTarget(target string) (string, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(target))
	if err != nil {
		return "", errors.New("target must be host:port")
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return "", errors.New("target has no host")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("target port must be between 1 and 65535")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// MatchRoute returns the route whose host:port equals target, or nil.
func MatchRoute(routes []Route, target string) *Route {
	want, err := NormalizeTarget(target)
	if err != nil {
		return nil
	}
	for i := range routes {
		if got, err := NormalizeTarget(routes[i].Target()); err == nil && got == want {
			return &routes[i]
		}
	}
	return nil
}

// yamuxConfig is shared by both ends: keepalive pings keep the WebSocket
// alive through proxies and detect dead peers.
func yamuxConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.EnableKeepAlive = true
	c.KeepAliveInterval = 15 * time.Second
	c.ConnectionWriteTimeout = 30 * time.Second
	c.AcceptBacklog = 256
	c.LogOutput = io.Discard
	return c
}

// readLine reads one protocol line (bounded, CR tolerant).
func readLine(br *bufio.Reader) (string, error) {
	var sb strings.Builder
	for {
		b, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		if b == '\n' {
			return strings.TrimRight(sb.String(), "\r"), nil
		}
		if sb.Len() >= maxLine {
			return "", errors.New("protocol line too long")
		}
		sb.WriteByte(b)
	}
}

func writeLine(w io.Writer, s string) error {
	_, err := io.WriteString(w, s+"\n")
	return err
}

// join pumps bytes both ways and closes both ends as soon as one direction
// stops. ar/br optionally replace the readers of a/b (buffered readers that
// already consumed the protocol line).
// It reports how many bytes travelled each way: toA is what b sent to a,
// toB what a sent to b, so a caller can meter a tunnel without wrapping the
// connections.
func join(a io.ReadWriteCloser, ar io.Reader, b io.ReadWriteCloser, br io.Reader) (toA, toB int64) {
	if ar == nil {
		ar = a
	}
	if br == nil {
		br = b
	}
	// The counts are published through the channel receives: each goroutine
	// assigns before it signals, and both signals are consumed below.
	done := make(chan struct{}, 2)
	go func() { toA, _ = io.Copy(a, br); done <- struct{}{} }()
	go func() { toB, _ = io.Copy(b, ar); done <- struct{}{} }()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
	return toA, toB
}
