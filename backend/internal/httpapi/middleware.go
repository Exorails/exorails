package httpapi

import (
	"net"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
)

// Locals keys.
const (
	lUser     = "user"
	lSession  = "session"
	lAuthKind = "authKind" // cookie | pat
	lPAT      = "pat"
	lOrg      = "org"
	lRole     = "role"
)

func currentUser(c fiber.Ctx) *model.User {
	u, _ := c.Locals(lUser).(*model.User)
	return u
}

func currentSession(c fiber.Ctx) *model.Session {
	s, _ := c.Locals(lSession).(*model.Session)
	return s
}

func currentOrg(c fiber.Ctx) *model.Org {
	o, _ := c.Locals(lOrg).(*model.Org)
	return o
}

func currentRole(c fiber.Ctx) string {
	r, _ := c.Locals(lRole).(string)
	return r
}

// setSessionCookie writes the session cookie.
func (a *API) setSessionCookie(c fiber.Ctx, token string) {
	c.Cookie(&fiber.Cookie{
		Name: service.SessionName, Value: token, Path: "/", Domain: a.cfg.CookieDomain,
		MaxAge: int(service.SessionTTL.Seconds()), HTTPOnly: true, Secure: strings.HasPrefix(a.cfg.PublicAppURL, "https://"), SameSite: "Lax",
	})
}

func (a *API) clearSessionCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{Name: service.SessionName, Value: "", Path: "/", Domain: a.cfg.CookieDomain, MaxAge: -1, HTTPOnly: true, Secure: strings.HasPrefix(a.cfg.PublicAppURL, "https://"), SameSite: "Lax"})
}

// authenticate loads the user from the session cookie or a personal token.
// It never fails by itself; requireUser enforces presence.
func (a *API) authenticate(c fiber.Ctx) error {
	ctx := ctxOf(c)
	if h := c.Get("Authorization"); strings.HasPrefix(h, "Bearer "+ids.PATPrefix) {
		token := strings.TrimPrefix(h, "Bearer ")
		pat, err := a.st.APITokenByHash(ctx, ids.Hash(token))
		if err == nil {
			user, err := a.st.UserByID(ctx, pat.UserID)
			if err == nil && user.SuspendedAt == nil {
				a.st.TouchAPIToken(ctx, pat.ID)
				c.Locals(lUser, user)
				c.Locals(lAuthKind, "pat")
				c.Locals(lPAT, pat)
			}
		}
		return c.Next()
	}
	if raw := c.Cookies(service.SessionName); raw != "" {
		sess, err := a.st.SessionByHash(ctx, ids.Hash(raw))
		if err == nil {
			user, err := a.st.UserByID(ctx, sess.UserID)
			if err == nil && user.SuspendedAt == nil {
				_ = a.st.TouchSession(ctx, sess.ID)
				c.Locals(lUser, user)
				c.Locals(lSession, sess)
				c.Locals(lAuthKind, "cookie")
			}
		}
	}
	return c.Next()
}

// requireUser rejects anonymous requests and enforces the CSRF rule for
// cookie-authenticated mutations.
func (a *API) requireUser(c fiber.Ctx) error {
	user := currentUser(c)
	if user == nil {
		return fail(c, 401, "unauthenticated", "Sign in to continue.")
	}
	if c.Locals(lAuthKind) == "cookie" && c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead && c.Method() != fiber.MethodOptions {
		if !a.trustedOrigin(c) {
			return fail(c, 403, "csrf", "Cross-site request refused.")
		}
	}
	return c.Next()
}

// trustedOrigin accepts same-app origins or the custom header only a
// same-site script can set.
func (a *API) trustedOrigin(c fiber.Ctx) bool {
	if c.Get("X-Requested-With") == "exorails" {
		return true
	}
	origin := strings.TrimSuffix(c.Get("Origin"), "/")
	if origin == "" {
		return false
	}
	return origin == a.cfg.PublicAppURL || origin == a.cfg.PublicWebURL
}

