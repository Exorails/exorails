package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
)

func (a *API) routes(app *fiber.App) {
	app.Get("/health", a.health)
	app.Get("/health/version", func(c fiber.Ctx) error { return ok(c, fiber.Map{"service": "api", "version": a.version}) })
	app.Get(service.CIMDPath, a.clientMetadata)
	// Exorails Connect downloads: the installer and the agent builds.
	app.Get("/connect/install.sh", a.connectInstall)
	app.Get("/connect/dist/:file", a.connectDist)

	app.Use(a.authenticate)

	v1 := app.Group("/v1")

	// Public
	v1.Get("/plans", a.plans)
	v1.Post("/contact", a.rateLimit("contact", 5, time.Hour), a.contact)
	v1.Get("/changelog", a.changelogPublic)
	v1.Get("/status", a.statusPublic)
	v1.Get("/announcements", a.announcementsPublic)
	v1.Get("/config", a.publicConfig)
	// Daily signup and conversion stats for a script with STATS_READ_ONLY_TOKEN
	// (X-Stats-Token; staff read them at /v1/admin/stats/daily). Registered
	// before the signed-in groups, which would ask for a session.
	v1.Get("/stats/daily", a.rateLimit("stats_daily", 30, time.Minute), a.statsDailyByToken)
	// The catalogue is public: the marketing site lists it and logos are
	// plain images.
	v1.Get("/catalog", a.catalog)
	v1.Get("/catalog/:id/logo", a.catalogLogo)
	// Skills are public too: the marketing site lists the catalogue.
	v1.Get("/skills", a.skillsCatalog)
	v1.Get("/skills/:id", a.skillPublic)
	v1.Get("/skills/:id/logo", a.skillLogo)
	// Exorails Connect, agent-facing (machine token, no session). Registered
	// before the org group: its middleware applies to every later /v1 route.
	v1.Post("/connect/enroll", a.rateLimit("enroll", 20, time.Minute), a.connectEnroll)
	v1.Get("/connect/me", a.requireMachine, a.connectMe)
	v1.Post("/connect/metrics", a.requireMachine, a.connectMetrics)

	// Auth
	au := v1.Group("/auth")
	au.Post("/register", a.rateLimit("register", 10, time.Hour), a.register)
	au.Post("/login", a.rateLimit("login", 10, time.Minute), a.login)
	au.Post("/logout", a.logout)
	au.Post("/magic", a.rateLimit("magic", 5, time.Minute), a.magicRequest)
	au.Post("/magic/consume", a.magicConsume)
	au.Post("/verify", a.verifyEmail)
	au.Post("/verify/resend", a.requireUser, a.rateLimit("verify", 3, time.Minute), a.verifyResend)
	au.Post("/password/reset", a.rateLimit("reset", 5, time.Minute), a.resetRequest)
	au.Post("/password/reset/consume", a.resetConsume)
	au.Get("/github", a.socialStart("github"))
	au.Get("/github/callback", a.socialCallback("github"))
	au.Get("/google", a.socialStart("google"))
	au.Get("/google/callback", a.socialCallback("google"))
	au.Get("/x", a.socialStart("x"))
	au.Get("/x/callback", a.socialCallback("x"))
	au.Get("/microsoft", a.socialStart("microsoft"))
	au.Get("/microsoft/callback", a.socialCallback("microsoft"))
	au.Get("/oidc", a.socialStart("oidc"))
	au.Get("/oidc/callback", a.socialCallback("oidc"))
	au.Post("/totp/enroll", a.requireUser, a.totpEnroll)
	au.Post("/totp/confirm", a.requireUser, a.totpConfirm)
	au.Post("/totp/verify", a.requireUser, a.rateLimit("totp", 10, time.Minute), a.totpVerify)
	au.Post("/totp/disable", a.requireUser, a.requireSudo, a.totpDisable)
	au.Post("/sudo", a.requireUser, a.rateLimit("sudo", 10, time.Minute), a.sudo)

	// Account
	v1.Get("/me", a.requireUser, a.me)
	v1.Patch("/me", a.requireUser, a.updateMe)
	v1.Delete("/me", a.requireUser, a.requireSudo, a.deleteMe)
	v1.Get("/me/sessions", a.requireUser, a.sessions)
	v1.Post("/me/sessions/revoke", a.requireUser, a.revokeSessions)
	v1.Get("/tokens", a.requireUser, a.withOrg, a.listTokens)
	v1.Post("/tokens", a.requireUser, a.withOrg, a.createToken)
	v1.Delete("/tokens/:id", a.requireUser, a.revokeToken)
	v1.Post("/orgs", a.requireUser, a.createOrg)
	v1.Post("/invites/accept", a.requireUser, a.acceptInvite)

	// Organization-scoped
	org := v1.Group("", a.requireUser, a.withOrg)
	org.Get("/org", a.orgInfo)
	org.Patch("/org", requireRole(model.RoleOwner), a.updateOrg)
	org.Get("/usage", a.usage)
	org.Get("/audit", requireRole(model.RoleAdmin), a.audit)
	// The organization's week across its gateways.
	org.Get("/activity", requireRole(model.RoleAdmin), a.orgActivity)

	// Governance: human-in-the-loop approvals & outbound alert webhooks.
	org.Get("/approvals", a.listApprovals)
	org.Post("/approvals/:id/approve", requireRole(model.RoleAdmin), a.decideApproval(model.ApprovalApproved))
	org.Post("/approvals/:id/deny", requireRole(model.RoleAdmin), a.decideApproval(model.ApprovalDenied))
	org.Get("/webhooks", requireRole(model.RoleAdmin), a.listWebhooks)
	org.Post("/webhooks", requireRole(model.RoleAdmin), a.createWebhook)
	org.Patch("/webhooks/:id", requireRole(model.RoleAdmin), a.updateWebhook)
	org.Delete("/webhooks/:id", requireRole(model.RoleAdmin), a.deleteWebhook)
	org.Post("/webhooks/:id/test", requireRole(model.RoleAdmin), a.testWebhook)

	org.Get("/environments", a.listEnvironments)
	org.Post("/environments", requireRole(model.RoleAdmin), a.createEnvironment)
	env := org.Group("/environments/:env", a.withEnv)
	env.Get("", a.getEnvironment)
	env.Patch("", requireRole(model.RoleAdmin), a.updateEnvironment)
	env.Delete("", requireRole(model.RoleOwner), a.deleteEnvironment)
	env.Post("/keys/rotate", a.rotateKey)
	env.Get("/keys", requireRole(model.RoleAdmin), a.listKeys)
	env.Delete("/keys/:key", requireRole(model.RoleAdmin), a.revokeKey)
	env.Get("/stats", a.envStats)
	env.Get("/calls", a.envCalls)
	env.Get("/tools", a.listTools)
	env.Post("/tools", requireRole(model.RoleAdmin), a.addTool)
	env.Patch("/tools/:tool", requireRole(model.RoleAdmin), a.updateTool)
	env.Delete("/tools/:tool", requireRole(model.RoleAdmin), a.removeTool)
	env.Post("/tools/:tool/probe", requireRole(model.RoleAdmin), a.probeTool)
	env.Get("/tools/:tool/tools", a.upstreamTools)
	env.Post("/tools/:tool/oauth/start", requireRole(model.RoleAdmin), a.oauthStart)
	env.Post("/tools/:tool/oauth/revoke", requireRole(model.RoleAdmin), a.oauthRevoke)
	env.Get("/skills", a.envSkills)
	env.Get("/skills/bundle", a.envSkillsBundle)
	env.Post("/skills", requireRole(model.RoleAdmin), a.addEnvSkill)
	env.Patch("/skills/:skill", requireRole(model.RoleAdmin), a.updateEnvSkill)
	env.Delete("/skills/:skill", requireRole(model.RoleAdmin), a.removeEnvSkill)
	env.Get("/secrets", a.listSecrets)
	env.Post("/secrets", requireRole(model.RoleAdmin), a.addSecret)
	env.Put("/secrets/:secret", requireRole(model.RoleAdmin), a.rotateSecret)
	env.Delete("/secrets/:secret", requireRole(model.RoleAdmin), a.deleteSecret)
	// Exorails Connect: machines attached to the environment.
	env.Get("/machines", a.envMachines)
	env.Post("/connect/tokens", requireRole(model.RoleAdmin), a.createEnrollToken)
	env.Get("/connect/tokens/:id", requireRole(model.RoleAdmin), a.enrollTokenStatus)
	env.Post("/machines/:id", requireRole(model.RoleAdmin), a.attachMachine)
	env.Delete("/machines/:id", requireRole(model.RoleAdmin), a.detachMachine)
	// Who may use the gateway when it is not open to the whole
	// organization: its access list (admins).
	env.Get("/members", requireRole(model.RoleAdmin), a.envMembers)
	env.Post("/members", requireRole(model.RoleAdmin), a.addEnvMember)
	env.Delete("/members/:user", requireRole(model.RoleAdmin), a.removeEnvMember)
	// Each person's own accounts for the servers used with them (mail,
	// calendar): listed, connected and disconnected by that person.
	env.Get("/connections", a.requireUse, a.myConnections)
	env.Post("/connections/:tool", a.requireUse, a.rateLimit("connections", 30, time.Hour), a.connectMine)
	env.Delete("/connections/:tool", a.requireUse, a.disconnectMine)
	// Isolated browser per gateway (Pro add-on / Team).
	env.Get("/browser", a.requireUse, a.envBrowserStatus)
	env.Put("/browser", requireRole(model.RoleAdmin), a.updateEnvBrowser)
	env.Post("/browser/open", a.requireUse, a.rateLimit("browser_open", 60, time.Hour), a.openEnvBrowser)
	env.Post("/browser/hibernate", a.requireUse, a.hibernateEnvBrowser)
	env.Post("/browser/reset", a.requireUse, a.resetEnvBrowser)

	org.Get("/org/skills", a.orgSkills)

	// Exorails Connect: the organization's machines.
	org.Get("/machines", a.listMachines)
	org.Patch("/machines/:id", requireRole(model.RoleAdmin), a.updateMachine)
	org.Delete("/machines/:id", requireRole(model.RoleAdmin), a.deleteMachine)
	org.Post("/machines/:id/routes", requireRole(model.RoleAdmin), a.addRoute)
	org.Delete("/machines/:id/routes/:rid", requireRole(model.RoleAdmin), a.deleteRoute)
	org.Get("/machines/:id/events", a.machineEvents)

	// Upstream OAuth callback (browser redirect from the provider).
	v1.Get("/oauth/upstream/callback", a.oauthCallback)
	// Inbound OAuth consent (agents authorizing against an environment).
	v1.Get("/oauth/consent", a.requireUser, a.oauthConsentInfo)
	v1.Post("/oauth/approve", a.requireUser, a.oauthApprove)
	v1.Post("/oauth/deny", a.requireUser, a.oauthDeny)

	// Team
	org.Get("/team", a.team)
	org.Post("/team/invites", requireRole(model.RoleAdmin), a.invite)
	org.Delete("/team/invites/:id", requireRole(model.RoleAdmin), a.cancelInvite)
	org.Patch("/team/members/:user", requireRole(model.RoleAdmin), a.setRole)
	org.Delete("/team/members/:user", requireRole(model.RoleAdmin), a.removeMember)
	org.Put("/team/sso-policy", requireRole(model.RoleOwner), a.setSSOPolicy)
	org.Get("/team/access-review", requireRole(model.RoleAdmin), a.accessReview)

	// Admin
	admin := v1.Group("/admin", a.requireUser, a.requireStaff)
	a.adminRoutes(admin)
	a.browserAdminRoutes(admin)
}

// withEnv loads the environment of the org from the :env param (id or slug)
// and makes sure the caller can see it.
func (a *API) withEnv(c fiber.Ctx) error {
	org := currentOrg(c)
	ref := c.Params("env")
	env, err := a.st.EnvironmentBySlug(ctxOf(c), org.ID, ref)
	if err != nil {
		env, err = a.st.EnvironmentByID(ctxOf(c), ref)
		if err != nil || env.OrgID != org.ID {
			return fail(c, 404, "not_found", "This environment does not exist.")
		}
	}
	c.Locals("env", env)
	return c.Next()
}

func currentEnv(c fiber.Ctx) *model.Environment {
	e, _ := c.Locals("env").(*model.Environment)
	return e
}
