package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// raw sends a request without the dashboard session (agents, downloads).
func raw(t *testing.T, app *fiber.App, method, path string, body any, headers map[string]string) (int, map[string]any, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := app.Test(req, fiber.TestConfig{Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	if res.StatusCode >= 400 {
		t.Logf("%s %s -> %d %s", method, path, res.StatusCode, data)
	}
	return res.StatusCode, out, res.Header
}

func TestConnectControlPlane(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, v, mailer.Log{})
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}
	ctx := context.Background()

	code, out := c.do("POST", "/v1/auth/register", map[string]any{"email": "ops@lindqvist.dev", "name": "Ops", "password": "correct horse"})
	if code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}
	_, out = c.do("GET", "/v1/me", nil)
	c.org = out["orgs"].([]any)[0].(map[string]any)["id"].(string)
	// Free covers two sources; this scenario connects three systems.
	if err := st.SetOrgPlan(ctx, c.org, "team", "active", "month"); err != nil {
		t.Fatal(err)
	}
	code, out = c.do("POST", "/v1/environments", map[string]any{"name": "Private"})
	if code != 201 {
		t.Fatalf("create env: %d %v", code, out)
	}
	env := out["environment"].(map[string]any)
	slug, envID := env["slug"].(string), env["id"].(string)
	base := "/v1/environments/" + slug

	// Nothing attached yet.
	code, out = c.do("GET", base+"/machines", nil)
	if code != 200 || len(out["machines"].([]any)) != 0 {
		t.Fatalf("machines empty: %d %v", code, out)
	}

	// Issue an enrolment token: shown once, with the install commands.
	code, out = c.do("POST", base+"/connect/tokens", nil)
	if code != 201 {
		t.Fatalf("token: %d %v", code, out)
	}
	token := out["token"].(string)
	if !strings.HasPrefix(token, service.EnrollTokenPrefix) || len(token) != 36 {
		t.Fatalf("token shape: %q", token)
	}
	// Both commands work as pasted: the installer and the agent need root.
	if ic := out["installCommand"].(string); !strings.HasPrefix(ic, "curl -fsSL http://localhost:4000/connect/install.sh | sudo sh -s -- --token "+token) {
		t.Fatalf("install command: %s", ic)
	}
	if uc := out["upCommand"].(string); !strings.HasPrefix(uc, "sudo exorails-connect up --token "+token) {
		t.Fatalf("up command: %s", uc)
	}
	if _, ok := out["expiresAt"].(string); !ok {
		t.Fatalf("expiresAt missing: %v", out)
	}

	// The agent enrols anonymously with the token.
	code, out, _ = raw(t, app, "POST", "/v1/connect/enroll", map[string]any{"token": token, "name": "db-host", "os": "linux", "arch": "amd64", "version": "0.1.0"}, nil)
	if code != 201 {
		t.Fatalf("enroll: %d %v", code, out)
	}
	machineID := out["machineId"].(string)
	machineToken := out["machineToken"].(string)
	if !strings.HasPrefix(machineToken, service.MachineTokenPrefix) || len(machineToken) != 36 {
		t.Fatalf("machine token shape: %q", machineToken)
	}
	if out["relayUrl"] != "ws://localhost:4100/connect/agent" || out["apiUrl"] != "http://localhost:4000" {
		t.Fatalf("enroll urls: %v", out)
	}
	// The agent is told where to send the person next: the gateway's page.
	if out["gateway"] != "Private" || out["consoleUrl"] != "http://app.localhost:3000/gateways/"+slug+"/network" {
		t.Fatalf("enroll next step: %v", out)
	}
	// Single use.
	if code, _, _ = raw(t, app, "POST", "/v1/connect/enroll", map[string]any{"token": token, "name": "again"}, nil); code != 401 {
		t.Fatalf("token reuse: %d", code)
	}
	if code, _, _ = raw(t, app, "POST", "/v1/connect/enroll", map[string]any{"token": "exe_" + strings.Repeat("0", 32)}, nil); code != 401 {
		t.Fatalf("unknown token: %d", code)
	}

	// Auto-attached to the environment, offline, every route allowed.
	code, out = c.do("GET", base+"/machines", nil)
	machines := out["machines"].([]any)
	if code != 200 || len(machines) != 1 {
		t.Fatalf("machines: %d %v", code, out)
	}
	m := machines[0].(map[string]any)
	if m["id"] != machineID || m["name"] != "db-host" || m["status"] != "active" || m["online"] != false || m["routeIds"] != nil || m["os"] != "linux" || m["version"] != "0.1.0" {
		t.Fatalf("machine view: %v", m)
	}

	// Routes: private hosts are fine, loopback and bad ports are refused.
	code, out = c.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "Postgres", "host": "10.0.0.5", "port": 5432})
	if code != 201 {
		t.Fatalf("add route: %d %v", code, out)
	}
	route := out["route"].(map[string]any)
	routeID := route["id"].(string)
	if route["name"] != "postgres" || route["target"] != "10.0.0.5:5432" {
		t.Fatalf("route view: %v", route)
	}
	if code, _ = c.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "loop", "host": "127.0.0.1", "port": 5432}); code != 400 {
		t.Fatalf("loopback route: %d", code)
	}
	if code, _ = c.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "meta", "host": "169.254.169.254", "port": 80}); code != 400 {
		t.Fatalf("metadata route: %d", code)
	}
	if code, _ = c.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "badport", "host": "10.0.0.5", "port": 70000}); code != 400 {
		t.Fatalf("bad port: %d", code)
	}
	if code, _ = c.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "postgres", "host": "10.0.0.9", "port": 5432}); code != 400 {
		t.Fatalf("duplicate route name: %d", code)
	}

	// The agent sees its routes with its machine token; nothing else does.
	code, out, _ = raw(t, app, "GET", "/v1/connect/me", nil, map[string]string{"Authorization": "Bearer " + machineToken})
	if code != 200 || len(out["routes"].([]any)) != 1 || out["machine"].(map[string]any)["id"] != machineID {
		t.Fatalf("connect/me: %d %v", code, out)
	}
	if code, _, _ = raw(t, app, "GET", "/v1/connect/me", nil, map[string]string{"Authorization": "Bearer exm_" + strings.Repeat("0", 32)}); code != 401 {
		t.Fatalf("wrong machine token: %d", code)
	}
	if code, _, _ = raw(t, app, "GET", "/v1/connect/me", nil, nil); code != 401 {
		t.Fatalf("no machine token: %d", code)
	}
	if code, _ = c.do("GET", "/v1/connect/me", nil); code != 401 {
		t.Fatalf("session is not a machine: %d", code)
	}

	// Restrict the attachment to the postgres route.
	if code, out = c.do("POST", base+"/machines/"+machineID, map[string]any{"routeIds": []string{routeID}}); code != 200 {
		t.Fatalf("attach restricted: %d %v", code, out)
	}
	_, out = c.do("GET", base+"/machines", nil)
	m = out["machines"].([]any)[0].(map[string]any)
	if ids, _ := m["routeIds"].([]any); len(ids) != 1 || ids[0] != routeID {
		t.Fatalf("routeIds after restrict: %v", m["routeIds"])
	}
	if code, _ = c.do("POST", base+"/machines/"+machineID, map[string]any{"routeIds": []string{"not-a-route"}}); code != 400 {
		t.Fatalf("unknown route id: %d", code)
	}

	// What the relay may open: exact host:port of an allowed route only.
	if r, err := st.AllowedRoute(ctx, machineID, envID, "10.0.0.5:5432"); err != nil || r.ID != routeID || r.Host != "10.0.0.5" || r.Port != 5432 {
		t.Fatalf("allowed route: %v %v", r, err)
	}
	if _, err := st.AllowedRoute(ctx, machineID, envID, "10.0.0.5:5433"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other port allowed: %v", err)
	}
	code, out = c.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "mcp", "host": "10.0.0.7", "port": 8080})
	if code != 201 {
		t.Fatalf("add route 2: %d %v", code, out)
	}
	route2ID := out["route"].(map[string]any)["id"].(string)
	if _, err := st.AllowedRoute(ctx, machineID, envID, "10.0.0.7:8080"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("route outside the restriction allowed: %v", err)
	}
	// Lift the restriction (null = all routes).
	if code, _ = c.do("POST", base+"/machines/"+machineID, map[string]any{"routeIds": nil}); code != 200 {
		t.Fatalf("attach all: %d", code)
	}
	if r, err := st.AllowedRoute(ctx, machineID, envID, "10.0.0.7:8080"); err != nil || r.ID != route2ID {
		t.Fatalf("route after lifting: %v %v", r, err)
	}
	if rm, err := st.MachineByTokenHash(ctx, ids.Hash(machineToken)); err != nil || rm.ID != machineID || rm.OrgID != c.org || rm.Status != "active" {
		t.Fatalf("relay machine lookup: %v %v", rm, err)
	}
	if routes, err := st.MachineRoutes(ctx, machineID); err != nil || len(routes) != 2 {
		t.Fatalf("relay routes: %v %v", routes, err)
	}
	if err := st.TouchMachine(ctx, machineID, "0.2.0"); err != nil {
		t.Fatalf("touch: %v", err)
	}
	if err := st.InsertMachineEvent(ctx, machineID, "connected", map[string]any{"relay": "r1"}); err != nil {
		t.Fatalf("event: %v", err)
	}

	// A connector reached through the machine is kept with status unknown
	// and its static tool list; the view says how it is reached.
	code, out = c.do("POST", base+"/tools", map[string]any{"connector": "postgres", "name": "pg", "secretValue": "postgres://app:secret@10.0.0.5:5432/app", "machineId": machineID, "routeId": routeID})
	if code != 201 {
		t.Fatalf("connector via machine: %d %v", code, out)
	}
	tool := out["tool"].(map[string]any)
	if tool["status"] != "unknown" || tool["machineId"] != machineID || tool["routeId"] != routeID || tool["toolCount"].(float64) == 0 {
		t.Fatalf("connector via machine view: %v", tool)
	}
	via := tool["via"].(map[string]any)
	if via["machineName"] != "db-host" || via["routeName"] != "postgres" || via["target"] != "10.0.0.5:5432" {
		t.Fatalf("via: %v", via)
	}

	// SSH must agree with the route even offline. Nonstandard SSH ports work.
	for _, tc := range []struct {
		name string
		host string
		port int
		want int
	}{
		{"matching", "10.0.0.5", 5432, 201},
		{"wrong-host", "10.0.0.6", 5432, 400},
		{"wrong-port", "10.0.0.5", 22, 400},
	} {
		t.Run("ssh-"+tc.name, func(t *testing.T) {
			code, out := c.do("POST", base+"/tools", map[string]any{
				"connector": "ssh", "name": "ssh-" + tc.name, "secretValue": "test-password",
				"connectorConfig": map[string]any{"host": tc.host, "port": tc.port, "user": "deploy"},
				"machineId":       machineID, "routeId": routeID,
			})
			if code != tc.want {
				t.Fatalf("SSH via route: %d %v", code, out)
			}
			if code == 201 {
				tool := out["tool"].(map[string]any)
				if tool["status"] != "unknown" || tool["routeId"] != routeID || tool["machineId"] != machineID {
					t.Fatalf("offline SSH destination: %v", tool)
				}
				if code, _ := c.do("DELETE", base+"/tools/"+tool["id"].(string), nil); code != 200 {
					t.Fatalf("remove SSH test tool: %d", code)
				}
			} else if !strings.Contains(fmt.Sprint(out), "must match the selected private network destination") {
				t.Fatalf("expected destination mismatch: %v", out)
			}
		})
	}
	// SSH to an address typed for the machine (no declared destination): the
	// route is created with the tool, on a port other than 22.
	{
		code, out := c.do("POST", base+"/tools", map[string]any{
			"connector": "ssh", "name": "ssh-typed", "secretValue": "test-password",
			"connectorConfig": map[string]any{"host": "10.0.0.8", "port": 2222, "user": "deploy"},
			"machineId":       machineID, "routeTarget": "10.0.0.8:2222",
		})
		if code != 201 {
			t.Fatalf("SSH to a typed address: %d %v", code, out)
		}
		tool := out["tool"].(map[string]any)
		if tool["machineId"] != machineID || tool["routeId"] == nil {
			t.Fatalf("SSH to a typed address: %v", tool)
		}
		if code, _ := c.do("DELETE", base+"/tools/"+tool["id"].(string), nil); code != 200 {
			t.Fatalf("remove SSH typed tool: %d", code)
		}
		if code, _ := c.do("DELETE", "/v1/machines/"+machineID+"/routes/"+tool["routeId"].(string), nil); code != 200 {
			t.Fatalf("remove SSH typed route: %d", code)
		}
	}

	// A plain host:port needs no route declared beforehand: the form sends
	// the address and the route is created on the machine, then allowed in
	// the environment even when the attachment was restricted.
	code, out = c.do("POST", base+"/tools", map[string]any{"connector": "redis", "name": "cache", "secretValue": "redis://10.0.0.9:6379", "machineId": machineID, "routeTarget": "10.0.0.9:6379"})
	if code != 201 {
		t.Fatalf("connector via a typed address: %d %v", code, out)
	}
	cacheTool := out["tool"].(map[string]any)
	createdRoute, _ := cacheTool["routeId"].(string)
	if createdRoute == "" || cacheTool["via"].(map[string]any)["target"] != "10.0.0.9:6379" {
		t.Fatalf("route created from the address: %v", cacheTool)
	}
	_, out = c.do("GET", base+"/machines", nil)
	fresh := out["machines"].([]any)[0].(map[string]any)
	found := false
	for _, r := range fresh["routes"].([]any) {
		found = found || r.(map[string]any)["id"] == createdRoute
	}
	if !found {
		t.Fatalf("the address must have become a route of the machine: %v", fresh["routes"])
	}
	if allowed, _ := fresh["routeIds"].([]any); allowed != nil {
		ok := false
		for _, id := range allowed {
			ok = ok || id == createdRoute
		}
		if !ok {
			t.Fatalf("a restricted environment must be widened to the new route: %v", allowed)
		}
	}
	// The same address again reuses that route instead of piling up twins.
	code, out = c.do("POST", base+"/tools", map[string]any{"connector": "redis", "name": "cache2", "secretValue": "redis://10.0.0.9:6379", "machineId": machineID, "routeTarget": "10.0.0.9:6379"})
	if code != 201 {
		t.Fatalf("second tool on the same address: %d %v", code, out)
	}
	again := out["tool"].(map[string]any)
	if again["routeId"] != createdRoute {
		t.Fatalf("route reused: %v vs %s", again["routeId"], createdRoute)
	}
	// A refused add leaves nothing behind: the route it would have created
	// and the widening of a restricted allow-list are both undone. A name
	// already taken is the cheapest refusal to provoke, and it happens after
	// the route is opened.
	if code, _ = c.do("POST", base+"/machines/"+machineID, map[string]any{"routeIds": []string{createdRoute}}); code != 200 {
		t.Fatal("restrict the attachment")
	}
	code, out = c.do("POST", base+"/tools", map[string]any{"connector": "postgres", "name": "pg", "secretValue": "postgres://app:secret@10.0.0.77:5432/app", "machineId": machineID, "routeTarget": "10.0.0.77:5432"})
	if code != 400 {
		t.Fatalf("a duplicate name must be refused: %d %v", code, out)
	}
	_, out = c.do("GET", base+"/machines", nil)
	after := out["machines"].([]any)[0].(map[string]any)
	for _, r := range after["routes"].([]any) {
		if r.(map[string]any)["target"] == "10.0.0.77:5432" {
			t.Fatalf("the refused add left its route behind: %v", after["routes"])
		}
	}
	if allowed, _ := after["routeIds"].([]any); len(allowed) != 1 || allowed[0] != createdRoute {
		t.Fatalf("the refused add left the allow-list widened: %v", after["routeIds"])
	}
	if code, _ = c.do("POST", base+"/machines/"+machineID, map[string]any{"routeIds": nil}); code != 200 {
		t.Fatal("lift the restriction again")
	}

	// A loopback address is refused, as it is in the Machines page.
	if code, out = c.do("POST", base+"/tools", map[string]any{"connector": "redis", "name": "lo", "secretValue": "redis://127.0.0.1:6379", "machineId": machineID, "routeTarget": "127.0.0.1:6379"}); code != 400 {
		t.Fatalf("loopback target: %d %v", code, out)
	}
	// And so is a machine with no address at all.
	if code, out = c.do("POST", base+"/tools", map[string]any{"connector": "redis", "name": "nowhere", "secretValue": "redis://10.0.0.9:6379", "machineId": machineID}); code != 400 {
		t.Fatalf("no route and no address: %d %v", code, out)
	}
	// Both were only here to prove the route handling; the rest of the test
	// expects the machine to end up unused.
	for _, id := range []string{cacheTool["id"].(string), again["id"].(string)} {
		if code, _ = c.do("DELETE", base+"/tools/"+id, nil); code != 200 {
			t.Fatalf("remove the address-created tool: %d", code)
		}
	}

	if !strings.Contains(tool["statusReason"].(string), "db-host") {
		t.Fatalf("status reason: %v", tool["statusReason"])
	}
	toolID := tool["id"].(string)
	// The environment view carries the same details.
	_, out = c.do("GET", base, nil)
	shown := map[string]string{}
	for _, raw := range out["tools"].([]any) {
		t := raw.(map[string]any)
		shown[t["alias"].(string)] = t["via"].(map[string]any)["target"].(string)
	}
	if shown["pg"] != "10.0.0.5:5432" {
		t.Fatalf("env view via: %v", shown)
	}
	// A private remote MCP server is accepted without the SSRF guard.
	code, out = c.do("POST", base+"/tools", map[string]any{"name": "internal", "url": "http://10.0.0.7:8080/mcp", "machineId": machineID, "routeId": route2ID})
	if code != 201 || out["tool"].(map[string]any)["status"] != "unknown" {
		t.Fatalf("remote via machine: %d %v", code, out)
	}
	remoteID := out["tool"].(map[string]any)["id"].(string)
	// Wrong pairs are refused.
	if code, _ = c.do("POST", base+"/tools", map[string]any{"connector": "redis", "name": "r1", "secretValue": "redis://10.0.0.6:6379", "machineId": machineID}); code != 400 {
		t.Fatalf("missing route: %d", code)
	}
	if code, _ = c.do("POST", base+"/tools", map[string]any{"connector": "redis", "name": "r2", "secretValue": "redis://10.0.0.6:6379", "machineId": "00000000-0000-0000-0000-000000000000", "routeId": routeID}); code != 400 {
		t.Fatalf("unknown machine: %d", code)
	}

	// In use: neither detach nor delete.
	if code, _ = c.do("DELETE", base+"/machines/"+machineID, nil); code != 409 {
		t.Fatalf("detach in use: %d", code)
	}
	if code, _ = c.do("DELETE", "/v1/machines/"+machineID, nil); code != 409 {
		t.Fatalf("delete in use: %d", code)
	}

	// Organization view, rename, disable.
	code, out = c.do("GET", "/v1/machines", nil)
	if code != 200 {
		t.Fatalf("list machines: %d", code)
	}
	om := out["machines"].([]any)[0].(map[string]any)
	if envs := om["envs"].([]any); len(envs) != 1 || envs[0].(map[string]any)["slug"] != slug {
		t.Fatalf("org machine envs: %v", om)
	}
	// postgres and mcp were declared by hand, cache came from a tool form.
	if om["version"] != "0.2.0" || om["lastSeenAt"] == nil || len(om["routes"].([]any)) != 3 {
		t.Fatalf("org machine view: %v", om)
	}
	code, out = c.do("PATCH", "/v1/machines/"+machineID, map[string]any{"name": "DB host", "status": "disabled"})
	if code != 200 || out["machine"].(map[string]any)["name"] != "DB host" || out["machine"].(map[string]any)["status"] != "disabled" {
		t.Fatalf("update machine: %d %v", code, out)
	}
	if code, _, _ = raw(t, app, "GET", "/v1/connect/me", nil, map[string]string{"Authorization": "Bearer " + machineToken}); code != 403 {
		t.Fatalf("disabled machine: %d", code)
	}
	if _, err := st.AllowedRoute(ctx, machineID, envID, "10.0.0.5:5432"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("disabled machine still routes: %v", err)
	}
	if code, _ = c.do("PATCH", "/v1/machines/"+machineID, map[string]any{"status": "bogus"}); code != 400 {
		t.Fatalf("bad status: %d", code)
	}
	if code, _ = c.do("PATCH", "/v1/machines/"+machineID, map[string]any{"status": "active"}); code != 200 {
		t.Fatalf("re-enable: %d", code)
	}

	// Events carry the log, newest first.
	code, out = c.do("GET", "/v1/machines/"+machineID+"/events?limit=50", nil)
	if code != 200 {
		t.Fatalf("events: %d", code)
	}
	kinds := map[string]bool{}
	for _, e := range out["events"].([]any) {
		kinds[e.(map[string]any)["kind"].(string)] = true
	}
	for _, k := range []string{"enrolled", "route_added", "attached", "connected", "status"} {
		if !kinds[k] {
			t.Fatalf("missing event %s: %v", k, kinds)
		}
	}

	// Deleting a route in use is allowed (the server loses its route and is
	// refused by the relay); deleting the machine needs the servers gone.
	if code, _ = c.do("DELETE", "/v1/machines/"+machineID+"/routes/"+route2ID, nil); code != 200 {
		t.Fatalf("delete route: %d", code)
	}
	if code, _ = c.do("DELETE", base+"/tools/"+remoteID, nil); code != 200 {
		t.Fatalf("remove remote: %d", code)
	}
	if code, _ = c.do("DELETE", base+"/tools/"+toolID, nil); code != 200 {
		t.Fatalf("remove connector: %d", code)
	}
	if code, _ = c.do("DELETE", base+"/machines/"+machineID, nil); code != 200 {
		t.Fatalf("detach: %d", code)
	}
	if code, out = c.do("GET", base+"/machines", nil); code != 200 || len(out["machines"].([]any)) != 0 {
		t.Fatalf("machines after detach: %d %v", code, out)
	}
	if code, _ = c.do("DELETE", "/v1/machines/"+machineID, nil); code != 200 {
		t.Fatalf("delete machine: %d", code)
	}
	if code, _, _ = raw(t, app, "GET", "/v1/connect/me", nil, map[string]string{"Authorization": "Bearer " + machineToken}); code != 401 {
		t.Fatalf("deleted machine token: %d", code)
	}

	// Staff only.
	if code, _ = c.do("GET", "/v1/admin/machines", nil); code != 404 {
		t.Fatalf("admin machines for a member: %d", code)
	}
}

