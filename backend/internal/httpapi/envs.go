package httpapi

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

func (a *API) listEnvironments(c fiber.Ctx) error {
	org := currentOrg(c)
	user := currentUser(c)
	ctx := ctxOf(c)
	rows, err := a.st.EnvironmentSummaries(ctx, org.ID)
	if err != nil {
		return handle(c, err)
	}
	usable := a.usableEnvs(c)
	out := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		m := fiber.Map{
			"id": r.ID, "name": r.Name, "slug": r.Slug, "createdAt": r.CreatedAt, "suspendedAt": r.SuspendedAt, "suspendedReason": r.SuspendedReason,
			"toolsCount": r.ToolsCount, "secretsCount": r.SecretsCount, "calls30d": r.Calls30d, "lastCallAt": r.LastCallAt,
			"openToAll": r.OpenToAll, "membersCount": r.MembersCount,
			// Who may use it (envView's peopleCount).
			"peopleCount": r.PeopleCount,
		}
		// A key is minted only for someone who may use the gateway: a URL is
		// access, and listing gateways must not hand it out.
		if usable(&r.Environment) {
			key, _, _ := a.svc.KeyFor(ctx, &r.Environment, user)
			prefix := ""
			if key != nil {
				prefix = key.TokenPrefix
			}
			m["urlMasked"], m["tokenPrefix"] = a.svc.EnvURLMasked(&r.Environment, prefix), prefix
		}
		out = append(out, m)
	}
	limits, _ := a.svc.Limits(ctx, org)
	return ok(c, fiber.Map{"environments": out, "limits": limits})
}

func (a *API) createEnvironment(c fiber.Ctx) error {
	var in struct{ Name, Slug string }
	if err := parse(c, &in); err != nil {
		return err
	}
	env, token, err := a.svc.CreateEnvironment(ctxOf(c), currentOrg(c), currentUser(c), in.Name, in.Slug, ip(c))
	if err != nil {
		return handle(c, err)
	}
	// The address follows the environment's policy; the token is returned
	// once either way, for the Authorization header or for the URL.
	return c.Status(201).JSON(fiber.Map{"environment": env, "url": a.svc.EnvURLFor(env, token), "token": token})
}

