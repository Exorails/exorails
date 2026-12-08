package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

// JobQueue is the Redis list the worker consumes for manual job triggers.
const JobQueue = "exorails:jobs:queue"

// BlockedHostsKey is the Redis set of upstream hosts refused by the gateway.
const BlockedHostsKey = "exorails:blocked_hosts"

func (a *API) adminRoutes(r fiber.Router) {
	r.Get("/overview", a.adminOverview)
	r.Get("/stats/daily", a.adminStatsDailyHandler)

	r.Get("/users", a.adminUsers)
	r.Get("/users/:id", a.adminUser)
	r.Post("/users/:id/verify-email", a.adminUserVerify)
	r.Post("/users/:id/reset-link", a.adminUserResetLink)
	r.Post("/users/:id/revoke-sessions", a.adminUserRevokeSessions)
	r.Post("/users/:id/suspend", a.requireSudo, a.adminUserSuspend(true))
	r.Post("/users/:id/unsuspend", a.adminUserSuspend(false))
	r.Post("/users/:id/staff", a.requireSudo, a.adminUserStaff)
	r.Delete("/users/:id", a.requireSudo, a.adminUserDelete)

	r.Get("/orgs", a.adminOrgs)
	r.Get("/orgs/:id", a.adminOrg)
	r.Get("/orgs/:id/view", a.adminOrgView)
	r.Put("/orgs/:id/plan", a.requireSudo, a.adminOrgPlan)
	r.Put("/orgs/:id/limits", a.adminOrgLimits)
	r.Delete("/orgs/:id/limits/:field", a.adminOrgLimitDelete)
	r.Put("/orgs/:id/spend-cap", a.adminOrgSpendCap)
	r.Post("/orgs/:id/suspend", a.requireSudo, a.adminOrgSuspend(true))
	r.Post("/orgs/:id/unsuspend", a.adminOrgSuspend(false))
	r.Post("/orgs/:id/notes", a.adminOrgNote)
	r.Get("/orgs/:id/audit", a.adminOrgAudit)
	r.Post("/orgs/:id/revoke-all", a.requireSudo, a.adminOrgRevokeAll)

	r.Get("/environments", a.adminEnvironments)
	r.Get("/environments/:id", a.adminEnvironment)
	r.Post("/environments/:id/probe", a.adminEnvProbe)
	r.Post("/environments/:id/suspend", a.requireSudo, a.adminEnvSuspend(true))
	r.Post("/environments/:id/unsuspend", a.adminEnvSuspend(false))
	r.Post("/environments/:id/rotate-all", a.requireSudo, a.adminEnvRotateAll)

	r.Get("/catalog", a.adminCatalog)
	r.Post("/catalog", a.adminCatalogUpsert)
	r.Patch("/catalog/:id", a.adminCatalogUpsert)
	r.Delete("/catalog/:id", a.requireSudo, a.adminCatalogDelete)
	r.Post("/catalog/:id/test", a.adminCatalogTest)
	r.Post("/catalog/:id/verify", a.adminCatalogVerify)
	r.Get("/skills", a.adminSkills)
	r.Post("/skills", a.adminSkillUpsert)
	r.Get("/skills/:id", a.adminSkill)
	r.Patch("/skills/:id", a.adminSkillUpsert)
	r.Post("/skills/:id/apply", a.adminSkillApply)
	r.Post("/skills/:id/refresh", a.adminSkillRefresh)
	r.Delete("/skills/:id", a.requireSudo, a.adminSkillDelete)

	r.Get("/connectors", a.adminConnectors)
	r.Get("/machines", a.adminMachines)

	r.Get("/upstreams", a.adminUpstreams)
	r.Get("/upstreams/blocklist", a.adminBlocklist)
	r.Put("/upstreams/blocklist", a.requireSudo, a.adminBlocklistSet)
	r.Get("/oauth-apps", a.adminOAuthApps)
	r.Post("/oauth-apps", a.requireSudo, a.adminOAuthAppUpsert)
	r.Patch("/oauth-apps/:id", a.requireSudo, a.adminOAuthAppUpsert)
	r.Delete("/oauth-apps/:id", a.requireSudo, a.adminOAuthAppDelete)
	r.Post("/oauth-apps/discover", a.adminOAuthDiscover)

	r.Get("/calls", a.adminCalls)
	r.Get("/calls/aggregates", a.adminCallAggregates)
	r.Get("/calls/export", a.adminCallsExport)

	r.Get("/plans", a.adminPlans)
	r.Put("/plans/:code", a.requireSudo, a.adminPlanUpsert)
	r.Get("/plans/history", a.adminPlanHistory)

	r.Get("/announcements", a.adminAnnouncements)
	r.Post("/announcements", a.adminAnnouncementCreate)
	r.Delete("/announcements/:id", a.adminAnnouncementDelete)
	r.Get("/flags", a.adminFlags)
	r.Put("/flags/:key", a.adminFlagUpsert)
	r.Delete("/flags/:key", a.adminFlagDelete)
	r.Get("/leads", a.adminLeads)
	r.Patch("/leads/:id", a.adminLeadUpdate)
	r.Post("/emails/preview", a.adminEmailPreview)

	r.Get("/changelog", a.adminChangelog)
	r.Post("/changelog", a.adminChangelogUpsert)
	r.Patch("/changelog/:id", a.adminChangelogUpsert)
	r.Delete("/changelog/:id", a.adminChangelogDelete)
	r.Get("/incidents", a.adminIncidents)
	r.Post("/incidents", a.adminIncidentUpsert)
	r.Patch("/incidents/:id", a.adminIncidentUpsert)

	r.Get("/system/health", a.adminSystemHealth)
	r.Get("/system/jobs", a.adminJobs)
	r.Post("/system/jobs/:job/run", a.adminJobRun)
	r.Get("/system/config", a.adminConfig)

	r.Get("/staff", a.adminStaff)
	r.Get("/audit", a.adminAudit)
	r.Get("/auth-events", a.adminAuthEvents)
}

// adminAudit records a staff action.
func (a *API) auditAdmin(c fiber.Ctx, action, targetType, targetID string, before, after any) {
	a.st.AdminAudit(ctxOf(c), ptr(currentUser(c).ID), action, targetType, targetID, before, after, ip(c))
}

// ---- Overview ----

func (a *API) adminOverview(c fiber.Ctx) error {
	ctx := ctxOf(c)
	counts, err := a.st.OverviewCounts(ctx)
	if err != nil {
		return handle(c, err)
	}
	since30 := time.Now().Add(-30 * 24 * time.Hour)
	signups, _ := a.st.SignupsPerDay(ctx, since30)
	calls, _ := a.st.CallsPerDay(ctx, since30)
	calls24, _ := a.st.CallCountsSince(ctx, "", "", time.Now().Add(-24*time.Hour))
	byStatus, _ := a.st.CallsByStatus(ctx, time.Now().Add(-24*time.Hour))
	recent, _ := a.st.RecentUsers(ctx, 10)
	revenue, _ := a.st.RevenueSummary(ctx)
	pastDue, _ := a.st.Subscriptions(ctx, "past_due", 20)
	jobs, _ := a.st.LastJobRuns(ctx)
	failedJobs := []model.JobRun{}
	for _, j := range jobs {
		if j.Status == "failed" {
			failedJobs = append(failedJobs, j)
		}
	}
	replicas := a.gatewayHealth(ctx)
	recentViews := make([]fiber.Map, 0, len(recent))
	for _, u := range recent {
		recentViews = append(recentViews, userView(&u))
	}
	return ok(c, fiber.Map{
		"counts": counts, "signupsPerDay": signups, "callsPerDay": calls, "calls24h": calls24, "callsByStatus24h": byStatus,
		"recentUsers": recentViews, "revenue": revenue, "pastDue": pastDue, "failedJobs": failedJobs, "gateway": replicas,
	})
}

