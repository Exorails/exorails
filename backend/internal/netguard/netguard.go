// Package netguard keeps the gateway from being turned into an open proxy:
// upstream URLs must be https, and every connection (including redirects)
// is dialed on a resolved address that is neither private, loopback,
// link-local nor a cloud metadata endpoint. The operator's own model and
// embedding hosts may be named as trusted: those exact hosts may be reached
// over http and on a private or loopback address, and no other.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrBlocked is returned for destinations the gateway refuses to reach.
var ErrBlocked = errors.New("destination not allowed")

// Guard validates URLs and dials safely.
type Guard struct {
	AllowPrivate bool // tests / local development only
	Resolver     *net.Resolver
	// TrustedHosts are exact host names (or IP literals) the operator
	// configured for the model and embedding endpoints, never a customer's:
	// for them ValidateURL accepts http and DialContext accepts private and
	// loopback addresses, so a self-hosted install can reach a model server
	// on its own network. Every other host is checked as usual, redirects
	// included. Link-local addresses (cloud metadata) stay refused.
	TrustedHosts []string
}

// trusted reports whether host is one of the operator's model hosts.
func (g *Guard) trusted(host string) bool {
	if len(g.TrustedHosts) == 0 || host == "" {
		return false
	}
	host = normalizeHost(host)
	for _, h := range g.TrustedHosts {
		if normalizeHost(h) == host {
			return true
		}
	}
	return false
}

// normalizeHost compares host names the way DNS does: case-insensitive,
// with or without the root dot.
func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// ValidateURL checks that raw is an acceptable upstream endpoint.
func (g *Guard) ValidateURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid URL")
	}
	host := u.Hostname()
	trusted := g.trusted(host)
	if u.Scheme != "https" && !((g.AllowPrivate || trusted) && u.Scheme == "http") {
		return nil, fmt.Errorf("upstream URL must use https")
	}
	if u.User != nil {
		return nil, fmt.Errorf("upstream URL must not embed credentials")
	}
	if host == "" {
		return nil, fmt.Errorf("upstream URL has no host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !g.allowedIP(ip) && !(trusted && trustedIP(ip)) {
			return nil, ErrBlocked
		}
	} else if !g.AllowPrivate && !trusted && (host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local")) {
		return nil, ErrBlocked
	}
	return u, nil
}

// trustedIP is what a trusted host may resolve to beyond the public
// addresses: private and loopback ones. Link-local (cloud metadata),
// multicast and unspecified addresses are never dialed.
func trustedIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func (g *Guard) allowedIP(ip net.IP) bool {
	if g.AllowPrivate {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	switch {
	case ip.IsLoopback(), ip.IsPrivate(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(),
		ip.IsMulticast(), ip.IsUnspecified(), ip.IsInterfaceLocalMulticast():
		return false
	}
	// Cloud metadata and other special ranges not covered above.
	// ::/96 is the deprecated IPv4-compatible form: ::127.0.0.1 is not
	// folded by To4() and would otherwise match none of the tests above.
	for _, cidr := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "::/96", "64:ff9b::/96", "2001:db8::/32"} {
		_, n, _ := net.ParseCIDR(cidr)
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// DialContext resolves the host, filters the addresses and dials the first
// allowed one. Used as http.Transport.DialContext so redirects are covered.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		r := g.Resolver
		if r == nil {
			r = net.DefaultResolver
		}
		addrs, err := r.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	trusted := g.trusted(host)
	var lastErr error = ErrBlocked
	for _, ip := range ips {
		if !g.allowedIP(ip) && !(trusted && trustedIP(ip)) {
			continue
		}
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

// Transport builds an http.Transport pinned to the guard's dialer.
func (g *Guard) Transport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil, // never honor HTTP_PROXY for upstream traffic
		DialContext:           g.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// CheckRedirect refuses redirects to disallowed URLs and caps the chain.
func (g *Guard) CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	_, err := g.ValidateURL(req.URL.String())
	return err
}
