package httpapi

import (
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

// toolList is what a server exposes: its last probe, as the gateway serves
// it.
func toolList(t model.ToolServer) []model.ToolSnapshot {
	return t.Tools()
}

func toolView(t model.ToolServer) fiber.Map {
	tools := toolList(t)
	names := make([]string, 0, len(tools))
	for _, x := range tools {
		names = append(names, x.Name)
	}
	kind := t.Kind
	if kind == "" {
		kind = model.KindRemote
	}
	approvalTools := t.ApprovalTools
	if approvalTools == nil {
		approvalTools = []string{}
	}
	approvalTimeout := t.ApprovalTimeoutSeconds
	if approvalTimeout <= 0 {
		approvalTimeout = 300
	}
	return fiber.Map{
		"id": t.ID, "envId": t.EnvID, "catalogId": t.CatalogID, "alias": t.Alias, "label": t.Label, "url": t.URL, "transport": t.Transport,
		"authMode": t.AuthMode, "headerName": t.HeaderName, "secretId": t.SecretID, "headers": t.ExtraHeaders(), "status": t.Status, "statusReason": t.StatusReason,
		"lastProbeAt": t.LastProbeAt, "toolCount": len(tools), "toolNames": names, "toolFilter": t.Filter(), "timeoutMs": t.TimeoutMs, "createdAt": t.CreatedAt,
		"kind": kind, "connector": t.Connector, "connectorConfig": t.ConnectorOptions(),
		"machineId": t.MachineID, "routeId": t.RouteID, "via": nil, "grantMode": grantModeOf(t),
		"approvalTools": approvalTools, "approvalTimeoutSeconds": approvalTimeout,
	}
}

// grantModeOf reads whose account an OAuth server uses; other servers have
// no accounts to choose and say shared.
func grantModeOf(t model.ToolServer) string {
	if t.Personal() {
		return model.GrantPersonal
	}
	return model.GrantShared
}

func toolViews(list []model.ToolServer) []fiber.Map {
	out := make([]fiber.Map, 0, len(list))
	for _, t := range list {
		out = append(out, toolView(t))
	}
	return out
}

// socialAllowed reports whether the LinkedIn, Meta and X connectors are
// listed and may be added for this request (SOCIAL_CONNECTORS).
func (a *API) socialAllowed(c fiber.Ctx) bool {
	switch a.cfg.SocialConnectors {
	case "on", "true":
		return true
	case "staff":
		u := currentUser(c)
		return u != nil && u.IsStaff
	}
	return false
}

// catalog returns the curated entries, or a search across the whole
// catalogue (curated + MCP Registry) when q is given.
func (a *API) catalog(c fiber.Ctx) error {
	ctx := ctxOf(c)
	q := strings.TrimSpace(c.Query("q"))
	var entries []model.CatalogEntry
	var err error
	limit, offset := atoi(c.Query("limit"), 40), atoi(c.Query("offset"), 0)
	total := 0
	if q != "" {
		entries, err = a.st.CatalogSearchPage(ctx, q, limit, offset)
		if err == nil {
			total, _ = a.st.CountCatalogSearch(ctx, q)
		}
	} else {
		entries, err = a.st.Catalog(ctx, false)
	}
	if err != nil {
		return handle(c, err)
	}
	if !a.socialAllowed(c) {
		kept := entries[:0]
		for _, e := range entries {
			if e.Kind == model.KindConnector && e.Connector != nil && connectors.SocialTypes[*e.Connector] {
				continue
			}
			kept = append(kept, e)
		}
		entries = kept
	}
	a.svc.OAuthReadiness(ctx, entries)
	for i := range entries {
		if entries[i].Kind == model.KindConnector && entries[i].Connector != nil {
			if cn, ok := connectors.Get(*entries[i].Connector); ok {
				spec := cn.Spec()
				spec.Personal = connectors.PersonalByDefault(spec.Type)
				entries[i].ConnectorSpec = spec
			}
		}
	}
	out := fiber.Map{"catalog": entries, "query": q, "egressIps": a.cfg.EgressIPs, "total": total, "offset": offset, "limit": limit}
	if q == "" {
		if stats, err := a.st.CatalogStats(ctx); err == nil {
			out["community"] = stats.RegistryActive
		}
	}
	return ok(c, out)
}

// catalogLogo serves a stored logo. Public and cacheable: logos are shown
// on the marketing catalogue too.
func (a *API) catalogLogo(c fiber.Ctx) error {
	data, ctype, updated, err := a.st.CatalogLogo(ctxOf(c), c.Params("id"))
	if err != nil {
		return c.SendStatus(404)
	}
	etag := `"` + ids.Hash(c.Params("id") + updated.UTC().Format(time.RFC3339Nano))[:16] + `"`
	c.Set("Cache-Control", "public, max-age=86400, stale-while-revalidate=604800")
	c.Set("ETag", etag)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	if c.Get("If-None-Match") == etag {
		return c.SendStatus(304)
	}
	c.Set("Content-Type", ctype)
	return c.Send(data)
}

func (a *API) listTools(c fiber.Ctx) error {
	list, err := a.st.ToolServersByEnv(ctxOf(c), currentEnv(c).ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"tools": a.toolViewsVia(c, list)})
}