func (a *API) gatewayHealth(ctx context.Context) []fiber.Map {
	out := []fiber.Map{}
	client := &http.Client{Timeout: 3 * time.Second}
	for _, u := range a.cfg.GatewayInternalURLs {
		entry := fiber.Map{"url": u, "ok": false}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/health", nil)
		if err == nil {
			if res, err := client.Do(req); err == nil {
				var body map[string]any
				_ = json.NewDecoder(res.Body).Decode(&body)
				res.Body.Close()
				entry["ok"] = res.StatusCode == 200
				entry["version"] = body["version"]
			} else {
				entry["error"] = err.Error()
			}
		}
		out = append(out, entry)
	}
	return out
}

// ---- Users ----

func (a *API) adminUsers(c fiber.Ctx) error {
	rows, err := a.st.SearchUsers(ctxOf(c), c.Query("q"), c.Query("staff") == "1", c.Query("suspended") == "1", c.Query("cursor"), atoi(c.Query("limit"), 50))
	if err != nil {
		return handle(c, err)
	}
	out := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		v := userView(&r.User)
		v["orgCount"] = r.OrgCount
		v["suspendedAt"] = r.SuspendedAt
		out = append(out, v)
	}
	next := ""
	if len(rows) > 0 && len(rows) == atoi(c.Query("limit"), 50) {
		next = rows[len(rows)-1].ID
	}
	return ok(c, fiber.Map{"users": out, "nextCursor": next})
}

func (a *API) adminUser(c fiber.Ctx) error {
	ctx := ctxOf(c)
	u, err := a.st.UserByID(ctx, c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	idents, _ := a.st.IdentitiesByUser(ctx, u.ID)
	sessions, _ := a.st.SessionsByUser(ctx, u.ID)
	orgs, _ := a.st.OrgsForUser(ctx, u.ID)
	tokens, _ := a.st.APITokensByUser(ctx, u.ID)
	v := userView(u)
	v["suspendedAt"], v["suspendedReason"] = u.SuspendedAt, u.SuspendedReason
	return ok(c, fiber.Map{"user": v, "identities": idents, "sessions": sessions, "orgs": orgs, "tokens": tokens})
}

func (a *API) adminUserVerify(c fiber.Ctx) error {
	if err := a.st.MarkEmailVerified(ctxOf(c), c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "user.verify_email", "user", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminUserResetLink(c fiber.Ctx) error {
	u, err := a.st.UserByID(ctxOf(c), c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	if err := a.svc.RequestPasswordReset(ctxOf(c), u.Email); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "user.reset_link", "user", u.ID, nil, nil)
	return ok(c, fiber.Map{"ok": true, "sentTo": u.Email})
}

func (a *API) adminUserRevokeSessions(c fiber.Ctx) error {
	n, err := a.st.DeleteUserSessions(ctxOf(c), c.Params("id"), "")
	if err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "user.revoke_sessions", "user", c.Params("id"), nil, fiber.Map{"revoked": n})
	return ok(c, fiber.Map{"revoked": n})
}

func (a *API) adminUserSuspend(suspend bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in struct{ Reason string }
		_ = parse(c, &in)
		if err := a.st.SuspendUser(ctxOf(c), c.Params("id"), in.Reason, suspend); err != nil {
			return handle(c, err)
		}
		if suspend {
			_, _ = a.st.DeleteUserSessions(ctxOf(c), c.Params("id"), "")
		}
		a.auditAdmin(c, "user.suspend", "user", c.Params("id"), nil, fiber.Map{"suspend": suspend, "reason": in.Reason})
		return ok(c, fiber.Map{"ok": true})
	}
}

func (a *API) adminUserStaff(c fiber.Ctx) error {
	var in struct{ Staff bool }
	if err := parse(c, &in); err != nil {
		return err
	}
	if c.Params("id") == currentUser(c).ID && !in.Staff {
		return fail(c, 400, "self", "You cannot remove your own staff access.")
	}
	if err := a.st.SetUserStaff(ctxOf(c), c.Params("id"), in.Staff); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "user.staff", "user", c.Params("id"), nil, fiber.Map{"staff": in.Staff})
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminUserDelete(c fiber.Ctx) error {
	u, err := a.st.UserByID(ctxOf(c), c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	if err := a.svc.DeleteAccount(ctxOf(c), u); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "user.delete", "user", u.ID, fiber.Map{"email": u.Email}, nil)
	return ok(c, fiber.Map{"ok": true})
}

// ---- Orgs ----

func (a *API) adminOrgs(c fiber.Ctx) error {
	rows, err := a.st.SearchOrgs(ctxOf(c), c.Query("q"), c.Query("plan"), c.Query("state"), c.Query("cursor"), atoi(c.Query("limit"), 50))
	if err != nil {
		return handle(c, err)
	}
	next := ""
	if len(rows) > 0 && len(rows) == atoi(c.Query("limit"), 50) {
		next = rows[len(rows)-1].ID
	}
	return ok(c, fiber.Map{"orgs": rows, "nextCursor": next})
}

func (a *API) adminOrgLoad(c fiber.Ctx) (*model.Org, error) {
	return a.st.OrgByID(ctxOf(c), c.Params("id"))
}

func (a *API) adminOrg(c fiber.Ctx) error {
	ctx := ctxOf(c)
	org, err := a.adminOrgLoad(c)
	if err != nil {
		return handle(c, err)
	}
	members, _ := a.st.Members(ctx, org.ID)
	usage, _ := a.usageInfo(ctx, org)
	overrides, _ := a.st.LimitOverrides(ctx, org.ID)
	envs, _ := a.st.EnvironmentSummaries(ctx, org.ID)
	notes, _ := a.st.Notes(ctx, org.ID)
	mv := make([]fiber.Map, 0, len(members))
	for _, m := range members {
		mv = append(mv, memberView(m.Membership, m.Email, m.Name))
	}
	return ok(c, fiber.Map{"org": org, "members": mv, "usage": usage, "overrides": overrides, "environments": envs, "notes": notes})
}

// adminOrgView is the read-only "view as" of an org's dashboard.
func (a *API) adminOrgView(c fiber.Ctx) error {
	ctx := ctxOf(c)
	org, err := a.adminOrgLoad(c)
	if err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "org.view_as", "org", org.ID, nil, nil)
	envs, _ := a.st.EnvironmentSummaries(ctx, org.ID)
	out := []fiber.Map{}
	for _, e := range envs {
		tools, _ := a.st.ToolServersByEnv(ctx, e.ID)
		secrets, _ := a.st.SecretsByEnv(ctx, e.ID)
		calls, _ := a.st.Calls(ctx, store.CallFilter{EnvID: e.ID, Limit: 10})
		out = append(out, fiber.Map{"environment": e.Environment, "toolsCount": e.ToolsCount, "secretsCount": e.SecretsCount, "calls30d": e.Calls30d, "tools": toolViews(tools), "secrets": secretViews(secrets, nil), "recentCalls": calls})
	}
	return ok(c, fiber.Map{"org": org, "environments": out})
}

