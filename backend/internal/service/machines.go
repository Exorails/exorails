package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// Exorails Connect control plane: enrolment tokens, machines, routes and
// their attachment to environments. The tunnel itself lives in the relay;
// presence is written there to Redis (OnlineKey) and only read here.

const (
	// EnrollTokenPrefix prefixes one-time enrolment tokens: exe_<32 hex>.
	EnrollTokenPrefix = "exe_"
	// MachineTokenPrefix prefixes long-lived agent tokens: exm_<32 hex>.
	MachineTokenPrefix = "exm_"
	// EnrollTokenTTL is how long an enrolment token can be used.
	EnrollTokenTTL = 15 * time.Minute
	// tokenHexLen is the number of hex characters after the prefix.
	tokenHexLen = 32
)

// OnlineKey is the Redis key the relay sets while a machine's tunnel is up.
func OnlineKey(machineID string) string { return "connect:online:" + machineID }

// MetricsKey is the Redis key holding the latest host CPU/RAM/disk sample.
func MetricsKey(machineID string) string { return "connect:metrics:" + machineID }

// MachineMetricsTTL bounds how long a reported host sample stays visible.
const MachineMetricsTTL = 2 * time.Minute

func newConnectToken(prefix string) string {
	return prefix + hex.EncodeToString(ids.RandomBytes(tokenHexLen/2))
}

// IssueEnrollToken creates a one-time token an agent uses to join the
// organization; when env is given the machine is attached to it on arrival.
// It returns the token's row, whose id lets the console follow it, and the
// token itself, shown once.
func (s *Service) IssueEnrollToken(ctx context.Context, org *model.Org, env *model.Environment, actor, ip string) (*model.EnrollToken, string, error) {
	token := newConnectToken(EnrollTokenPrefix)
	var envID *string
	if env != nil {
		envID = &env.ID
	}
	exp := time.Now().Add(EnrollTokenTTL)
	row, err := s.Store.CreateEnrollToken(ctx, store.NewEnrollToken{OrgID: org.ID, EnvID: envID, TokenHash: ids.Hash(token), ExpiresAt: exp, CreatedBy: &actor})
	if err != nil {
		return nil, "", err
	}
	s.Store.Audit(ctx, org.ID, &actor, "machine.token", "environment", deref(envID), map[string]any{"expiresAt": exp}, ip)
	return row, token, nil
}

// EnrollInput is what the agent sends on first start.
type EnrollInput struct {
	Token   string
	Name    string
	OS      string
	Arch    string
	Version string
	// Replaces is the machine token this agent held before re-enrolling.
	// When it names a machine of the same organization that no environment
	// uses any more, that machine is removed instead of being left behind
	// as an offline duplicate. A machine still attached is never touched.
	Replaces string
}

// Enroll registers a machine from an enrolment token and returns it with
// its machine token, shown once and stored hashed.
func (s *Service) Enroll(ctx context.Context, in EnrollInput, ip string) (*model.Machine, string, error) {
	tok := strings.TrimSpace(in.Token)
	if !strings.HasPrefix(tok, EnrollTokenPrefix) || len(tok) != len(EnrollTokenPrefix)+tokenHexLen {
		return nil, "", Fail(401, "bad_token", "The enrolment token is not valid.")
	}
	name := cleanMachineName(in.Name)
	if name == "" {
		name = "machine-" + hex.EncodeToString(ids.RandomBytes(2))
	}
	machineToken := newConnectToken(MachineTokenPrefix)
	var m *model.Machine
	var et *model.EnrollToken
	var replaced string
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		t, err := tx.ConsumeEnrollToken(ctx, ids.Hash(tok))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return Fail(401, "bad_token", "This enrolment token is expired or was already used. Generate a new one in the dashboard.")
			}
			return err
		}
		et = t
		created, err := tx.CreateMachine(ctx, store.NewMachine{
			OrgID: t.OrgID, Name: name, OS: cleanShort(in.OS, 32), Arch: cleanShort(in.Arch, 32), Version: cleanShort(in.Version, 64),
			TokenHash: ids.Hash(machineToken), CreatedBy: t.CreatedBy,
		})
		if err != nil {
			return err
		}
		m = created
		if err := tx.MarkEnrollTokenUsed(ctx, t.ID, m.ID); err != nil {
			return err
		}
		if t.EnvID != nil {
			if err := tx.AttachMachineEnv(ctx, m.ID, *t.EnvID, nil); err != nil {
				return err
			}
		}
		if err := tx.InsertMachineEvent(ctx, m.ID, "enrolled", map[string]any{"os": m.OS, "arch": m.Arch, "version": m.Version, "ip": ip}); err != nil {
			return err
		}
		replaced = retireReplaced(ctx, tx, m.OrgID, in.Replaces)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	s.Store.Audit(ctx, m.OrgID, et.CreatedBy, "machine.enroll", "machine", m.ID, map[string]any{"name": m.Name, "os": m.OS, "arch": m.Arch, "env": deref(et.EnvID), "replaced": replaced}, ip)
	if et.EnvID != nil {
		s.InvalidateEnv(ctx, *et.EnvID)
	}
	return m, machineToken, nil
}

