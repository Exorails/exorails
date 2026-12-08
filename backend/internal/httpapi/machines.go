package httpapi

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

// Exorails Connect control plane: machines running the agent, their routes,
// their attachment to environments, enrolment, and the public downloads.

const lMachine = "machine"

// defaultDistDir is where the api image ships the agent binaries and the
// install script (built by the Dockerfile).
const defaultDistDir = "/app/dist"

var distFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func routeView(r model.MachineRoute) fiber.Map {
	return fiber.Map{"id": r.ID, "name": r.Name, "host": r.Host, "port": r.Port, "target": r.Target()}
}

func routeViews(list []model.MachineRoute) []fiber.Map {
	out := make([]fiber.Map, 0, len(list))
	for _, r := range list {
		out = append(out, routeView(r))
	}
	return out
}

// machineView renders a machine; routeIDs nil means every route is allowed
// (env-scoped views) and is rendered as null.
func machineView(m model.Machine, online bool, metrics *model.MachineMetrics, routes []model.MachineRoute, routeIDs []string) fiber.Map {
	return fiber.Map{
		"id": m.ID, "name": m.Name, "os": m.OS, "arch": m.Arch, "version": m.Version, "status": m.Status,
		"online": online, "lastSeenAt": m.LastSeenAt, "createdAt": m.CreatedAt, "routes": routeViews(routes), "routeIds": routeIDs,
		// What the agent reported of its machine: offered as destinations.
		"hostname": m.Hostname, "addresses": nonNilStrings(m.Addresses),
		"metrics": metrics,
	}
}

func machineIDs[T any](list []T, id func(T) string) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		out = append(out, id(m))
	}
	return out
}

// ---- Environment-scoped ----

// envMachines lists the machines attached to the environment.
func (a *API) envMachines(c fiber.Ctx) error {
	ctx := ctxOf(c)
	list, err := a.st.MachinesByEnv(ctx, currentEnv(c).ID)
	if err != nil {
		return handle(c, err)
	}
	idsList := machineIDs(list, func(m store.EnvMachine) string { return m.ID })
	online := a.svc.MachinesOnline(ctx, idsList)
	metrics := a.svc.MachinesMetrics(ctx, idsList)
	out := make([]fiber.Map, 0, len(list))
	for _, m := range list {
		routes, _ := a.st.RoutesByMachine(ctx, m.ID)
		out = append(out, machineView(m.Machine, online[m.ID], metrics[m.ID], routes, m.RouteIDs))
	}
	return ok(c, fiber.Map{"machines": out})
}

// createEnrollToken issues a one-time token that enrols a machine into the
// organization and attaches it to this environment.
func (a *API) createEnrollToken(c fiber.Ctx) error {
	row, token, err := a.svc.IssueEnrollToken(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c).ID, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"id": row.ID, "token": token, "expiresAt": row.ExpiresAt, "installCommand": a.installCommand(token), "upCommand": a.upCommand(token)})
}

// enrollTokenStatus tells the console what became of a token it is showing:
// pending, expired, or used, with the machine it enrolled. Never the token.
func (a *API) enrollTokenStatus(c fiber.Ctx) error {
	ctx := ctxOf(c)
	t, err := a.st.EnrollTokenByID(ctx, currentOrg(c).ID, currentEnv(c).ID, c.Params("id"))
	if err != nil {
		return fail(c, 404, "not_found", "This enrolment token does not exist.")
	}
	out := fiber.Map{"status": "pending", "expiresAt": t.ExpiresAt, "machine": nil}
	switch {
	case t.UsedAt != nil:
		out["status"] = "used"
		// A machine deleted since leaves the token used, with nothing to show.
		if t.UsedBy != nil {
			if m, err := a.st.MachineByID(ctx, t.OrgID, *t.UsedBy); err == nil {
				routes, _ := a.st.RoutesByMachine(ctx, m.ID)
				online := a.svc.MachinesOnline(ctx, []string{m.ID})
				metrics := a.svc.MachinesMetrics(ctx, []string{m.ID})
				out["machine"] = machineView(*m, online[m.ID], metrics[m.ID], routes, nil)
			}
		}
	case !t.ExpiresAt.After(time.Now()):
		out["status"] = "expired"
	}
	return ok(c, out)
}