func (a *API) adminOrgPlan(c fiber.Ctx) error {
	org, err := a.adminOrgLoad(c)
	if err != nil {
		return handle(c, err)
	}
	var in struct{ Plan, Interval string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if _, err := a.st.Plan(ctxOf(c), in.Plan); err != nil {
		return failField(c, "plan", "Unknown plan.")
	}
	interval := in.Interval
	if interval == "" {
		interval = "month"
	}
	if err := a.st.SetOrgPlan(ctxOf(c), org.ID, in.Plan, model.PlanStateActive, interval); err != nil {
		return handle(c, err)
	}
	a.svc.InvalidateOrg(ctxOf(c), org.ID)
	a.auditAdmin(c, "org.plan", "org", org.ID, fiber.Map{"plan": org.PlanCode}, fiber.Map{"plan": in.Plan, "interval": interval})
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminOrgLimits(c fiber.Ctx) error {
	org, err := a.adminOrgLoad(c)
	if err != nil {
		return handle(c, err)
	}
	var in struct {
		Field     string `json:"field"`
		Value     *int64 `json:"value"`
		Reason    string `json:"reason"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	switch in.Field {
	case plans.FieldIncludedCalls, plans.FieldMaxEnvs, plans.FieldMaxTools, plans.FieldMaxSkills, plans.FieldCallCap, plans.FieldRetentionHours, plans.FieldSeats:
	default:
		return failField(c, "field", "Unknown limit field.")
	}
	if in.Value == nil {
		return failField(c, "value", "A numeric value is needed (-1 = unlimited).")
	}
	if *in.Value < -1 {
		return failField(c, "value", "A limit is -1 (unlimited), 0 or more.")
	}
	ctx := ctxOf(c)
	if err := a.st.SetLimitOverride(ctx, org.ID, in.Field, in.Value, nil, in.Reason, parseTime(in.ExpiresAt), currentUser(c).ID); err != nil {
		return handle(c, err)
	}
	// The gateways' configuration version moves too: a missed invalidation
	// message must not keep serving on stale limits.
	if err := a.st.BumpOrgConfig(ctx, org.ID); err != nil {
		return handle(c, err)
	}
	a.svc.InvalidateOrg(ctx, org.ID)
	a.auditAdmin(c, "org.limit", "org", org.ID, nil, in)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminOrgLimitDelete(c fiber.Ctx) error {
	ctx := ctxOf(c)
	if err := a.st.DeleteLimitOverride(ctx, c.Params("id"), c.Params("field")); err != nil {
		return handle(c, err)
	}
	if err := a.st.BumpOrgConfig(ctx, c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.svc.InvalidateOrg(ctx, c.Params("id"))
	a.auditAdmin(c, "org.limit_delete", "org", c.Params("id"), fiber.Map{"field": c.Params("field")}, nil)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminOrgSpendCap(c fiber.Ctx) error {
	org, err := a.adminOrgLoad(c)
	if err != nil {
		return handle(c, err)
	}
	var in struct {
		SpendCapCents *int64 `json:"spendCapCents"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.st.SetOrgSpendCap(ctxOf(c), org.ID, in.SpendCapCents); err != nil {
		return handle(c, err)
	}
	a.svc.InvalidateOrg(ctxOf(c), org.ID)
	a.auditAdmin(c, "org.spend_cap", "org", org.ID, fiber.Map{"cap": org.SpendCapCents}, fiber.Map{"cap": in.SpendCapCents})
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminOrgSuspend(suspend bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		org, err := a.adminOrgLoad(c)
		if err != nil {
			return handle(c, err)
		}
		state := model.PlanStateActive
		if suspend {
			state = model.PlanStateSuspended
		}
		if err := a.st.SetOrgPlanState(ctxOf(c), org.ID, state); err != nil {
			return handle(c, err)
		}
		a.svc.InvalidateOrg(ctxOf(c), org.ID)
		a.auditAdmin(c, "org.suspend", "org", org.ID, fiber.Map{"state": org.PlanState}, fiber.Map{"state": state})
		return ok(c, fiber.Map{"ok": true})
	}
}

func (a *API) adminOrgNote(c fiber.Ctx) error {
	var in struct{ Body string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Body) == "" {
		return failField(c, "body", "Write something.")
	}
	id := c.Params("id")
	note, err := a.st.AddNote(ctxOf(c), &id, nil, currentUser(c).ID, strings.TrimSpace(in.Body))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"note": note})
}

// adminOrgAudit reads a company's audit log (folder paths, account
// addresses, IP addresses): the reading itself is recorded, as view-as is.
func (a *API) adminOrgAudit(c fiber.Ctx) error {
	entries, err := a.st.AuditEntries(ctxOf(c), c.Params("id"), atoi64(c.Query("before")), atoi(c.Query("limit"), 50))
	if err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "org.audit_view", "org", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"entries": entries})
}

// adminOrgRevokeAll kills every session, token and URL of an org (incident).
func (a *API) adminOrgRevokeAll(c fiber.Ctx) error {
	ctx := ctxOf(c)
	org, err := a.adminOrgLoad(c)
	if err != nil {
		return handle(c, err)
	}
	envs, _ := a.st.EnvironmentsByOrg(ctx, org.ID)
	keys := 0
	for _, e := range envs {
		hashes, _ := a.st.RevokeAllEnvKeys(ctx, e.ID)
		for _, h := range hashes {
			a.svc.InvalidateToken(ctx, h)
		}
		keys += len(hashes)
	}
	members, _ := a.st.Members(ctx, org.ID)
	for _, m := range members {
		_, _ = a.st.DeleteUserSessions(ctx, m.UserID, "")
		_, _ = a.st.RevokeAllAPITokens(ctx, m.UserID)
	}
	a.auditAdmin(c, "org.revoke_all", "org", org.ID, nil, fiber.Map{"keys": keys, "members": len(members)})
	return ok(c, fiber.Map{"revokedKeys": keys})
}

// ---- Environments ----

func (a *API) adminEnvironments(c fiber.Ctx) error {
	rows, err := a.st.SearchEnvironments(ctxOf(c), c.Query("q"), c.Query("cursor"), atoi(c.Query("limit"), 50))
	if err != nil {
		return handle(c, err)
	}
	next := ""
	if len(rows) > 0 && len(rows) == atoi(c.Query("limit"), 50) {
		next = rows[len(rows)-1].ID
	}
	return ok(c, fiber.Map{"environments": rows, "nextCursor": next})
}