// retireReplaced removes the machine an agent held before re-enrolling, so
// re-running the installer does not leave an offline twin in the dashboard.
// It is deliberately narrow: the token must name a machine of the same
// organization that no environment uses, and any failure is silent — the
// new enrollment matters more than the cleanup. It returns the id removed.
func retireReplaced(ctx context.Context, tx *store.Store, orgID, previousToken string) string {
	previousToken = strings.TrimSpace(previousToken)
	if !strings.HasPrefix(previousToken, MachineTokenPrefix) {
		return ""
	}
	old, err := tx.MachineByHash(ctx, ids.Hash(previousToken))
	if err != nil || old.OrgID != orgID {
		return ""
	}
	if envs, err := tx.EnvsByMachine(ctx, old.ID); err != nil || len(envs) > 0 {
		return "" // still attached: leave it alone
	}
	// A tool server pointing at this machine would be repointed at the
	// public internet by the delete (machine_id is set null), which is the
	// very thing DeleteMachine refuses. A soft-deleted environment still
	// holds its servers, so the attachment check above is not enough.
	if n, err := tx.CountToolServersByMachine(ctx, old.ID, nil); err != nil || n > 0 {
		return ""
	}
	if err := tx.DeleteMachine(ctx, orgID, old.ID); err != nil {
		return ""
	}
	return old.ID
}

// MachineByToken resolves an agent token; disabled machines are refused.
func (s *Service) MachineByToken(ctx context.Context, token string) (*model.Machine, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, MachineTokenPrefix) || len(token) != len(MachineTokenPrefix)+tokenHexLen {
		return nil, Fail(401, "unauthenticated", "A machine token is required.")
	}
	m, err := s.Store.MachineByHash(ctx, ids.Hash(token))
	if err != nil {
		return nil, Fail(401, "unauthenticated", "Unknown machine token.")
	}
	if m.Status == model.MachineStatusDisabled {
		return nil, Fail(403, "machine_disabled", "This machine is disabled.")
	}
	return m, nil
}

// MachinesOnline reports, from the relay's presence keys, which machines
// currently hold a tunnel.
func (s *Service) MachinesOnline(ctx context.Context, machineIDs []string) map[string]bool {
	out := make(map[string]bool, len(machineIDs))
	if s.Redis == nil || len(machineIDs) == 0 {
		return out
	}
	keys := make([]string, len(machineIDs))
	for i, id := range machineIDs {
		keys[i] = OnlineKey(id)
	}
	vals, err := s.Redis.MGet(ctx, keys...).Result()
	if err != nil {
		return out
	}
	for i, v := range vals {
		out[machineIDs[i]] = v != nil
	}
	return out
}

func clampMetricPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}

func nonNegFloat(v float64, scale float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return math.Round(v*scale) / scale
}