// The installer writes to /usr/local/bin and /etc and starts a service, and
// the agent stores its credential in /etc: both commands need root.
func (a *API) installCommand(token string) string {
	return "curl -fsSL " + a.cfg.PublicAPIURL + "/connect/install.sh | sudo sh -s -- --token " + token + a.apiFlag()
}

func (a *API) upCommand(token string) string {
	return "sudo exorails-connect up --token " + token + a.apiFlag()
}

// apiFlag points the agent at a non-production API (dev, staging).
func (a *API) apiFlag() string {
	if a.cfg.PublicAPIURL == "https://api.exorails.net" {
		return ""
	}
	return " --api " + a.cfg.PublicAPIURL
}

// relayURL is where agents open their tunnel: the MCP host, /connect path.
func (a *API) relayURL() string {
	u := a.cfg.PublicMCPURL
	switch {
	case strings.HasPrefix(u, "https://"):
		u = "wss://" + strings.TrimPrefix(u, "https://")
	case strings.HasPrefix(u, "http://"):
		u = "ws://" + strings.TrimPrefix(u, "http://")
	}
	return strings.TrimRight(u, "/") + "/connect/agent"
}

func (a *API) attachMachine(c fiber.Ctx) error {
	var in struct {
		RouteIDs *[]string `json:"routeIds"`
	}
	if len(c.Body()) > 0 {
		if err := parse(c, &in); err != nil {
			return err
		}
	}
	if err := a.svc.AttachMachine(ctxOf(c), currentOrg(c), currentEnv(c), c.Params("id"), in.RouteIDs, currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) detachMachine(c fiber.Ctx) error {
	if err := a.svc.DetachMachine(ctxOf(c), currentOrg(c), currentEnv(c), c.Params("id"), currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

// ---- Organization-scoped ----

func (a *API) listMachines(c fiber.Ctx) error {
	ctx := ctxOf(c)
	list, err := a.st.MachinesByOrg(ctx, currentOrg(c).ID)
	if err != nil {
		return handle(c, err)
	}
	idsList := machineIDs(list, func(m model.Machine) string { return m.ID })
	online := a.svc.MachinesOnline(ctx, idsList)
	metrics := a.svc.MachinesMetrics(ctx, idsList)
	out := make([]fiber.Map, 0, len(list))
	for _, m := range list {
		routes, _ := a.st.RoutesByMachine(ctx, m.ID)
		v := machineView(m, online[m.ID], metrics[m.ID], routes, nil)
		envs, _ := a.st.EnvsByMachine(ctx, m.ID)
		refs := make([]fiber.Map, 0, len(envs))
		for _, e := range envs {
			refs = append(refs, fiber.Map{"id": e.ID, "slug": e.Slug, "name": e.Name})
		}
		v["envs"] = refs
		out = append(out, v)
	}
	return ok(c, fiber.Map{"machines": out})
}

func (a *API) updateMachine(c fiber.Ctx) error {
	var in struct {
		Name   *string `json:"name"`
		Status *string `json:"status"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	ctx := ctxOf(c)
	m, err := a.svc.UpdateMachine(ctx, currentOrg(c), c.Params("id"), in.Name, in.Status, currentUser(c).ID, ip(c))
	if err != nil {
		return handle(c, err)
	}
	routes, _ := a.st.RoutesByMachine(ctx, m.ID)
	online := a.svc.MachinesOnline(ctx, []string{m.ID})
	metrics := a.svc.MachinesMetrics(ctx, []string{m.ID})
	return ok(c, fiber.Map{"machine": machineView(*m, online[m.ID], metrics[m.ID], routes, nil)})
}

func (a *API) deleteMachine(c fiber.Ctx) error {
	if err := a.svc.DeleteMachine(ctxOf(c), currentOrg(c), c.Params("id"), currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) addRoute(c fiber.Ctx) error {
	var in struct {
		Name string `json:"name"`
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	r, err := a.svc.AddRoute(ctxOf(c), currentOrg(c), c.Params("id"), in.Name, in.Host, in.Port, currentUser(c).ID, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"route": routeView(*r)})
}

func (a *API) deleteRoute(c fiber.Ctx) error {
	if err := a.svc.DeleteRoute(ctxOf(c), currentOrg(c), c.Params("id"), c.Params("rid"), currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) machineEvents(c fiber.Ctx) error {
	ctx := ctxOf(c)
	if _, err := a.st.MachineByID(ctx, currentOrg(c).ID, c.Params("id")); err != nil {
		return fail(c, 404, "not_found", "This machine does not exist.")
	}
	events, err := a.st.MachineEvents(ctx, c.Params("id"), atoi(c.Query("limit"), 50))
	if err != nil {
		return handle(c, err)
	}
	out := make([]fiber.Map, 0, len(events))
	for _, e := range events {
		out = append(out, fiber.Map{"id": e.ID, "ts": e.TS, "kind": e.Kind, "meta": e.Meta})
	}
	return ok(c, fiber.Map{"events": out})
}

// ---- Agent-facing ----

// connectEnroll turns a one-time enrolment token into a machine token.
func (a *API) connectEnroll(c fiber.Ctx) error {
	var in struct {
		Token   string `json:"token"`
		Name    string `json:"name"`
		OS      string `json:"os"`
		Arch    string `json:"arch"`
		Version string `json:"version"`
		// The machine token this agent held before re-enrolling, so its
		// former registration can be retired instead of lingering offline.
		Replaces string `json:"replaces"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	m, token, err := a.svc.Enroll(ctxOf(c), service.EnrollInput{Token: in.Token, Name: in.Name, OS: in.OS, Arch: in.Arch, Version: in.Version, Replaces: in.Replaces}, ip(c))
	if err != nil {
		return handle(c, err)
	}
	out := fiber.Map{"machineId": m.ID, "name": m.Name, "machineToken": token, "relayUrl": a.relayURL(), "apiUrl": a.cfg.PublicAPIURL}
	// Where the person goes next: the page of the gateway the token was made
	// on, which the agent prints when it is done.
	if envs, err := a.st.EnvsByMachine(ctxOf(c), m.ID); err == nil && len(envs) == 1 {
		out["gateway"] = envs[0].Name
		out["consoleUrl"] = a.cfg.PublicAppURL + "/gateways/" + envs[0].Slug + "/network"
	}
	return c.Status(201).JSON(out)
}

// requireMachine authenticates an agent by its machine token.
func (a *API) requireMachine(c fiber.Ctx) error {
	h := c.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return fail(c, 401, "unauthenticated", "A machine token is required.")
	}
	m, err := a.svc.MachineByToken(ctxOf(c), strings.TrimPrefix(h, "Bearer "))
	if err != nil {
		return handle(c, err)
	}
	c.Locals(lMachine, m)
	return c.Next()
}

func currentMachine(c fiber.Ctx) *model.Machine {
	m, _ := c.Locals(lMachine).(*model.Machine)
	return m
}

// connectMe tells the agent who it is and which routes it may open.
func (a *API) connectMe(c fiber.Ctx) error {
	m := currentMachine(c)
	routes, err := a.st.RoutesByMachine(ctxOf(c), m.ID)
	if err != nil {
		return handle(c, err)
	}
	// envCount lets the agent tell "detached from every environment" from
	// "in use": re-running the installer re-enrolls in the first case only.
	envs, err := a.st.EnvsByMachine(ctxOf(c), m.ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"machine": fiber.Map{"id": m.ID, "name": m.Name, "status": m.Status}, "routes": routeViews(routes), "envCount": len(envs)})
}

// connectMetrics receives periodic CPU, RAM and disk readings from the Connect agent.
func (a *API) connectMetrics(c fiber.Ctx) error {
	var in model.MachineMetrics
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.svc.SetMachineMetrics(ctxOf(c), currentMachine(c).ID, in); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

// ---- Public downloads ----

func distDir() string {
	if d := os.Getenv("CONNECT_DIST_DIR"); d != "" {
		return d
	}
	return defaultDistDir
}

// connectInstall serves the installer script.
func (a *API) connectInstall(c fiber.Ctx) error { return serveDist(c, "install.sh") }

// connectDist serves an agent build (or its checksum) by basename.
func (a *API) connectDist(c fiber.Ctx) error { return serveDist(c, c.Params("file")) }

func serveDist(c fiber.Ctx, name string) error {
	if !distFileRe.MatchString(name) || strings.Contains(name, "..") {
		return c.SendStatus(404)
	}
	path := filepath.Join(distDir(), name)
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return c.SendStatus(404)
	}
	f, err := os.Open(path)
	if err != nil {
		return c.SendStatus(404)
	}
	data, err := io.ReadAll(io.LimitReader(f, 64<<20))
	f.Close()
	if err != nil {
		return c.SendStatus(500)
	}
	ctype := "application/octet-stream"
	switch {
	case strings.HasSuffix(name, ".sh"):
		ctype = "text/x-shellscript; charset=utf-8"
	case strings.HasSuffix(name, ".sha256"), strings.HasSuffix(name, ".service"), strings.HasSuffix(name, ".txt"):
		ctype = "text/plain; charset=utf-8"
	}
	c.Set("Content-Type", ctype)
	c.Set("Cache-Control", "public, max-age=300")
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(data)
}

// ---- Admin ----

func (a *API) adminMachines(c fiber.Ctx) error {
	ctx := ctxOf(c)
	list, err := a.st.AdminMachines(ctx, atoi(c.Query("limit"), 200))
	if err != nil {
		return handle(c, err)
	}
	idsList := machineIDs(list, func(m store.AdminMachine) string { return m.ID })
	online := a.svc.MachinesOnline(ctx, idsList)
	metrics := a.svc.MachinesMetrics(ctx, idsList)
	out := make([]fiber.Map, 0, len(list))
	for _, m := range list {
		routes, _ := a.st.RoutesByMachine(ctx, m.ID)
		v := machineView(m.Machine, online[m.ID], metrics[m.ID], routes, nil)
		v["orgId"], v["orgName"] = m.OrgID, m.OrgName
		out = append(out, v)
	}
	return ok(c, fiber.Map{"machines": out})
}

// ---- Tool views ----

// decorateVia adds "via" (machine and route names) to the views of servers
// reached through a machine; one lookup per distinct machine/route pair.
func (a *API) decorateVia(ctx context.Context, views []fiber.Map, list []model.ToolServer) []fiber.Map {
	cache := map[string]fiber.Map{}
	for i, t := range list {
		if !t.IsViaMachine() {
			continue
		}
		key := *t.MachineID + "/" + strDeref(t.RouteID)
		via, seen := cache[key]
		if !seen {
			if m, err := a.st.MachineByIDAny(ctx, *t.MachineID); err == nil {
				via = fiber.Map{"machineId": m.ID, "machineName": m.Name, "routeName": nil, "target": nil}
				if t.RouteID != nil {
					if r, err := a.st.RouteByID(ctx, m.ID, *t.RouteID); err == nil {
						via["routeName"], via["target"] = r.Name, r.Target()
					}
				}
			}
			cache[key] = via
		}
		if via != nil {
			views[i]["via"] = via
		}
	}
	return views
}

// toolViewVia renders one server with its machine details.
func (a *API) toolViewVia(c fiber.Ctx, t model.ToolServer) fiber.Map {
	return a.toolViewsVia(c, []model.ToolServer{t})[0]
}

// toolViewsVia renders servers with their machine details and, for a
// personal server, how many people connected their account and where the
// caller stands.
func (a *API) toolViewsVia(c fiber.Ctx, list []model.ToolServer) []fiber.Map {
	ctx := ctxOf(c)
	views := a.decorateVia(ctx, toolViews(list), list)
	var counts map[string]int
	var mine map[string][]model.OAuthGrant
	for i, t := range list {
		if !t.Personal() {
			continue
		}
		if counts == nil {
			counts, _ = a.st.ActivePersonalGrants(ctx, t.EnvID)
			mine = a.grantsOf(ctx, currentUser(c).ID)
		}
		views[i]["people"] = counts[t.ID]
		views[i]["mine"] = accountView(t, mine[t.ID])
	}
	return views
}

func strDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