func (a *API) adminEnvironment(c fiber.Ctx) error {
	ctx := ctxOf(c)
	env, err := a.st.EnvironmentByIDAdmin(ctx, c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	org, _ := a.st.OrgByID(ctx, env.OrgID)
	tools, _ := a.st.ToolServersByEnv(ctx, env.ID)
	secrets, _ := a.st.SecretsByEnv(ctx, env.ID)
	usedBy, _ := a.st.SecretUsers(ctx, env.ID)
	keys, _ := a.st.EnvKeys(ctx, env.ID)
	calls, _ := a.st.Calls(ctx, store.CallFilter{EnvID: env.ID, Limit: 50})
	counts, _ := a.st.CallCountsSince(ctx, env.ID, "", time.Now().Add(-24*time.Hour))
	return ok(c, fiber.Map{"environment": env, "org": org, "tools": toolViews(tools), "secrets": secretViews(secrets, usedBy), "keys": keys, "recentCalls": calls, "calls24h": counts})
}

func (a *API) adminEnvProbe(c fiber.Ctx) error {
	ctx := ctxOf(c)
	env, err := a.st.EnvironmentByIDAdmin(ctx, c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	tools, _ := a.st.ToolServersByEnv(ctx, env.ID)
	results := []fiber.Map{}
	for _, t := range tools {
		status, reason, list := a.svc.ProbeToolServer(ctx, env, &t)
		results = append(results, fiber.Map{"alias": t.Alias, "status": status, "reason": reason, "toolCount": len(list)})
	}
	a.svc.InvalidateEnv(ctx, env.ID)
	return ok(c, fiber.Map{"results": results})
}

func (a *API) adminEnvSuspend(suspend bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in struct{ Reason string }
		_ = parse(c, &in)
		if in.Reason == "" {
			in.Reason = "abuse"
		}
		if err := a.st.SuspendEnvironment(ctxOf(c), c.Params("id"), in.Reason, suspend); err != nil {
			return handle(c, err)
		}
		a.svc.InvalidateEnv(ctxOf(c), c.Params("id"))
		if suspend {
			keys, _ := a.st.EnvKeys(ctxOf(c), c.Params("id"))
			for _, k := range keys {
				a.svc.InvalidateToken(ctxOf(c), k.TokenHash)
			}
		}
		a.auditAdmin(c, "env.suspend", "environment", c.Params("id"), nil, fiber.Map{"suspend": suspend, "reason": in.Reason})
		return ok(c, fiber.Map{"ok": true})
	}
}

func (a *API) adminEnvRotateAll(c fiber.Ctx) error {
	hashes, err := a.st.RevokeAllEnvKeys(ctxOf(c), c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	for _, h := range hashes {
		a.svc.InvalidateToken(ctxOf(c), h)
	}
	a.auditAdmin(c, "env.rotate_all", "environment", c.Params("id"), nil, fiber.Map{"revoked": len(hashes)})
	return ok(c, fiber.Map{"revoked": len(hashes)})
}

// ---- Catalog ----

// adminCatalog lists the curated entries by default; q searches the whole
// catalogue (including the MCP Registry import) and source filters it
// (manual | registry | verified).
func (a *API) adminCatalog(c fiber.Ctx) error {
	ctx := ctxOf(c)
	q, source := strings.TrimSpace(c.Query("q")), c.Query("source")
	var entries []model.CatalogEntry
	var err error
	if q == "" && source == "" {
		entries, err = a.st.Catalog(ctx, true)
	} else {
		entries, err = a.st.CatalogAdminList(ctx, q, source, atoi(c.Query("limit"), 200))
	}
	if err != nil {
		return handle(c, err)
	}
	adoption, _ := a.st.CatalogAdoption(ctx)
	stats, _ := a.st.CatalogStats(ctx)
	return ok(c, fiber.Map{"catalog": entries, "adoption": adoption, "stats": stats, "query": q, "source": source})
}

func (a *API) adminCatalogVerify(c fiber.Ctx) error {
	var in struct{ Verified bool }
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.st.SetCatalogVerified(ctxOf(c), c.Params("id"), in.Verified); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "catalog.verify", "catalog", c.Params("id"), nil, fiber.Map{"verified": in.Verified})
	fresh, _ := a.st.CatalogEntry(ctxOf(c), c.Params("id"))
	return ok(c, fiber.Map{"entry": fresh})
}

// ---- OAuth apps (pre-registered clients) ----

func oauthAppView(app model.OAuthApp) fiber.Map {
	return fiber.Map{"id": app.ID, "issuer": app.Issuer, "name": app.Name, "clientId": app.ClientID, "hasSecret": len(app.ClientSecretEnc) > 0, "tokenAuth": app.TokenAuth,
		"scopes": app.Scopes, "notes": app.Notes, "createdBy": app.CreatedBy, "createdAt": app.CreatedAt, "updatedAt": app.UpdatedAt}
}

func (a *API) adminOAuthApps(c fiber.Ctx) error {
	apps, err := a.st.OAuthApps(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	views := make([]fiber.Map, 0, len(apps))
	for _, app := range apps {
		views = append(views, oauthAppView(app))
	}
	return ok(c, fiber.Map{"apps": views, "redirectUri": a.cfg.PublicAPIURL + service.UpstreamRedirectPath, "clientMetadataUrl": a.cfg.PublicAPIURL + service.CIMDPath})
}

func (a *API) adminOAuthAppUpsert(c fiber.Ctx) error {
	var in struct {
		Issuer, Name, ClientID, ClientSecret, TokenAuth, Scopes, Notes string
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	in.Issuer = strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
	if _, err := a.svc.Guard.ValidateURL(in.Issuer); err != nil {
		return failField(c, "issuer", "The issuer must be the https URL of the authorization server, like https://github.com/login/oauth.")
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.ClientID) == "" {
		return failField(c, "clientId", "A name and a client id are needed.")
	}
	switch in.TokenAuth {
	case "", "post":
		in.TokenAuth = "post"
	case "basic", "none":
	default:
		return failField(c, "tokenAuth", "Token authentication must be post, basic or none.")
	}
	app := &model.OAuthApp{ID: c.Params("id"), Issuer: in.Issuer, Name: strings.TrimSpace(in.Name), ClientID: strings.TrimSpace(in.ClientID), TokenAuth: in.TokenAuth, Scopes: strings.TrimSpace(in.Scopes), Notes: strings.TrimSpace(in.Notes), CreatedBy: ptr(currentUser(c).Email)}
	if app.ID == "" {
		app.ID = ids.NewString()
	}
	if in.ClientSecret != "" {
		enc, err := a.svc.SealOAuthAppSecret(app.ID, in.ClientSecret)
		if err != nil {
			return handle(c, err)
		}
		app.ClientSecretEnc = enc
	}
	if err := a.st.UpsertOAuthApp(ctxOf(c), app); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return failField(c, "issuer", "An app already exists for this issuer.")
		}
		return handle(c, err)
	}
	a.auditAdmin(c, "oauth_app.upsert", "oauth_app", app.ID, nil, fiber.Map{"issuer": app.Issuer, "clientId": app.ClientID, "secretChanged": in.ClientSecret != ""})
	fresh, _ := a.st.OAuthApp(ctxOf(c), app.ID)
	if fresh == nil {
		fresh = app
	}
	return ok(c, fiber.Map{"app": oauthAppView(*fresh)})
}

func (a *API) adminOAuthAppDelete(c fiber.Ctx) error {
	if err := a.st.DeleteOAuthApp(ctxOf(c), c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "oauth_app.delete", "oauth_app", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"ok": true})
}