// SetMachineMetrics stores a sanitized CPU/RAM/disk sample in Redis for the
// machine while its Connect agent is running.
func (s *Service) SetMachineMetrics(ctx context.Context, machineID string, m model.MachineMetrics) error {
	if s.Redis == nil || machineID == "" {
		return nil
	}
	clean := model.MachineMetrics{
		CPUPct:      clampMetricPct(m.CPUPct),
		CPUCores:    max(0, min(m.CPUCores, 4096)),
		Load1:       nonNegFloat(m.Load1, 100),
		MemPct:      clampMetricPct(m.MemPct),
		MemUsedMB:   max(int64(0), m.MemUsedMB),
		MemTotalMB:  max(int64(0), m.MemTotalMB),
		DiskPct:     clampMetricPct(m.DiskPct),
		DiskUsedGB:  nonNegFloat(m.DiskUsedGB, 10),
		DiskTotalGB: nonNegFloat(m.DiskTotalGB, 10),
		SampledAt:   time.Now().UTC(),
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	return s.Redis.Set(ctx, MetricsKey(machineID), b, MachineMetricsTTL).Err()
}

// MachinesMetrics fetches the latest live CPU/RAM/disk sample per machine from Redis.
func (s *Service) MachinesMetrics(ctx context.Context, machineIDs []string) map[string]*model.MachineMetrics {
	out := make(map[string]*model.MachineMetrics, len(machineIDs))
	if s.Redis == nil || len(machineIDs) == 0 {
		return out
	}
	keys := make([]string, len(machineIDs))
	for i, id := range machineIDs {
		keys[i] = MetricsKey(id)
	}
	vals, err := s.Redis.MGet(ctx, keys...).Result()
	if err != nil {
		return out
	}
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok || raw == "" {
			continue
		}
		var m model.MachineMetrics
		if json.Unmarshal([]byte(raw), &m) == nil {
			cp := m
			out[machineIDs[i]] = &cp
		}
	}
	return out
}

// UpdateMachine renames and/or enables/disables a machine.
func (s *Service) UpdateMachine(ctx context.Context, org *model.Org, id string, name, status *string, actor, ip string) (*model.Machine, error) {
	m, err := s.Store.MachineByID(ctx, org.ID, id)
	if err != nil {
		return nil, Fail(404, "not_found", "This machine does not exist.")
	}
	if name != nil {
		n := cleanMachineName(*name)
		if n == "" {
			return nil, FieldError("name", "Give the machine a name (up to 64 characters).")
		}
		name = &n
	}
	if status != nil {
		switch *status {
		case model.MachineStatusActive, model.MachineStatusDisabled:
		default:
			return nil, FieldError("status", "Status must be active or disabled.")
		}
	}
	if err := s.Store.UpdateMachine(ctx, org.ID, id, name, status); err != nil {
		return nil, err
	}
	if status != nil && *status != m.Status {
		_ = s.Store.InsertMachineEvent(ctx, id, "status", map[string]any{"status": *status})
		s.invalidateMachineEnvs(ctx, id)
	}
	s.Store.Audit(ctx, org.ID, &actor, "machine.update", "machine", id, map[string]any{"name": name, "status": status}, ip)
	return s.Store.MachineByID(ctx, org.ID, id)
}

// DeleteMachine removes a machine; servers still reached through it must
// be removed first so nothing silently falls back to the public internet.
func (s *Service) DeleteMachine(ctx context.Context, org *model.Org, id, actor, ip string) error {
	m, err := s.Store.MachineByID(ctx, org.ID, id)
	if err != nil {
		return Fail(404, "not_found", "This machine does not exist.")
	}
	if n, _ := s.Store.CountToolServersByMachine(ctx, id, nil); n > 0 {
		return Fail(409, "machine_in_use", fmt.Sprintf("%d server(s) reach their system through this machine. Remove them first.", n))
	}
	s.invalidateMachineEnvs(ctx, id)
	if err := s.Store.DeleteMachine(ctx, org.ID, id); err != nil {
		return err
	}
	s.Store.Audit(ctx, org.ID, &actor, "machine.delete", "machine", id, map[string]any{"name": m.Name}, ip)
	return nil
}