type toolInput struct {
	CatalogID   string                 `json:"catalogId"`
	Name        string                 `json:"name"`
	Label       string                 `json:"label"`
	URL         string                 `json:"url"`
	Transport   string                 `json:"transport"`
	Auth        string                 `json:"auth"`
	HeaderName  string                 `json:"headerName"`
	SecretID    string                 `json:"secretId"`
	SecretName  string                 `json:"secretName"`
	SecretValue string                 `json:"secretValue"`
	Headers     []model.HeaderTemplate `json:"headers"`
	TimeoutMs   *int                   `json:"timeoutMs"`
	// The customer's own OAuth app (providers without dynamic registration).
	OAuthClientID     string `json:"oauthClientId"`
	OAuthClientSecret string `json:"oauthClientSecret"`
	OAuthTokenAuth    string `json:"oauthTokenAuth"`
	// Connectors run by the gateway (PostgreSQL, Redis, SSH…).
	Connector       string         `json:"connector"`
	ConnectorConfig map[string]any `json:"connectorConfig"`
	// Exorails Connect: reach the system through a machine's route.
	MachineID   string `json:"machineId"`
	RouteTarget string `json:"routeTarget"`
	RouteID     string `json:"routeId"`
	// Whose account an OAuth server uses: shared or personal.
	GrantMode string `json:"grantMode"`
}

func (a *API) addTool(c fiber.Ctx) error {
	var in toolInput
	if err := parse(c, &in); err != nil {
		return err
	}
	// The social connectors' catalogue ids are their types.
	if (connectors.SocialTypes[in.Connector] || connectors.SocialTypes[in.CatalogID]) && !a.socialAllowed(c) {
		return fail(c, 404, "not_found", "This connector is not available yet.")
	}
	auth := in.Auth
	switch auth {
	case "token":
		auth = model.AuthBearer
	}
	ts, err := a.svc.AddToolServer(ctxOf(c), currentOrg(c), currentEnv(c), service.NewToolInput{
		CatalogID: in.CatalogID, Alias: in.Name, Label: in.Label, URL: in.URL, Transport: in.Transport, AuthMode: auth, HeaderName: in.HeaderName,
		SecretID: in.SecretID, SecretName: in.SecretName, SecretValue: in.SecretValue, Headers: in.Headers, TimeoutMs: in.TimeoutMs,
		OAuthClientID: in.OAuthClientID, OAuthClientSecret: in.OAuthClientSecret, OAuthTokenAuth: in.OAuthTokenAuth,
		Connector: in.Connector, ConnectorConfig: in.ConnectorConfig,
		MachineID: in.MachineID, RouteTarget: in.RouteTarget, RouteID: in.RouteID, GrantMode: in.GrantMode,
	}, currentUser(c).ID, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"tool": a.toolViewVia(c, *ts)})
}