// adminOAuthDiscover reads the authorization server of an MCP endpoint so
// the admin knows the issuer, whether an app is needed, and which token
// authentication the provider accepts.
func (a *API) adminOAuthDiscover(c fiber.Ctx) error {
	var in struct{ URL string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if _, err := a.svc.Guard.ValidateURL(in.URL); err != nil {
		return failField(c, "url", "An https MCP endpoint is needed.")
	}
	dctx, cancel := context.WithTimeout(ctxOf(c), 15*time.Second)
	defer cancel()
	pr, meta, err := oauthclient.Discover(dctx, a.svc.Guard, in.URL)
	if err != nil {
		return fail(c, 502, "discovery", "Could not discover an authorization server: "+err.Error())
	}
	app, _ := a.st.OAuthAppByIssuer(ctxOf(c), meta.Issuer)
	out := fiber.Map{
		"resource": pr.Resource, "issuer": meta.Issuer, "authorizationEndpoint": meta.AuthorizationEndpoint, "tokenEndpoint": meta.TokenEndpoint,
		"dcr": meta.SupportsDCR(), "cimd": meta.ClientIDMetadataDocSupported, "tokenAuth": meta.PreferredTokenAuth(), "tokenAuthMethods": meta.TokenEndpointAuthMethodsSupported,
		"scopes": append(pr.ScopesSupported, meta.ScopesSupported...), "needsApp": !meta.SupportsDCR() && !meta.ClientIDMetadataDocSupported,
	}
	if app != nil {
		out["app"] = oauthAppView(*app)
	}
	return ok(c, out)
}

func (a *API) adminCatalogUpsert(c fiber.Ctx) error {
	var e model.CatalogEntry
	if err := parse(c, &e); err != nil {
		return err
	}
	if id := c.Params("id"); id != "" {
		e.ID = id
	}
	e.ID = ids.Slugify(e.ID)
	if e.ID == "" || strings.TrimSpace(e.Name) == "" {
		return failField(c, "id", "An id and a name are needed.")
	}
	if e.URL != "" {
		if _, err := a.svc.Guard.ValidateURL(e.URL); err != nil {
			return failField(c, "url", "The URL must be https.")
		}
	}
	if e.Transport == "" {
		e.Transport = "http"
	}
	if e.AuthMode == "" {
		e.AuthMode = "none"
	}
	if e.Mono == "" {
		e.Mono = strings.ToUpper(e.ID[:1]) + e.ID[1:min(2, len(e.ID))]
	}
	before, _ := a.st.CatalogEntry(ctxOf(c), e.ID)
	if err := a.st.UpsertCatalogEntry(ctxOf(c), &e); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "catalog.upsert", "catalog", e.ID, before, e)
	fresh, _ := a.st.CatalogEntry(ctxOf(c), e.ID)
	return ok(c, fiber.Map{"entry": fresh})
}

func (a *API) adminCatalogDelete(c fiber.Ctx) error {
	if err := a.st.DeleteCatalogEntry(ctxOf(c), c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "catalog.delete", "catalog", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"ok": true})
}

// adminCatalogTest probes a catalogue URL anonymously (no credentials):
// "needs_auth" means the server answers and wants a key, which is fine.
func (a *API) adminCatalogTest(c fiber.Ctx) error {
	e, err := a.st.CatalogEntry(ctxOf(c), c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	if e.URL == "" {
		return ok(c, fiber.Map{"status": "n/a", "reason": "no fixed URL"})
	}
	pctx, cancel := context.WithTimeout(ctxOf(c), 20*time.Second)
	defer cancel()
	tools, status, reason := a.svc.Dialer.Probe(pctx, upstreamSpec(e.URL, e.Transport))
	return ok(c, fiber.Map{"status": status, "reason": reason, "toolCount": len(tools)})
}

// ---- Connectors ----

// adminConnectors reports the gateway-run connectors across all orgs: usage
// and health per type, and the instances with a problem for triage.
func (a *API) adminConnectors(c fiber.Ctx) error {
	ctx := ctxOf(c)
	stats, err := a.st.ConnectorTypeStats(ctx)
	if err != nil {
		return handle(c, err)
	}
	instances, _ := a.st.ConnectorInstances(ctx, store.ConnectorInstanceFilter{Connector: c.Query("connector"), Status: c.Query("status"), Limit: atoi(c.Query("limit"), 100)})
	// The connectors this build knows, so the admin sees which are available.
	available := make([]fiber.Map, 0)
	for _, cn := range connectors.All() {
		sp := cn.Spec()
		available = append(available, fiber.Map{"type": sp.Type, "name": sp.Name})
	}
	return ok(c, fiber.Map{"stats": stats, "instances": instances, "available": available})
}

// ---- Upstreams ----

func (a *API) adminUpstreams(c fiber.Ctx) error {
	hosts, err := a.st.UpstreamHosts(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"hosts": hosts})
}

func (a *API) adminBlocklist(c fiber.Ctx) error {
	hosts := []string{}
	if a.rdb != nil {
		hosts, _ = a.rdb.SMembers(ctxOf(c), BlockedHostsKey).Result()
	}
	return ok(c, fiber.Map{"hosts": hosts})
}

func (a *API) adminBlocklistSet(c fiber.Ctx) error {
	var in struct{ Hosts []string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if a.rdb == nil {
		return fail(c, 503, "no_redis", "Redis is required.")
	}
	ctx := ctxOf(c)
	before, _ := a.rdb.SMembers(ctx, BlockedHostsKey).Result()
	pipe := a.rdb.TxPipeline()
	pipe.Del(ctx, BlockedHostsKey)
	for _, h := range in.Hosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			pipe.SAdd(ctx, BlockedHostsKey, h)
		}
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "upstreams.blocklist", "blocklist", "", before, in.Hosts)
	return ok(c, fiber.Map{"ok": true})
}

// ---- Calls ----

func (a *API) adminCallFilter(c fiber.Ctx) store.CallFilter {
	f := store.CallFilter{OrgID: c.Query("org"), EnvID: c.Query("env"), Tool: c.Query("tool"), Status: c.Query("status"), Agent: c.Query("agent"), Limit: atoi(c.Query("limit"), 100)}
	f.Since = parseTime(c.Query("since"))
	f.Until = parseTime(c.Query("until"))
	if cur := c.Query("cursor"); cur != "" {
		if i := strings.IndexByte(cur, '|'); i > 0 {
			f.CursorTS = parseTime(cur[:i])
			f.CursorID = atoi64(cur[i+1:])
		}
	}
	return f
}

