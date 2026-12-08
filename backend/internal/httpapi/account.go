package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/plans"
)

func (a *API) me(c fiber.Ctx) error {
	u := currentUser(c)
	ctx := ctxOf(c)
	orgs, err := a.st.OrgsForUser(ctx, u.ID)
	if err != nil {
		return handle(c, err)
	}
	idents, _ := a.st.IdentitiesByUser(ctx, u.ID)
	providers := []string{}
	for _, i := range idents {
		providers = append(providers, i.Provider)
	}
	var sessionInfo fiber.Map
	if s := currentSession(c); s != nil {
		sessionInfo = fiber.Map{"totpVerified": s.TOTPVerifiedAt != nil, "sudoUntil": s.SudoUntil, "sudoActive": s.SudoUntil != nil && s.SudoUntil.After(time.Now()), "createdAt": s.CreatedAt}
	}
	orgViews := make([]fiber.Map, 0, len(orgs))
	for _, o := range orgs {
		orgViews = append(orgViews, fiber.Map{"id": o.ID, "name": o.Name, "kind": o.Kind, "planCode": o.PlanCode, "planState": o.PlanState, "role": o.Role})
	}
	return ok(c, fiber.Map{"user": userView(u), "orgs": orgViews, "identities": providers, "session": sessionInfo})
}

func (a *API) updateMe(c fiber.Ctx) error {
	var in struct {
		Name, Email string
		Locale      *string
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	u := currentUser(c)
	if in.Email == "" {
		in.Email = u.Email
	}
	if in.Locale != nil {
		// "" hands the choice back to the browser.
		if *in.Locale != "" && *in.Locale != "en" && *in.Locale != "fr" {
			return failField(c, "locale", "The language is en or fr.")
		}
		if err := a.st.SetUserLocale(ctxOf(c), u.ID, *in.Locale); err != nil {
			return handle(c, err)
		}
	}
	updated, err := a.svc.UpdateProfile(ctxOf(c), u, in.Name, in.Email)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"user": userView(updated)})
}

func (a *API) deleteMe(c fiber.Ctx) error {
	if err := a.svc.DeleteAccount(ctxOf(c), currentUser(c)); err != nil {
		return handle(c, err)
	}
	a.clearSessionCookie(c)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) sessions(c fiber.Ctx) error {
	list, err := a.st.SessionsByUser(ctxOf(c), currentUser(c).ID)
	if err != nil {
		return handle(c, err)
	}
	cur := currentSession(c)
	out := make([]fiber.Map, 0, len(list))
	for _, s := range list {
		out = append(out, fiber.Map{"id": s.ID[:12], "current": cur != nil && cur.ID == s.ID, "ip": s.IP, "ua": s.UA, "lastSeenAt": s.LastSeenAt, "createdAt": s.CreatedAt})
	}
	return ok(c, fiber.Map{"sessions": out})
}

func (a *API) revokeSessions(c fiber.Ctx) error {
	keep := ""
	if s := currentSession(c); s != nil {
		keep = s.ID
	}
	n, err := a.st.DeleteUserSessions(ctxOf(c), currentUser(c).ID, keep)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"revoked": n})
}

// ---- Personal API tokens ----

func (a *API) listTokens(c fiber.Ctx) error {
	list, err := a.st.APITokensByUser(ctxOf(c), currentUser(c).ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"tokens": list})
}

func (a *API) createToken(c fiber.Ctx) error {
	var in struct {
		Name   string
		Scopes []string
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	t, token, err := a.svc.CreatePAT(ctxOf(c), currentUser(c), currentOrg(c), in.Name, in.Scopes, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"token": t, "value": token})
}

func (a *API) revokeToken(c fiber.Ctx) error {
	if err := a.st.RevokeAPIToken(ctxOf(c), currentUser(c).ID, c.Params("id")); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

// ---- Organizations ----

func (a *API) createOrg(c fiber.Ctx) error {
	var in struct{ Name string }
	if err := parse(c, &in); err != nil {
		return err
	}
	org, err := a.svc.CreateTeamOrg(ctxOf(c), currentUser(c), in.Name)
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"org": org})
}

func (a *API) orgInfo(c fiber.Ctx) error {
	org := currentOrg(c)
	limits, err := a.svc.Limits(ctxOf(c), org)
	if err != nil {
		return handle(c, err)
	}
	members, _ := a.st.CountMembers(ctxOf(c), org.ID)
	return ok(c, fiber.Map{"org": org, "role": currentRole(c), "limits": limits, "members": members})
}

func (a *API) updateOrg(c fiber.Ctx) error {
	var in struct {
		Name *string `json:"name"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	org := currentOrg(c)
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return failField(c, "name", "Name the organization.")
		}
		if err := a.st.UpdateOrgName(ctxOf(c), org.ID, name); err != nil {
			return handle(c, err)
		}
	}
	a.st.Audit(ctxOf(c), org.ID, ptr(currentUser(c).ID), "org.update", "org", org.ID, in, ip(c))
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) audit(c fiber.Ctx) error {
	before := int64(0)
	if v := c.Query("before"); v != "" {
		before = atoi64(v)
	}
	entries, err := a.st.AuditEntries(ctxOf(c), currentOrg(c).ID, before, atoi(c.Query("limit"), 50))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"entries": entries})
}

func (a *API) usageInfo(ctx context.Context, org *model.Org) (fiber.Map, error) {
	limits, err := a.svc.Limits(ctx, org)
	if err != nil {
		return nil, err
	}
	period := cache.Period(time.Now())
	var calls int64
	if a.rdb != nil {
		calls, _ = a.rdb.Get(ctx, cache.UsageKey(org.ID, period)).Int64()
	}
	if up, err := a.st.Usage(ctx, org.ID, period); err == nil && up.Calls > calls {
		calls = up.Calls
	}
	envs, _ := a.st.CountEnvironments(ctx, org.ID)
	members, _ := a.st.CountMembers(ctx, org.ID)
	var tools int
	_ = a.st.Pool().QueryRow(ctx, `select count(*) from tool_servers t join environments e on e.id = t.env_id where e.org_id = $1 and e.deleted_at is null`, org.ID).Scan(&tools)
	history, _ := a.st.UsageHistory(ctx, org.ID, 12)
	return fiber.Map{
		"period":         period,
		"calls":          calls,
		"included":       limits.IncludedCalls,
		"blocks":         plans.Blocks(calls, limits.IncludedCalls, limits.BlockSize),
		"projectedCents": plans.ProjectedCents(limits, calls),
		"callCap":        limits.CallCap,
		"capReached":     !limits.Allows(calls),
		"limits":         limits,
		"stripeReady":    false,
		"envs":           envs,
		"members":        members,
		"tools":          tools,
		"history":        history,
		"currency":       "eur",
	}, nil
}

func (a *API) usage(c fiber.Ctx) error {
	info, err := a.usageInfo(ctxOf(c), currentOrg(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, info)
}

// ---- helpers ----

func atoi(s string, def int) int {
	if s == "" {
		return def
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return def
		}
		n = n*10 + int(r-'0')
		if n > 1_000_000 {
			return def
		}
	}
	return n
}

func atoi64(s string) int64 {
	var n int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int64(r-'0')
	}
	return n
}

func parseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	return nil
}

func memberView(m model.Membership, email, name string) fiber.Map {
	return fiber.Map{"userId": m.UserID, "role": m.Role, "email": email, "name": name, "since": m.CreatedAt}
}