func (a *API) toolOf(c fiber.Ctx) (*model.ToolServer, error) {
	return a.st.ToolServerByID(ctxOf(c), currentEnv(c).ID, c.Params("tool"))
}

func (a *API) updateTool(c fiber.Ctx) error {
	ts, err := a.toolOf(c)
	if err != nil {
		return handle(c, err)
	}
	var in struct {
		Name            *string                 `json:"name"`
		Label           *string                 `json:"label"`
		URL             *string                 `json:"url"`
		Transport       *string                 `json:"transport"`
		Auth            *string                 `json:"auth"`
		HeaderName      *string                 `json:"headerName"`
		SecretID        *string                 `json:"secretId"`
		Headers         *[]model.HeaderTemplate `json:"headers"`
		ToolFilter      *model.ToolFilter       `json:"toolFilter"`
		TimeoutMs       *int                    `json:"timeoutMs"`
		ConnectorConfig        map[string]any `json:"connectorConfig"`
		GrantMode              *string        `json:"grantMode"`
		ApprovalTools          *[]string      `json:"approvalTools"`
		ApprovalTimeoutSeconds *int           `json:"approvalTimeoutSeconds"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	if in.GrantMode != nil {
		updated, err := a.svc.SetGrantMode(ctxOf(c), currentEnv(c), ts, *in.GrantMode, currentUser(c).ID, ip(c))
		if err != nil {
			return handle(c, err)
		}
		ts = updated
		if in.ConnectorConfig == nil && in.Name == nil && in.Label == nil && in.ToolFilter == nil && in.TimeoutMs == nil && in.ApprovalTools == nil && in.ApprovalTimeoutSeconds == nil {
			return ok(c, fiber.Map{"tool": a.toolViewVia(c, *ts)})
		}
	}
	if in.ConnectorConfig != nil && ts.IsConnector() {
		updated, err := a.svc.UpdateConnectorConfig(ctxOf(c), currentEnv(c), ts, in.ConnectorConfig, currentUser(c).ID, ip(c))
		if err != nil {
			return handle(c, err)
		}
		if in.Name == nil && in.Label == nil && in.ToolFilter == nil && in.TimeoutMs == nil && in.ApprovalTools == nil && in.ApprovalTimeoutSeconds == nil {
			return ok(c, fiber.Map{"tool": a.toolViewVia(c, *updated)})
		}
		ts = updated
	}
	p := store.ToolServerPatch{Alias: in.Name, Label: in.Label, URL: in.URL, Transport: in.Transport, AuthMode: in.Auth, HeaderName: in.HeaderName, Headers: in.Headers, ToolFilter: in.ToolFilter, TimeoutMs: in.TimeoutMs, ApprovalTools: in.ApprovalTools, ApprovalTimeoutSeconds: in.ApprovalTimeoutSeconds}
	if in.SecretID != nil {
		if *in.SecretID == "" {
			p.ClearSecret = true
		} else {
			p.SecretID = in.SecretID
		}
	}
	if in.TimeoutMs != nil && *in.TimeoutMs <= 0 {
		p.TimeoutMs, p.ClearTimeout = nil, true
	}
	updated, err := a.svc.UpdateToolServer(ctxOf(c), currentEnv(c), ts, p, currentUser(c).ID, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"tool": a.toolViewVia(c, *updated)})
}

func (a *API) removeTool(c fiber.Ctx) error {
	ts, err := a.toolOf(c)
	if err != nil {
		return handle(c, err)
	}
	if err := a.svc.RemoveToolServer(ctxOf(c), currentEnv(c), ts, currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) probeTool(c fiber.Ctx) error {
	ts, err := a.toolOf(c)
	if err != nil {
		return handle(c, err)
	}
	status, reason, tools := a.svc.ProbeToolServer(ctxOf(c), currentEnv(c), ts)
	a.svc.InvalidateEnv(ctxOf(c), ts.EnvID)
	fresh, _ := a.toolOf(c)
	if fresh == nil {
		fresh = ts
	}
	return ok(c, fiber.Map{"status": status, "reason": reason, "toolCount": len(tools), "tool": a.toolViewVia(c, *fresh)})
}

func (a *API) upstreamTools(c fiber.Ctx) error {
	ts, err := a.toolOf(c)
	if err != nil {
		return handle(c, err)
	}
	tools := toolList(*ts)
	if tools == nil {
		tools = []model.ToolSnapshot{}
	}
	approvalTools := ts.ApprovalTools
	if approvalTools == nil {
		approvalTools = []string{}
	}
	approvalTimeout := ts.ApprovalTimeoutSeconds
	if approvalTimeout <= 0 {
		approvalTimeout = 300
	}
	return ok(c, fiber.Map{"tools": tools, "filter": ts.Filter(), "approvalTools": approvalTools, "approvalTimeoutSeconds": approvalTimeout})
}

func (a *API) oauthStart(c fiber.Ctx) error {
	ts, err := a.toolOf(c)
	if err != nil {
		return handle(c, err)
	}
	// {"anotherAccount": true}: the provider asks which account to use.
	var in struct {
		AnotherAccount bool `json:"anotherAccount"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	// On a personal server this is the admin's own account; either way
	// they come back to the gateway's tools.
	back := "/gateways/" + url.PathEscape(currentEnv(c).Slug) + "/tools"
	authURL, err := a.svc.StartUpstreamOAuthWith(ctxOf(c), currentEnv(c), ts, currentUser(c).ID, back, service.OAuthStart{AnotherAccount: in.AnotherAccount})
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"authorizeUrl": authURL})
}