var (
	routeNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	hostnameRe  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// ValidateRouteHost accepts a hostname or an IP that an agent may open.
// Private ranges are the point of a tunnel; loopback, link-local and cloud
// metadata addresses are refused (the agent refuses them as well).
func ValidateRouteHost(host string) (string, error) {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "" {
		return "", errors.New("host is required")
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return "", errors.New("loopback, link-local and multicast addresses cannot be routed; use the host's network address")
		}
		if ip.Equal(net.ParseIP("fd00:ec2::254")) {
			return "", errors.New("cloud metadata addresses cannot be routed")
		}
		return ip.String(), nil
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "metadata" || h == "metadata.google.internal" {
		return "", errors.New("localhost and metadata hosts cannot be routed")
	}
	if len(h) > 253 || !hostnameRe.MatchString(h) {
		return "", errors.New("host must be a hostname or an IP address")
	}
	return h, nil
}

// AddRoute declares a host:port the machine may open for the gateway.
func (s *Service) AddRoute(ctx context.Context, org *model.Org, machineID, name, host string, port int, actor, ip string) (*model.MachineRoute, error) {
	if _, err := s.Store.MachineByID(ctx, org.ID, machineID); err != nil {
		return nil, Fail(404, "not_found", "This machine does not exist.")
	}
	n := strings.Trim(ids.Slugify(strings.ToLower(strings.TrimSpace(name))), "-")
	if len(n) > 32 {
		n = n[:32]
	}
	if !routeNameRe.MatchString(n) {
		return nil, FieldError("name", "Name the route with letters, digits and dashes, like postgres.")
	}
	h, err := ValidateRouteHost(host)
	if err != nil {
		return nil, FieldError("host", capitalize(err.Error())+".")
	}
	if port < 1 || port > 65535 {
		return nil, FieldError("port", "Port must be between 1 and 65535.")
	}
	r, err := s.Store.AddRoute(ctx, machineID, n, h, port)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, FieldError("name", "A route named "+n+" already exists on this machine.")
		}
		return nil, err
	}
	_ = s.Store.InsertMachineEvent(ctx, machineID, "route_added", map[string]any{"name": n, "target": r.Target()})
	s.Store.Audit(ctx, org.ID, &actor, "machine.route_add", "machine", machineID, map[string]any{"name": n, "target": r.Target()}, ip)
	s.invalidateMachineEnvs(ctx, machineID)
	return r, nil
}

// DeleteRoute removes a route; servers using it are refused until removed.
func (s *Service) DeleteRoute(ctx context.Context, org *model.Org, machineID, routeID, actor, ip string) error {
	if _, err := s.Store.MachineByID(ctx, org.ID, machineID); err != nil {
		return Fail(404, "not_found", "This machine does not exist.")
	}
	r, err := s.Store.RouteByID(ctx, machineID, routeID)
	if err != nil {
		return Fail(404, "not_found", "This route does not exist.")
	}
	if err := s.Store.DeleteRoute(ctx, machineID, routeID); err != nil {
		return err
	}
	_ = s.Store.InsertMachineEvent(ctx, machineID, "route_removed", map[string]any{"name": r.Name, "target": r.Target()})
	s.Store.Audit(ctx, org.ID, &actor, "machine.route_remove", "machine", machineID, map[string]any{"name": r.Name}, ip)
	s.invalidateMachineEnvs(ctx, machineID)
	return nil
}

// AttachMachine makes a machine reachable from an environment, optionally
// restricted to some of its routes (nil = all).
func (s *Service) AttachMachine(ctx context.Context, org *model.Org, env *model.Environment, machineID string, routeIDs *[]string, actor, ip string) error {
	m, err := s.Store.MachineByID(ctx, org.ID, machineID)
	if err != nil {
		return Fail(404, "not_found", "This machine does not exist.")
	}
	if routeIDs != nil {
		routes, err := s.Store.RoutesByMachine(ctx, m.ID)
		if err != nil {
			return err
		}
		known := make(map[string]bool, len(routes))
		for _, r := range routes {
			known[r.ID] = true
		}
		clean := make([]string, 0, len(*routeIDs))
		for _, id := range *routeIDs {
			if !known[id] {
				return FieldError("routeIds", "Route "+id+" is not on this machine.")
			}
			if !slices.Contains(clean, id) {
				clean = append(clean, id)
			}
		}
		routeIDs = &clean
	}
	if err := s.Store.AttachMachineEnv(ctx, m.ID, env.ID, routeIDs); err != nil {
		return err
	}
	meta := map[string]any{"env": env.Slug}
	if routeIDs != nil {
		meta["routes"] = len(*routeIDs)
	}
	_ = s.Store.InsertMachineEvent(ctx, m.ID, "attached", meta)
	s.Store.Audit(ctx, org.ID, &actor, "machine.attach", "machine", m.ID, map[string]any{"env": env.ID, "routeIds": routeIDs}, ip)
	s.InvalidateEnv(ctx, env.ID)
	return nil
}