func (a *API) adminCalls(c fiber.Ctx) error {
	f := a.adminCallFilter(c)
	rows, err := a.st.Calls(ctxOf(c), f)
	if err != nil {
		return handle(c, err)
	}
	next := ""
	if len(rows) == f.Limit && len(rows) > 0 {
		last := rows[len(rows)-1]
		next = last.TS.UTC().Format(time.RFC3339Nano) + "|" + itoa64(last.ID)
	}
	return ok(c, fiber.Map{"calls": rows, "nextCursor": next})
}

func (a *API) adminCallAggregates(c fiber.Ctx) error {
	ctx := ctxOf(c)
	since := time.Now().Add(-24 * time.Hour)
	if s := parseTime(c.Query("since")); s != nil {
		since = *s
	}
	top, _ := a.st.TopTools(ctx, "", "", since, 20)
	byStatus, _ := a.st.CallsByStatus(ctx, since)
	perDay, _ := a.st.CallsPerDay(ctx, since)
	orgs, _ := a.st.TopOrgsByCalls(ctx, since, 20)
	keys, _ := a.st.TopKeysByCalls(ctx, time.Now().Add(-time.Hour), 20)
	return ok(c, fiber.Map{"topTools": top, "byStatus": byStatus, "perDay": perDay, "topOrgs": orgs, "hotKeysLastHour": keys})
}

func (a *API) adminCallsExport(c fiber.Ctx) error {
	f := a.adminCallFilter(c)
	f.Limit = 200
	c.Set("Content-Type", "text/csv")
	c.Set("Content-Disposition", `attachment; filename="calls.csv"`)
	var sb strings.Builder
	w := csv.NewWriter(&sb)
	_ = w.Write([]string{"ts", "org_id", "env_id", "key_id", "tool", "agent", "status", "latency_ms", "upstream_ms", "error_code", "error_text"})
	for page := 0; page < 50; page++ {
		rows, err := a.st.Calls(ctxOf(c), f)
		if err != nil {
			return handle(c, err)
		}
		for _, r := range rows {
			_ = w.Write([]string{r.TS.UTC().Format(time.RFC3339), r.OrgID, r.EnvID, deref(r.KeyID), r.ToolName, r.Agent, r.Status, fmt.Sprint(r.LatencyMs), fmt.Sprint(r.UpstreamMs), deref(r.ErrorCode), deref(r.ErrorText)})
		}
		if len(rows) < f.Limit {
			break
		}
		last := rows[len(rows)-1]
		ts := last.TS
		f.CursorTS, f.CursorID = &ts, last.ID
	}
	w.Flush()
	a.auditAdmin(c, "calls.export", "calls", "", nil, fiber.Map{"org": f.OrgID, "env": f.EnvID})
	return c.SendString(sb.String())
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---- Plans ----

func (a *API) adminPlans(c fiber.Ctx) error {
	list, err := a.st.Plans(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"plans": list})
}

func (a *API) adminPlanUpsert(c fiber.Ctx) error {
	var p model.PlanDefinition
	if err := parse(c, &p); err != nil {
		return err
	}
	p.Code = c.Params("code")
	if p.Name == "" {
		return failField(c, "name", "Name the plan.")
	}
	before, _ := a.st.Plan(ctxOf(c), p.Code)
	if before != nil && p.BrowserAddonCents == 0 && p.BrowserMinutesMonthly == 0 && p.BrowserMaxConcurrent == 0 {
		p.BrowserAddonCents = before.BrowserAddonCents
		p.BrowserMinutesMonthly = before.BrowserMinutesMonthly
		p.BrowserMaxConcurrent = before.BrowserMaxConcurrent
	}
	if before != nil && len(p.StripePriceIDs) == 0 {
		p.StripePriceIDs = before.StripePriceIDs
		if p.BaseCentsMonthly != before.BaseCentsMonthly || p.BaseCentsYearly != before.BaseCentsYearly || p.ExtraSeatCents != before.ExtraSeatCents {
			// A Stripe price is immutable: new amounts need new prices,
			// which billing.EnsurePrices creates (at the next API start or
			// the next checkout).
			p.StripePriceIDs = json.RawMessage("{}")
		}
	}
	if err := a.st.UpsertPlan(ctxOf(c), &p); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "plan.upsert", "plan", p.Code, before, p)
	// Every org on this plan gets fresh limits.
	orgs, _ := a.st.OrgsByPlan(ctxOf(c), p.Code)
	for _, o := range orgs {
		a.svc.InvalidateOrg(ctxOf(c), o.ID)
	}
	fresh, _ := a.st.Plan(ctxOf(c), p.Code)
	return ok(c, fiber.Map{"plan": fresh})
}

func (a *API) adminPlanHistory(c fiber.Ctx) error {
	entries, err := a.st.AdminAuditEntries(ctxOf(c), 0, 200)
	if err != nil {
		return handle(c, err)
	}
	out := []model.AdminAuditEntry{}
	for _, e := range entries {
		if e.TargetType == "plan" {
			out = append(out, e)
		}
	}
	return ok(c, fiber.Map{"entries": out})
}

// ---- Support ----

func (a *API) adminAnnouncements(c fiber.Ctx) error {
	list, err := a.st.Announcements(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"announcements": list})
}

func (a *API) adminAnnouncementCreate(c fiber.Ctx) error {
	var in struct {
		Kind, Text, Audience string
		StartsAt, EndsAt     string
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Text) == "" {
		return failField(c, "text", "Write the announcement.")
	}
	if in.Kind == "" {
		in.Kind = "banner"
	}
	if in.Audience == "" {
		in.Audience = "all"
	}
	starts := time.Now()
	if t := parseTime(in.StartsAt); t != nil {
		starts = *t
	}
	ann, err := a.st.CreateAnnouncement(ctxOf(c), in.Kind, strings.TrimSpace(in.Text), in.Audience, starts, parseTime(in.EndsAt), currentUser(c).ID)
	if err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "announcement.create", "announcement", ann.ID, nil, ann)
	return c.Status(201).JSON(fiber.Map{"announcement": ann})
}

func (a *API) adminAnnouncementDelete(c fiber.Ctx) error {
	if err := a.st.DeleteAnnouncement(ctxOf(c), c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "announcement.delete", "announcement", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminFlags(c fiber.Ctx) error {
	list, err := a.st.FeatureFlags(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"flags": list})
}

func (a *API) adminFlagUpsert(c fiber.Ctx) error {
	var f model.FeatureFlag
	if err := parse(c, &f); err != nil {
		return err
	}
	f.Key = ids.Slugify(c.Params("key"))
	if f.Key == "" {
		return failField(c, "key", "A key is needed.")
	}
	uid := currentUser(c).ID
	f.UpdatedBy = &uid
	if err := a.st.UpsertFeatureFlag(ctxOf(c), &f); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "flag.upsert", "flag", f.Key, nil, f)
	return ok(c, fiber.Map{"flag": f})
}

func (a *API) adminFlagDelete(c fiber.Ctx) error {
	if err := a.st.DeleteFeatureFlag(ctxOf(c), c.Params("key")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "flag.delete", "flag", c.Params("key"), nil, nil)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminLeads(c fiber.Ctx) error {
	list, err := a.st.Leads(ctxOf(c), c.Query("status"))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"leads": list})
}