func (a *API) envView(c fiber.Ctx, env *model.Environment) (fiber.Map, error) {
	ctx := ctxOf(c)
	// The caller's own URL, minted on first view, only when they may use
	// the gateway; someone who may not gets the page without a key.
	var key *model.EnvironmentKey
	freshToken := ""
	if a.mayUse(c, env) {
		var err error
		if key, freshToken, err = a.svc.KeyFor(ctx, env, currentUser(c)); err != nil {
			return nil, err
		}
	}
	tools, err := a.st.ToolServersByEnv(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	secrets, err := a.st.SecretsByEnv(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	counts, _ := a.st.CallCountsSince(ctx, env.ID, "", time.Now().Add(-30*24*time.Hour))
	members := 0
	if env.OpenToAll {
		members, _ = a.st.CountMembers(ctx, env.OrgID)
	} else if rows, err := a.st.EnvMembers(ctx, env.ID); err == nil {
		members = len(rows)
	}
	// peopleCount is who may use the gateway, owners and admins included
	// (the rule the gateway applies); membersCount stays the list's badge.
	people, _ := a.st.CountEnvAudience(ctx, env.OrgID, env.ID)
	v := fiber.Map{
		"environment": env, "keyExpiresAt": nil,
		"tools": a.toolViewsVia(c, tools), "secrets": secretViews(secrets, nil), "calls30d": counts, "membersCount": members, "peopleCount": people,
	}
	if key != nil {
		v["tokenPrefix"], v["urlMasked"], v["keyExpiresAt"] = key.TokenPrefix, a.svc.EnvURLMasked(env, key.TokenPrefix), key.ExpiresAt
	}
	if freshToken != "" {
		v["url"] = a.svc.EnvURLFor(env, freshToken)
		v["token"] = freshToken
	}
	return v, nil
}

func (a *API) getEnvironment(c fiber.Ctx) error {
	v, err := a.envView(c, currentEnv(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, v)
}

func (a *API) updateEnvironment(c fiber.Ctx) error {
	env := currentEnv(c)
	in := store.EnvSettings{Name: env.Name, ToolPrefixMode: env.ToolPrefixMode, CallTimeoutMs: env.CallTimeoutMs, LogArguments: env.LogArguments,
		AuthPolicy: env.AuthPolicy, AllowedCIDRs: env.AllowedCIDRs, KeyTTLDays: env.KeyTTLDays}
	var body struct {
		Name            *string   `json:"name"`
		ToolPrefixMode  *string   `json:"toolPrefixMode"`
		CallTimeoutMs   *int      `json:"callTimeoutMs"`
		LogArguments    *bool     `json:"logArguments"`
		AuthPolicy      *string   `json:"authPolicy"`
		AllowedCIDRs    *[]string `json:"allowedCidrs"`
		KeyTTLDays      *int      `json:"keyTtlDays"`
		ConnectorGuides *bool     `json:"connectorGuides"`
		// Everyone in the organization, or its admins and the access list.
		OpenToAll  *bool           `json:"openToAll"`
		DLPEnabled *bool           `json:"dlpEnabled"`
		DLPConfig  json.RawMessage `json:"dlpConfig"`
	}
	if err := parse(c, &body); err != nil {
		return err
	}
	in.OpenToAll = body.OpenToAll
	in.DLPEnabled = body.DLPEnabled
	if len(body.DLPConfig) > 0 && string(body.DLPConfig) != "null" {
		in.DLPConfig = body.DLPConfig
	}
	if body.AuthPolicy != nil {
		in.AuthPolicy = *body.AuthPolicy
	}
	if body.AllowedCIDRs != nil {
		in.AllowedCIDRs = *body.AllowedCIDRs
	}
	in.ConnectorGuides = body.ConnectorGuides
	if body.KeyTTLDays != nil {
		in.KeyTTLDays = *body.KeyTTLDays
	}
	if body.Name != nil {
		in.Name = *body.Name
	}
	if body.ToolPrefixMode != nil {
		in.ToolPrefixMode = *body.ToolPrefixMode
	}
	if body.CallTimeoutMs != nil {
		in.CallTimeoutMs = *body.CallTimeoutMs
	}
	if body.LogArguments != nil {
		in.LogArguments = *body.LogArguments
	}
	if err := a.svc.UpdateEnvironment(ctxOf(c), env, in, currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	if body.OpenToAll != nil && !*body.OpenToAll {
		// Reserved to its list: whoever is not on it loses access at once,
		// developer URLs and OAuth clients included, and the accounts they
		// connected for it go. Idempotent: a retry after a failure finishes
		// the job, and saving a closed gateway again sweeps what is left.
		if _, err := a.svc.CloseAccess(ctxOf(c), env); err != nil {
			return handle(c, err)
		}
	}
	fresh, err := a.st.EnvironmentByID(ctxOf(c), env.ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"environment": fresh})
}

func (a *API) deleteEnvironment(c fiber.Ctx) error {
	if err := a.svc.DeleteEnvironment(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) rotateKey(c fiber.Ctx) error {
	env := currentEnv(c)
	if !a.mayUse(c, env) {
		return noAccess(c)
	}
	token, err := a.svc.RotateKey(ctxOf(c), env, currentUser(c), ip(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"url": a.svc.EnvURLFor(env, token), "token": token})
}

func (a *API) listKeys(c fiber.Ctx) error {
	keys, err := a.st.EnvKeys(ctxOf(c), currentEnv(c).ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"keys": keys})
}

func (a *API) revokeKey(c fiber.Ctx) error {
	env := currentEnv(c)
	keys, err := a.st.EnvKeys(ctxOf(c), env.ID)
	if err != nil {
		return handle(c, err)
	}
	for _, k := range keys {
		if k.ID == c.Params("key") {
			if err := a.st.RevokeEnvKey(ctxOf(c), k.ID); err != nil {
				return handle(c, err)
			}
			a.svc.InvalidateToken(ctxOf(c), k.TokenHash)
			a.st.Audit(ctxOf(c), env.OrgID, ptr(currentUser(c).ID), "env.revoke_key", "environment_key", k.ID, nil, ip(c))
			return ok(c, fiber.Map{"ok": true})
		}
	}
	return fail(c, 404, "not_found", "Key not found.")
}

// envStats and envCalls are the gateway's activity: which keys called
// which tools, how it went and the error texts. They are for the people
// who may use it.
func (a *API) envStats(c fiber.Ctx) error {
	env := currentEnv(c)
	if !a.mayUse(c, env) {
		return noAccess(c)
	}
	ctx := ctxOf(c)
	days := atoi(c.Query("days"), 30)
	daily, err := a.st.EnvDailyStats(ctx, env.ID, days)
	if err != nil {
		return handle(c, err)
	}
	counts, _ := a.st.CallCountsSince(ctx, env.ID, "", time.Now().Add(-24*time.Hour))
	top, _ := a.st.TopTools(ctx, env.ID, "", time.Now().Add(-time.Duration(days)*24*time.Hour), 10)
	return ok(c, fiber.Map{"daily": daily, "last24h": counts, "topTools": top})
}

func (a *API) envCalls(c fiber.Ctx) error {
	env := currentEnv(c)
	if !a.mayUse(c, env) {
		return noAccess(c)
	}
	f := store.CallFilter{EnvID: env.ID, Tool: c.Query("tool"), Status: c.Query("status"), Agent: c.Query("agent"), Limit: atoi(c.Query("limit"), 50)}
	if cur := c.Query("cursor"); cur != "" {
		// cursor = "<rfc3339nano>|<id>"
		for i := 0; i < len(cur); i++ {
			if cur[i] == '|' {
				f.CursorTS = parseTime(cur[:i])
				f.CursorID = atoi64(cur[i+1:])
				break
			}
		}
	}
	if since := parseTime(c.Query("since")); since != nil {
		f.Since = since
	}
	rows, err := a.st.Calls(ctxOf(c), f)
	if err != nil {
		return handle(c, err)
	}
	next := ""
	if len(rows) == f.Limit && len(rows) > 0 {
		last := rows[len(rows)-1]
		next = last.TS.UTC().Format(time.RFC3339Nano) + "|" + itoa64(last.ID)
	}
	tools, _ := a.st.ToolServersByEnv(ctxOf(c), env.ID)
	names := []string{}
	for _, t := range tools {
		names = append(names, t.Alias)
	}
	return ok(c, fiber.Map{"calls": rows, "nextCursor": next, "toolAliases": names})
}

func ptr(s string) *string { return &s }

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