// DetachMachine removes the attachment; servers of the environment still
// reached through the machine must be removed first.
func (s *Service) DetachMachine(ctx context.Context, org *model.Org, env *model.Environment, machineID, actor, ip string) error {
	m, err := s.Store.MachineByID(ctx, org.ID, machineID)
	if err != nil {
		return Fail(404, "not_found", "This machine does not exist.")
	}
	if n, _ := s.Store.CountToolServersByMachine(ctx, m.ID, &env.ID); n > 0 {
		return Fail(409, "machine_in_use", fmt.Sprintf("%d server(s) of this environment reach their system through this machine. Remove them first.", n))
	}
	if err := s.Store.DetachMachineEnv(ctx, m.ID, env.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Fail(404, "not_found", "This machine is not attached to the environment.")
		}
		return err
	}
	_ = s.Store.InsertMachineEvent(ctx, m.ID, "detached", map[string]any{"env": env.Slug})
	s.Store.Audit(ctx, org.ID, &actor, "machine.detach", "machine", m.ID, map[string]any{"env": env.ID}, ip)
	s.InvalidateEnv(ctx, env.ID)
	return nil
}

// resolveVia checks that a tool server may be reached through machineID /
// routeID from the environment and returns the pair.
func (s *Service) resolveVia(ctx context.Context, org *model.Org, env *model.Environment, machineID, routeID, routeTarget, suggestedName string) (*model.Machine, *model.MachineRoute, *RouteGrant, error) {
	m, err := s.Store.MachineByID(ctx, org.ID, machineID)
	if err != nil {
		return nil, nil, nil, FieldError("machineId", "Unknown machine.")
	}
	if m.Status == model.MachineStatusDisabled {
		return nil, nil, nil, FieldError("machineId", "This machine is disabled.")
	}
	me, err := s.Store.MachineEnv(ctx, m.ID, env.ID)
	if err != nil {
		return nil, nil, nil, FieldError("machineId", "This machine is not attached to the environment.")
	}
	if strings.TrimSpace(routeID) == "" {
		// No route chosen: the address typed in the form becomes one, so a
		// private target can be added without a detour through Machines.
		if strings.TrimSpace(routeTarget) == "" {
			return nil, nil, nil, FieldError("routeTarget", "Give the address of the server on that machine, as host:port.")
		}
		r, grant, err := s.routeForTarget(ctx, org, m, me, routeTarget, suggestedName)
		if err != nil {
			return nil, nil, nil, err
		}
		return m, r, grant, nil
	}
	r, err := s.Store.RouteByID(ctx, m.ID, routeID)
	if err != nil {
		return nil, nil, nil, FieldError("routeId", "Unknown route.")
	}
	if me.RouteIDs != nil && !slices.Contains(me.RouteIDs, r.ID) {
		return nil, nil, nil, FieldError("routeId", "This route is not allowed in the environment.")
	}
	return m, r, nil, nil
}

// RouteGrant records what adding a tool through a machine changed on the
// customer's network, so a refused add can put it back. A route created for
// a server that never joined is clutter; an environment's route allow-list
// silently widened for a server that never joined is a hole.
type RouteGrant struct {
	MachineID    string
	RouteID      string
	CreatedRoute bool
	WidenedEnv   string   // environment whose allow-list gained the route
	PreviousIDs  []string // what that allow-list held before
}