func (a *API) adminLeadUpdate(c fiber.Ctx) error {
	var in struct {
		Status  string  `json:"status"`
		OwnerID *string `json:"ownerId"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	switch in.Status {
	case "new", "contacted", "qualified", "won", "lost", "spam":
	default:
		return failField(c, "status", "Status must be new, contacted, qualified, won, lost or spam.")
	}
	if err := a.st.UpdateLead(ctxOf(c), c.Params("id"), in.Status, in.OwnerID); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "lead.update", "lead", c.Params("id"), nil, in)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminEmailPreview(c fiber.Ctx) error {
	var in struct{ Template, To string }
	if err := parse(c, &in); err != nil {
		return err
	}
	to := in.To
	if to == "" {
		to = currentUser(c).Email
	}
	link := a.cfg.PublicAppURL + "/example"
	var m mailer.Message
	switch in.Template {
	case "verify":
		m = mailer.VerifyEmail(to, link)
	case "magic":
		m = mailer.MagicLink(to, link)
	case "reset":
		m = mailer.ResetPassword(to, link)
	case "invite":
		m = mailer.Invite(to, "Acme", "Mara Lindqvist", link)
	case "free_exhausted":
		m = mailer.FreeExhausted(to, link)
	case "spend_cap":
		m = mailer.SpendCapReached(to, "$20.00", link)
	case "grant_expired":
		m = mailer.GrantExpired(to, "Linear", "Acme API", link)
	case "connection_expired":
		m = mailer.ConnectionExpired(to, "Gmail", "acme-support", link)
	case "payment_failed":
		m = mailer.PaymentFailed(to, link)
	case "suspended":
		m = mailer.EnvironmentsSuspended(to, link)
	case "url_expiring":
		m = mailer.URLExpiring(to, "acme-api", "6 December 2026", 3, link)
	case "lead_received":
		m = mailer.LeadReceived(to, "Mara Lindqvist", "mara@acme.dev", "Acme", "50 to 200", "We run support for twelve brands and want one gateway per brand, with Zendesk and the shared Drive.")
	case "signup_received":
		m = mailer.SignupReceived(to, "Mara Lindqvist", "mara@lindqvist.dev", "GitHub")
	default:
		return failField(c, "template", "Unknown template.")
	}
	if c.Query("send") == "1" {
		if err := a.svc.Mailer.Send(ctxOf(c), m); err != nil {
			return handle(c, err)
		}
	}
	return ok(c, fiber.Map{"subject": m.Subject, "text": m.Text, "html": m.HTML, "templates": []string{"verify", "magic", "reset", "invite", "free_exhausted", "spend_cap", "grant_expired", "connection_expired", "payment_failed", "suspended", "url_expiring", "lead_received", "signup_received"}})
}

// ---- Content ----

func (a *API) adminChangelog(c fiber.Ctx) error {
	list, err := a.st.Changelog(ctxOf(c), false)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"entries": list})
}

func (a *API) adminChangelogUpsert(c fiber.Ctx) error {
	var e model.ChangelogEntry
	if err := parse(c, &e); err != nil {
		return err
	}
	if id := c.Params("id"); id != "" {
		e.ID = id
	}
	if strings.TrimSpace(e.Title) == "" {
		return failField(c, "title", "Give the entry a title.")
	}
	if e.Slug == "" {
		e.Slug = ids.Slugify(e.Title)
	}
	uid := currentUser(c).ID
	e.CreatedBy = &uid
	if err := a.st.UpsertChangelog(ctxOf(c), &e); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "changelog.upsert", "changelog", e.ID, nil, fiber.Map{"title": e.Title, "published": e.PublishedAt})
	fresh, _ := a.st.ChangelogEntry(ctxOf(c), e.ID)
	return ok(c, fiber.Map{"entry": fresh})
}

func (a *API) adminChangelogDelete(c fiber.Ctx) error {
	if err := a.st.DeleteChangelog(ctxOf(c), c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "changelog.delete", "changelog", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) adminIncidents(c fiber.Ctx) error {
	list, err := a.st.Incidents(ctxOf(c), false)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"incidents": list})
}

func (a *API) adminIncidentUpsert(c fiber.Ctx) error {
	var in struct {
		Title      string   `json:"title"`
		Status     string   `json:"status"`
		Components []string `json:"components"`
		Update     string   `json:"update"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	inc := &model.Incident{StartedAt: time.Now()}
	if id := c.Params("id"); id != "" {
		existing, err := a.st.Incident(ctxOf(c), id)
		if err != nil {
			return handle(c, err)
		}
		inc = existing
	}
	if in.Title != "" {
		inc.Title = in.Title
	}
	if inc.Title == "" {
		return failField(c, "title", "Give the incident a title.")
	}
	switch in.Status {
	case "investigating", "identified", "monitoring", "resolved":
		inc.Status = in.Status
	case "":
		if inc.Status == "" {
			inc.Status = "investigating"
		}
	default:
		return failField(c, "status", "Unknown status.")
	}
	if in.Components != nil {
		inc.Components = in.Components
	}
	if in.Update != "" {
		var updates []map[string]any
		_ = json.Unmarshal(inc.Updates, &updates)
		updates = append(updates, map[string]any{"at": time.Now().UTC(), "status": inc.Status, "text": in.Update, "by": currentUser(c).Name})
		inc.Updates, _ = json.Marshal(updates)
	}
	if inc.Status == "resolved" && inc.ResolvedAt == nil {
		now := time.Now()
		inc.ResolvedAt = &now
	}
	if inc.Status != "resolved" {
		inc.ResolvedAt = nil
	}
	if err := a.st.UpsertIncident(ctxOf(c), inc); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "incident.upsert", "incident", inc.ID, nil, fiber.Map{"status": inc.Status, "title": inc.Title})
	return ok(c, fiber.Map{"incident": inc})
}

// ---- System ----

func (a *API) adminSystemHealth(c fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(ctxOf(c), 5*time.Second)
	defer cancel()
	out := fiber.Map{"api": fiber.Map{"ok": true, "version": a.version}}
	dbOK := a.st.Pool().Ping(ctx) == nil
	stat := a.st.Pool().Stat()
	out["db"] = fiber.Map{"ok": dbOK, "totalConns": stat.TotalConns(), "idleConns": stat.IdleConns(), "acquired": stat.AcquiredConns()}
	if a.rdb != nil {
		redisOK := a.rdb.Ping(ctx).Err() == nil
		queue, _ := a.rdb.LLen(ctx, JobQueue).Result()
		out["redis"] = fiber.Map{"ok": redisOK, "jobQueue": queue}
	}
	out["gateway"] = a.gatewayHealth(ctx)
	out["worker"] = a.workerHealth(ctx)
	var callsToday int64
	_ = a.st.Pool().QueryRow(ctx, `select count(*) from calls where ts >= date_trunc('day', now())`).Scan(&callsToday)
	out["callsToday"] = callsToday
	return ok(c, out)
}