// The console follows a token it is showing: pending until a machine uses
// it, then used with that machine, or expired; never the token itself, and
// only for the gateway it was made on.
func TestEnrollTokenStatus(t *testing.T) {
	f := newOrgFx(t)
	code, out := f.owner.do("POST", base(f.env)+"/connect/tokens", nil)
	if code != 201 {
		t.Fatalf("token: %d %v", code, out)
	}
	id, token := out["id"].(string), out["token"].(string)
	status := base(f.env) + "/connect/tokens/" + id

	code, out = f.owner.do("GET", status, nil)
	if code != 200 || out["status"] != "pending" || out["machine"] != nil || out["expiresAt"] == nil {
		t.Fatalf("pending: %d %v", code, out)
	}
	if _, has := out["token"]; has {
		t.Fatalf("the status returns the token: %v", out)
	}

	// Not for a member, not from another gateway, not for an unknown id.
	member, _ := f.person("mel@acme.fr", "Mel Member", model.RoleMember)
	if code, _ = member.do("GET", status, nil); code != 403 {
		t.Fatalf("member: %d", code)
	}
	if code, _ = member.do("POST", base(f.env)+"/connect/tokens", nil); code != 403 {
		t.Fatalf("member issues a token: %d", code)
	}
	other := f.newEnv("Other")
	if code, _ = f.owner.do("GET", base(other)+"/connect/tokens/"+id, nil); code != 404 {
		t.Fatalf("other gateway: %d", code)
	}
	if code, _ = f.owner.do("GET", base(f.env)+"/connect/tokens/"+ids.NewString(), nil); code != 404 {
		t.Fatalf("unknown id: %d", code)
	}
	if code, _ = f.owner.do("GET", base(f.env)+"/connect/tokens/not-an-id", nil); code != 404 {
		t.Fatalf("malformed id: %d", code)
	}

	// A second token, issued while the first is pending, lives its own life.
	code, out = f.owner.do("POST", base(f.env)+"/connect/tokens", nil)
	if code != 201 {
		t.Fatalf("second token: %d %v", code, out)
	}
	secondID := out["id"].(string)

	code, out, _ = raw(t, f.app, "POST", "/v1/connect/enroll", map[string]any{"token": token, "name": "bastion", "os": "linux", "arch": "amd64", "version": "1.0"}, nil)
	if code != 201 {
		t.Fatalf("enroll: %d %v", code, out)
	}
	machineID := out["machineId"].(string)
	code, out = f.owner.do("GET", status, nil)
	m, _ := out["machine"].(map[string]any)
	if code != 200 || out["status"] != "used" || m == nil || m["id"] != machineID || m["name"] != "bastion" || m["online"] != false || len(m["routes"].([]any)) != 0 {
		t.Fatalf("used: %d %v", code, out)
	}
	// The machine is on the gateway the token came from.
	_, out = f.owner.do("GET", base(f.env)+"/machines", nil)
	if list := out["machines"].([]any); len(list) != 1 || list[0].(map[string]any)["id"] != machineID {
		t.Fatalf("attached: %v", out)
	}
	if code, out = f.owner.do("GET", base(f.env)+"/connect/tokens/"+secondID, nil); code != 200 || out["status"] != "pending" {
		t.Fatalf("second token after the first enrolled: %d %v", code, out)
	}

	// Once its tunnel is up the same answer says so, and carries its routes.
	if err := f.rdb.Set(f.ctx, service.OnlineKey(machineID), "relay-1", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if code, _ = f.owner.do("POST", "/v1/machines/"+machineID+"/routes", map[string]any{"name": "db", "host": "10.0.0.5", "port": 5432}); code != 201 {
		t.Fatalf("add route: %d", code)
	}
	_, out = f.owner.do("GET", status, nil)
	if m = out["machine"].(map[string]any); m["online"] != true || len(m["routes"].([]any)) != 1 {
		t.Fatalf("online with a route: %v", out)
	}

	// Never used and past its time: expired.
	f.exec(`update enroll_tokens set expires_at = now() - interval '1 minute' where id = $1`, secondID)
	if code, out = f.owner.do("GET", base(f.env)+"/connect/tokens/"+secondID, nil); code != 200 || out["status"] != "expired" || out["machine"] != nil {
		t.Fatalf("expired: %d %v", code, out)
	}

	// A machine deleted since: the token stays used, with nothing to show.
	if code, _ = f.owner.do("DELETE", "/v1/machines/"+machineID, nil); code != 200 {
		t.Fatalf("delete machine: %d", code)
	}
	if code, out = f.owner.do("GET", status, nil); code != 200 || out["status"] != "used" || out["machine"] != nil {
		t.Fatalf("used, machine gone: %d %v", code, out)
	}
}

func TestConnectDownloads(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	cfg := testutil.Config()
	svc := service.New(cfg, st, rdb, testutil.Vault(t), mailer.Log{})
	app := New(cfg, st, rdb, svc, nil)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte("#!/bin/sh\necho exorails\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exorails-connect-linux-amd64.sha256"), []byte("abc  exorails-connect-linux-amd64\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONNECT_DIST_DIR", dir)

	code, _, h := raw(t, app, "GET", "/connect/install.sh", nil, nil)
	if code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/x-shellscript") || h.Get("Cache-Control") == "" {
		t.Fatalf("install.sh: %d %v", code, h)
	}
	if code, _, h = raw(t, app, "GET", "/connect/dist/exorails-connect-linux-amd64.sha256", nil, nil); code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/plain") {
		t.Fatalf("sha256: %d %v", code, h)
	}
	if code, _, _ = raw(t, app, "GET", "/connect/dist/exorails-connect-linux-amd64", nil, nil); code != 404 {
		t.Fatalf("missing build: %d", code)
	}
	if code, _, _ = raw(t, app, "GET", "/connect/dist/..%2Finstall.sh", nil, nil); code != 404 {
		t.Fatalf("traversal: %d", code)
	}
}