// UndoRouteGrant reverses what resolveVia opened. Failures are silent: the
// caller is already handling a refusal and this is cleanup.
func (s *Service) UndoRouteGrant(ctx context.Context, g *RouteGrant) {
	if g == nil {
		return
	}
	if g.WidenedEnv != "" {
		prev := append([]string{}, g.PreviousIDs...)
		_ = s.Store.AttachMachineEnv(ctx, g.MachineID, g.WidenedEnv, &prev)
	}
	if g.CreatedRoute {
		_ = s.Store.DeleteRoute(ctx, g.MachineID, g.RouteID)
		_ = s.Store.InsertMachineEvent(ctx, g.MachineID, "route_removed", map[string]any{"reason": "the server it was created for was refused"})
	}
	s.invalidateMachineEnvs(ctx, g.MachineID)
}

// routeForTarget turns a host:port into a route of the machine: an existing
// one when it already points there, a new one otherwise. A restricted
// attachment is widened to include it, since the person is choosing it from
// that very environment's form.
func (s *Service) routeForTarget(ctx context.Context, org *model.Org, m *model.Machine, me *model.MachineEnv, target, suggestedName string) (*model.MachineRoute, *RouteGrant, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(target))
	if err != nil {
		return nil, nil, FieldError("routeTarget", "Write the address as host:port, like 10.0.1.12:5432.")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, nil, FieldError("routeTarget", "Port must be between 1 and 65535.")
	}
	h, err := ValidateRouteHost(host)
	if err != nil {
		return nil, nil, FieldError("routeTarget", capitalize(err.Error())+".")
	}
	existing, err := s.Store.RoutesByMachine(ctx, m.ID)
	if err != nil {
		return nil, nil, err
	}
	grant := &RouteGrant{MachineID: m.ID}
	var route *model.MachineRoute
	for i := range existing {
		if strings.EqualFold(existing[i].Host, h) && existing[i].Port == port {
			route = &existing[i]
			break
		}
	}
	if route == nil {
		name := uniqueRouteName(suggestedName, h, existing)
		route, err = s.Store.AddRoute(ctx, m.ID, name, h, port)
		if err != nil {
			return nil, nil, err
		}
		grant.CreatedRoute = true
		_ = s.Store.InsertMachineEvent(ctx, m.ID, "route_added", map[string]any{"name": name, "target": route.Target(), "env": me.EnvID})
		s.Store.Audit(ctx, org.ID, nil, "machine.route_add", "machine", m.ID, map[string]any{"name": name, "target": route.Target()}, "")
	}
	// A route the environment may not use would be refused by the relay.
	if me.RouteIDs != nil && !slices.Contains(me.RouteIDs, route.ID) {
		allowed := append(append([]string{}, me.RouteIDs...), route.ID)
		if err := s.Store.AttachMachineEnv(ctx, m.ID, me.EnvID, &allowed); err != nil {
			return nil, nil, err
		}
		grant.WidenedEnv, grant.PreviousIDs = me.EnvID, append([]string{}, me.RouteIDs...)
	}
	grant.RouteID = route.ID
	s.invalidateMachineEnvs(ctx, m.ID)
	return route, grant, nil
}

// uniqueRouteName keeps route names readable and unique per machine.
func uniqueRouteName(suggested, host string, existing []model.MachineRoute) string {
	base := strings.Trim(ids.Slugify(strings.ToLower(strings.TrimSpace(suggested))), "-")
	if !routeNameRe.MatchString(base) {
		base = strings.Trim(ids.Slugify(strings.ToLower(host)), "-")
	}
	if !routeNameRe.MatchString(base) {
		base = "route"
	}
	if len(base) > 28 {
		base = base[:28]
	}
	taken := map[string]bool{}
	for _, r := range existing {
		taken[r.Name] = true
	}
	name := base
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// invalidateMachineEnvs drops the gateway caches of every environment the
// machine is attached to (route or status changes take effect at once).
func (s *Service) invalidateMachineEnvs(ctx context.Context, machineID string) {
	attachments, err := s.Store.MachineEnvsByMachine(ctx, machineID)
	if err != nil {
		return
	}
	for _, a := range attachments {
		s.InvalidateEnv(ctx, a.EnvID)
	}
}

func cleanMachineName(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return strings.TrimSpace(out)
}

func cleanShort(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max]
	}
	return s
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