// workerHealth is the worker's last heartbeat (model.WorkerHeartbeatKey): ok
// while it beats, with its version, start time and switches. A worker
// restarting in a loop shows a recent start time at every look.
func (a *API) workerHealth(ctx context.Context) fiber.Map {
	out := fiber.Map{"ok": false}
	if a.rdb == nil {
		return out
	}
	raw, err := a.rdb.Get(ctx, model.WorkerHeartbeatKey).Bytes()
	if err != nil {
		out["error"] = "no heartbeat for 90 seconds"
		return out
	}
	var hb model.WorkerHeartbeat
	if err := json.Unmarshal(raw, &hb); err != nil {
		out["error"] = "unreadable heartbeat"
		return out
	}
	return fiber.Map{"ok": time.Since(hb.At) < 90*time.Second, "at": hb.At, "startedAt": hb.StartedAt, "version": hb.Version, "cron": hb.Cron}
}

func (a *API) adminJobs(c fiber.Ctx) error {
	last, err := a.st.LastJobRuns(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	runs, _ := a.st.JobRuns(ctxOf(c), atoi(c.Query("limit"), 100))
	return ok(c, fiber.Map{"last": last, "runs": runs, "available": []string{"probes", "rollups", "retention", "partitions", "usage", "purge", "sessions",
		"rewrap", "key_expiry", "registry_sync", "registry_probe", "registry_logos", "registry_stars", "skills_discover", "skills_stars", "skills_logos", "skills_refresh"}})
}

func (a *API) adminJobRun(c fiber.Ctx) error {
	if a.rdb == nil {
		return fail(c, 503, "no_redis", "Redis is required to trigger jobs.")
	}
	job := c.Params("job")
	if err := a.rdb.LPush(ctxOf(c), JobQueue, job+"|"+currentUser(c).Email).Err(); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "job.trigger", "job", job, nil, nil)
	return ok(c, fiber.Map{"queued": job})
}

func (a *API) adminConfig(c fiber.Ctx) error {
	cfg := a.cfg
	return ok(c, fiber.Map{
		"env": cfg.Env, "version": cfg.GitSHA, "selfHosted": cfg.SelfHosted,
		"publicWebUrl": cfg.PublicWebURL, "publicAppUrl": cfg.PublicAppURL, "publicApiUrl": cfg.PublicAPIURL, "publicMcpUrl": cfg.PublicMCPURL,
		"cookieDomain": cfg.CookieDomain, "mailTransport": cfg.MailTransport, "mailFrom": cfg.MailFrom,
		"github": cfg.GitHubConfigured(), "google": cfg.GoogleConfigured(), "oidc": cfg.OIDCConfigured(),
		"githubApiToken": cfg.GitHubAPIToken != "", "staffEmails": cfg.StaffEmails, "adminIpAllowlist": cfg.AdminIPAllowlist,
		"upstreamTimeout": cfg.UpstreamTimeout.String(), "gatewayRatePerSecond": cfg.GatewayRatePerSecond, "gatewayReplicas": cfg.GatewayInternalURLs,
		"connectEnabled": cfg.ConnectEnabled(), "browserEnabled": cfg.BrowserEnabled(),
	})
}

// ---- Security ----

func (a *API) adminStaff(c fiber.Ctx) error {
	rows, err := a.st.SearchUsers(ctxOf(c), "", true, false, "", 200)
	if err != nil {
		return handle(c, err)
	}
	out := []fiber.Map{}
	for _, r := range rows {
		sessions, _ := a.st.SessionsByUser(ctxOf(c), r.ID)
		var last *time.Time
		if len(sessions) > 0 {
			last = &sessions[0].LastSeenAt
		}
		v := userView(&r.User)
		v["lastSeenAt"] = last
		v["activeSessions"] = len(sessions)
		out = append(out, v)
	}
	return ok(c, fiber.Map{"staff": out})
}

func (a *API) adminAudit(c fiber.Ctx) error {
	entries, err := a.st.AdminAuditEntries(ctxOf(c), atoi64(c.Query("before")), atoi(c.Query("limit"), 100))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"entries": entries})
}

func (a *API) adminAuthEvents(c fiber.Ctx) error {
	rows, err := a.st.Pool().Query(ctxOf(c), `select s.user_id, u.email, s.ip, s.ua, s.created_at, s.last_seen_at, s.totp_verified_at is not null from sessions s join users u on u.id = s.user_id order by s.created_at desc limit 200`)
	if err != nil {
		return handle(c, err)
	}
	defer rows.Close()
	out := []fiber.Map{}
	for rows.Next() {
		var userID, email string
		var ipv, uav *string
		var created, seen time.Time
		var totp bool
		if err := rows.Scan(&userID, &email, &ipv, &uav, &created, &seen, &totp); err != nil {
			return handle(c, err)
		}
		out = append(out, fiber.Map{"userId": userID, "email": email, "ip": ipv, "ua": uav, "createdAt": created, "lastSeenAt": seen, "totp": totp})
	}
	return ok(c, fiber.Map{"sessions": out})
}

// upstreamSpec builds an anonymous probe spec.
func upstreamSpec(url, transport string) upstreamSpecT {
	return upstreamSpecT{URL: url, Transport: transport, Timeout: 15 * time.Second}
}

// adminStatsDailyHandler returns per-day signup and conversion statistics
// to staff (the admin group's requireStaff).
func (a *API) adminStatsDailyHandler(c fiber.Ctx) error { return a.dailyStats(c) }

// statsDailyByToken serves the same statistics to a script holding
// STATS_READ_ONLY_TOKEN, sent as X-Stats-Token (Authorization: Bearer is
// the API keys' header, checked before any route), outside the admin and
// its browser-session rule; the route does not exist without the token.
func (a *API) statsDailyByToken(c fiber.Ctx) error {
	want := a.cfg.StatsReadOnlyToken
	got := c.Get("X-Stats-Token")
	if want == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return fail(c, 404, "not_found", "Not found.")
	}
	return a.dailyStats(c)
}

// dailyStats is GET …/stats/daily?from=YYYY-MM-DD&to=YYYY-MM-DD.
func (a *API) dailyStats(c fiber.Ctx) error {
	// Parse date range
	from := c.Query("from")
	to := c.Query("to")
	if from == "" || to == "" {
		return handle(c, service.FieldError("from", "from and to are required (YYYY-MM-DD)"))
	}
	fromDate, err := time.Parse("2006-01-02", from)
	if err != nil {
		return handle(c, service.FieldError("from", "Invalid date format (use YYYY-MM-DD)"))
	}
	toDate, err := time.Parse("2006-01-02", to)
	if err != nil {
		return handle(c, service.FieldError("to", "Invalid date format (use YYYY-MM-DD)"))
	}
	if toDate.Before(fromDate) {
		return handle(c, service.FieldError("to", "to must be >= from"))
	}

	// Fetch stats
	stats, err := a.st.DailyStats(c.Context(), fromDate, toDate)
	if err != nil {
		return handle(c, err)
	}

	return ok(c, fiber.Map{"days": stats})
}

var _ = service.Fail
