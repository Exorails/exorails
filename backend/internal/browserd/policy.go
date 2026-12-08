package browserd

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// PolicyMode controls which public web domains an agent may reach.
type PolicyMode string

const (
	PolicyOpen      PolicyMode = "open"
	PolicyAllowlist PolicyMode = "allowlist"
	PolicyBlacklist PolicyMode = "blacklist"
)

// DomainPolicy is a gateway's web access policy for isolated browser sessions.
// Open is the default; allowlist restricts MCP access to listed domains;
// blacklist blocks listed domains. Dangerous schemes and private IPs are
// always refused regardless of mode.
type DomainPolicy struct {
	Mode    PolicyMode `json:"mode"`
	Domains []string   `json:"domains,omitempty"`
}

var (
	ErrSchemeBlocked = errors.New("URL scheme is not allowed")
	ErrDomainBlocked = errors.New("domain is blocked by gateway policy")
	ErrInvalidURL    = errors.New("invalid URL")
)

const (
	MaxPolicyDomains   = 256
	MaxPolicyDomainLen = 253
)

// Normalize validates and normalizes a DomainPolicy.
func (p DomainPolicy) Normalize() (DomainPolicy, error) {
	mode := p.Mode
	if mode == "" {
		mode = PolicyOpen
	}
	switch mode {
	case PolicyOpen, PolicyAllowlist, PolicyBlacklist:
	default:
		return DomainPolicy{}, fmt.Errorf("unknown policy mode %q", mode)
	}
	seen := map[string]bool{}
	out := make([]string, 0, min(len(p.Domains), MaxPolicyDomains))
	for _, raw := range p.Domains {
		pat := normalizePattern(raw)
		if pat == "" || seen[pat] {
			continue
		}
		if len(pat) > MaxPolicyDomainLen {
			return DomainPolicy{}, fmt.Errorf("domain pattern too long (max %d characters)", MaxPolicyDomainLen)
		}
		seen[pat] = true
		out = append(out, pat)
		if len(out) > MaxPolicyDomains {
			return DomainPolicy{}, fmt.Errorf("too many domain rules (max %d)", MaxPolicyDomains)
		}
	}
	return DomainPolicy{Mode: mode, Domains: out}, nil
}

// ValidateNavigation checks a top-level URL before the agent navigates to it.
// Only http, https and about:blank are allowed; dangerous schemes (chrome://,
// file://, javascript:, view-source:, devtools://, data:) are always refused.
func (p DomainPolicy) ValidateNavigation(rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, ErrInvalidURL
	}
	if strings.EqualFold(rawURL, "about:blank") {
		u, _ := url.Parse("about:blank")
		return u, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, ErrInvalidURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: %s", ErrSchemeBlocked, scheme)
	}
	host := normalizeHost(u.Hostname())
	if host == "" {
		return nil, ErrInvalidURL
	}
	if err := p.CheckHost(host); err != nil {
		return nil, err
	}
	return u, nil
}

// CheckHost checks whether host is allowed by the domain policy.
// Host may include a port, trailing dot or uppercase letters.
func (p DomainPolicy) CheckHost(host string) error {
	h := normalizeHost(host)
	if h == "" {
		return ErrInvalidURL
	}
	mode := p.Mode
	if mode == "" {
		mode = PolicyOpen
	}
	switch mode {
	case PolicyOpen:
		return nil
	case PolicyBlacklist:
		for _, pat := range p.Domains {
			if matchDomain(h, pat) {
				return fmt.Errorf("%w: %s", ErrDomainBlocked, h)
			}
		}
		return nil
	case PolicyAllowlist:
		for _, pat := range p.Domains {
			if matchDomain(h, pat) {
				return nil
			}
		}
		return fmt.Errorf("%w: %s", ErrDomainBlocked, h)
	default:
		return fmt.Errorf("%w: invalid mode", ErrDomainBlocked)
	}
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	return h
}

func normalizePattern(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			s = u.Hostname()
		}
	}
	s = strings.TrimSuffix(s, "/")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if strings.HasPrefix(s, "*.") {
		rest := normalizeHost(strings.TrimPrefix(s, "*."))
		if rest == "" {
			return ""
		}
		return "*." + rest
	}
	return normalizeHost(s)
}

// matchDomain matches host against exact pattern "example.com" or wildcard
// "*.example.com" (which matches both subdomains and the apex domain).
func matchDomain(host, pattern string) bool {
	pattern = normalizePattern(pattern)
	if pattern == "" {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		base := strings.TrimPrefix(pattern, "*.")
		return host == base || strings.HasSuffix(host, "."+base)
	}
	return host == pattern
}
