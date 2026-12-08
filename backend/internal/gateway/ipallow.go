package gateway

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// checkClientIP enforces who may call the environment: first that the
// key's person may still use the environment (checkMembership), then its
// address allow-list (Environment.AllowedCIDRs; empty = any address). It
// returns an error message safe to show the agent, or nil when the request
// may proceed.
func (g *Gateway) checkClientIP(r *http.Request, ec *EnvContext) error {
	if err := g.checkMembership(r.Context(), ec); err != nil {
		return err
	}
	if len(ec.Env.AllowedCIDRs) == 0 {
		return nil
	}
	addr, err := clientAddr(r, g.cfg.TrustProxy)
	if err != nil {
		return errors.New("This environment only accepts calls from specific network addresses and yours could not be determined. An admin can adjust the list in the environment settings.")
	}
	if addrAllowed(addr, ec.Env.AllowedCIDRs) {
		return nil
	}
	return fmt.Errorf("This environment only accepts calls from specific network addresses; %s is not one of them. An admin can add it in the environment settings.", addr)
}

// clientAddr is the caller's address. Behind Cloudflare (TrustProxy) the
// edge sets CF-Connecting-IP; X-Forwarded-For is a fallback for other
// proxies. The header is only believed when the connection itself came from
// the proxy — a private, loopback or link-local peer, which is what Traefik
// on the internal network is — because an address allow-list a caller can
// set for itself protects nothing. This is the rule the API already applies.
func clientAddr(r *http.Request, trustProxy bool) (netip.Addr, error) {
	peer, peerErr := parseAddr(hostOf(r.RemoteAddr))
	if trustProxy && peerErr == nil && trustedPeer(peer) {
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			return parseAddr(v)
		}
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			first, _, _ := strings.Cut(v, ",")
			if first = strings.TrimSpace(first); first != "" {
				return parseAddr(first)
			}
		}
	}
	return peer, peerErr
}

func hostOf(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// trustedPeer reports whether a connection came from somewhere a proxy
// header can be believed: the reverse proxy sits on the same host or the
// same private network.
func trustedPeer(a netip.Addr) bool {
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

func parseAddr(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return netip.Addr{}, err
	}
	return a.Unmap().WithZone(""), nil
}

// addrAllowed reports whether addr falls in one of the prefixes. The list
// is canonical CIDRs (validated when saved); a malformed entry never
// matches.
func addrAllowed(addr netip.Addr, cidrs []string) bool {
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			continue
		}
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