// withOrg resolves the acting organization and the caller's role.
func (a *API) withOrg(c fiber.Ctx) error {
	user := currentUser(c)
	ctx := ctxOf(c)
	orgID := c.Get("X-Org-Id")
	if orgID == "" {
		orgID = c.Query("org")
	}
	// A personal token is minted for one organization and acts only there.
	// Letting a header choose instead would give a leaked token the reach of
	// every organization its owner belongs to, rather than the one it names.
	if pat, ok := c.Locals(lPAT).(*model.APIToken); ok {
		if orgID != "" && orgID != pat.OrgID {
			return fail(c, 403, "wrong_org", "This token belongs to another organization. Create a token in that organization, or drop the organization header.")
		}
		orgID = pat.OrgID
		// A read-scoped token may look, not touch. Enforced here rather than
		// per route so a new route cannot forget it.
		switch c.Method() {
		case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions:
		default:
			if !service.PATMayWrite(pat) {
				return fail(c, 403, "read_only_token", "This token is read-only. Create one with the manage scope to change anything.")
			}
		}
	}
	orgs, err := a.st.OrgsForUser(ctx, user.ID)
	if err != nil {
		return handle(c, err)
	}
	var chosen *model.Org
	role := ""
	for i := range orgs {
		if orgID == "" && orgs[i].Kind == "personal" || orgs[i].ID == orgID {
			chosen, role = &orgs[i].Org, orgs[i].Role
			break
		}
	}
	if chosen == nil && orgID == "" && len(orgs) > 0 {
		chosen, role = &orgs[0].Org, orgs[0].Role
	}
	if chosen == nil {
		return fail(c, 403, "no_org", "You are not a member of this organization.")
	}
	c.Locals(lOrg, chosen)
	c.Locals(lRole, role)
	return c.Next()
}

// requireRole enforces a minimum org role.
func requireRole(min string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !service.RoleAtLeast(currentRole(c), min) {
			switch min {
			case model.RoleOwner:
				return fail(c, 403, "owner_only", "Only owners can do this.")
			default:
				return fail(c, 403, "admin_only", "Members can use environments; admins change them.")
			}
		}
		return c.Next()
	}
}

// requireStaff gates the admin: staff flag, TOTP verified on this session
// and an optional IP allowlist.
func (a *API) requireStaff(c fiber.Ctx) error {
	user := currentUser(c)
	if user == nil || !user.IsStaff {
		return fail(c, 404, "not_found", "Not found.")
	}
	if c.Locals(lAuthKind) != "cookie" {
		return fail(c, 403, "session_required", "The admin needs a browser session.")
	}
	sess := currentSession(c)
	if user.TOTPEnabledAt == nil {
		return fail(c, 403, "totp_required", "Enable two-factor authentication to use the admin.")
	}
	if sess == nil || sess.TOTPVerifiedAt == nil {
		return fail(c, 403, "totp_verify", "Confirm your authenticator code for this session.")
	}
	if len(a.cfg.AdminIPAllowlist) > 0 && !ipAllowed(c.IP(), a.cfg.AdminIPAllowlist) {
		return fail(c, 403, "ip_blocked", "This network is not allowed to use the admin.")
	}
	return c.Next()
}

func ipAllowed(ipStr string, allow []string) bool {
	ip := net.ParseIP(ipStr)
	for _, a := range allow {
		if strings.Contains(a, "/") {
			if _, n, err := net.ParseCIDR(a); err == nil && ip != nil && n.Contains(ip) {
				return true
			}
		} else if a == ipStr {
			return true
		}
	}
	return false
}

// requireSudo demands a recent re-authentication for destructive actions.
func (a *API) requireSudo(c fiber.Ctx) error {
	sess := currentSession(c)
	if sess == nil || sess.SudoUntil == nil || sess.SudoUntil.Before(time.Now()) {
		return fail(c, 403, "sudo_required", "Confirm your password (or authenticator) to continue.")
	}
	return c.Next()
}

// rateLimit limits by IP for anonymous endpoints, by user otherwise.
func (a *API) rateLimit(name string, limit int64, window time.Duration) fiber.Handler {
	return func(c fiber.Ctx) error {
		if a.rdb == nil {
			return c.Next()
		}
		key := name + ":ip:" + c.IP()
		if u := currentUser(c); u != nil {
			key = name + ":u:" + u.ID
		}
		allowed, _ := cache.Allow(ctxOf(c), a.rdb, key, limit, window)
		if !allowed {
			c.Set("Retry-After", "60")
			return fail(c, 429, "rate_limited", "Too many attempts. Try again in a minute.")
		}
		return c.Next()
	}
}