func TestMachineMetrics(t *testing.T) {
	f := newOrgFx(t)
	code, out := f.owner.do("POST", base(f.env)+"/connect/tokens", nil)
	if code != 201 {
		t.Fatalf("token: %d %v", code, out)
	}
	tok := out["token"].(string)
	code, out, _ = raw(t, f.app, "POST", "/v1/connect/enroll", map[string]any{
		"token": tok, "name": "build-node-1", "os": "linux", "arch": "amd64", "version": "1.0.0",
	}, nil)
	if code != 201 {
		t.Fatalf("enroll: %d %v", code, out)
	}
	machineID := out["machineId"].(string)
	machineToken := out["machineToken"].(string)

	// Unauthenticated metrics post is rejected.
	if code, _, _ = raw(t, f.app, "POST", "/v1/connect/metrics", map[string]any{"cpuPct": 10}, nil); code != 401 {
		t.Fatalf("expected 401 without machine token, got %d", code)
	}

	// Authenticated post stores sanitized values in Redis and surfaces them in GET /v1/machines.
	code, _, _ = raw(t, f.app, "POST", "/v1/connect/metrics", map[string]any{
		"cpuPct": 142.5, "cpuCores": 20, "load1": 0.42,
		"memPct": 28.4, "memUsedMb": 8500, "memTotalMb": 30720,
		"diskPct": 60.2, "diskUsedGb": 252.3, "diskTotalGb": 449.0,
	}, map[string]string{"Authorization": "Bearer " + machineToken})
	if code != 200 {
		t.Fatalf("post metrics: %d", code)
	}

	code, out = f.owner.do("GET", "/v1/machines", nil)
	if code != 200 {
		t.Fatalf("list machines: %d %v", code, out)
	}
	list := out["machines"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected 1 machine, got %d", len(list))
	}
	m := list[0].(map[string]any)
	if m["id"] != machineID {
		t.Fatalf("unexpected machine id %v", m["id"])
	}
	metrics, ok := m["metrics"].(map[string]any)
	if !ok {
		t.Fatalf("expected metrics object on machine, got %v", m["metrics"])
	}
	if metrics["cpuPct"] != float64(100) || metrics["memPct"] != 28.4 || metrics["diskPct"] != 60.2 || metrics["cpuCores"] != float64(20) {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}
}