// oauthRevoke disconnects a server's account (any admin).
func (a *API) oauthRevoke(c fiber.Ctx) error {
	ts, err := a.toolOf(c)
	if err != nil {
		return handle(c, err)
	}
	env := currentEnv(c)
	if err := a.svc.RevokeUpstreamOAuth(ctxOf(c), env, ts); err != nil {
		return handle(c, err)
	}
	a.st.Audit(ctxOf(c), env.OrgID, ptr(currentUser(c).ID), "tool.revoke", "tool_server", ts.ID, map[string]any{"alias": ts.Alias}, ip(c))
	return ok(c, fiber.Map{"ok": true})
}

// oauthCallback receives the provider redirect and sends the person back:
// to the gateway's tools for a shared authorization, to where they started
// for their own.
func (a *API) oauthCallback(c fiber.Ctx) error {
	ctx := ctxOf(c)
	state, code := c.Query("state"), c.Query("code")
	if e := c.Query("error"); e != "" {
		msg := strings.TrimSpace(e + " " + c.Query("error_description"))
		if g, err := a.st.GrantByState(ctx, ids.Hash(state)); err == nil {
			if env, err := a.st.EnvironmentByIDAdmin(ctx, g.EnvID); err == nil {
				return a.appRedirect(c, withParam(a.returnPath(env, g), "oauth_error", msg))
			}
		}
		return a.appRedirect(c, "/gateways?oauth_error="+url.QueryEscape(msg))
	}
	env, ts, grant, err := a.svc.FinishUpstreamOAuth(ctx, state, code)
	if err != nil {
		msg := "Authorization failed."
		if se, ok := service.AsError(err); ok {
			msg = se.Message
		}
		path := "/gateways"
		if env != nil {
			path = a.returnPath(env, grant)
		}
		return a.appRedirect(c, withParam(path, "oauth_error", msg))
	}
	name := ts.Alias
	if grant.UserID != nil && ts.Label != "" {
		name = ts.Label
	}
	return a.appRedirect(c, withParam(a.returnPath(env, grant), "connected", name))
}

// returnPath is where an authorization sends the person back to.
func (a *API) returnPath(env *model.Environment, g *model.OAuthGrant) string {
	if g != nil {
		if p := safeReturn(g.ReturnTo()); p != "" {
			return p
		}
	}
	return "/gateways/" + url.PathEscape(env.Slug) + "/tools"
}
