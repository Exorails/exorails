package store

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// ---- Exorails Connect: machines, routes, attachments, enrolment ----

const machineCols = `id, org_id, name, os, arch, version, status, last_seen_at, created_by, created_at, updated_at, hostname, addresses`
const routeCols = `id, machine_id, name, host, port, created_at`
const enrollCols = `id, org_id, env_id, token_hash, expires_at, used_at, used_by, created_by, created_at`

// Events kept per machine; older ones are pruned on insert.
const machineEventsKeep = 2000

// NewMachine is the input for registering an agent.
type NewMachine struct {
	OrgID     string
	Name      string
	OS        string
	Arch      string
	Version   string
	TokenHash string
	CreatedBy *string
}

func (s *Store) CreateMachine(ctx context.Context, in NewMachine) (*model.Machine, error) {
	return one[model.Machine](ctx, s.db, `insert into machines (id, org_id, name, os, arch, version, token_hash, status, created_by)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9) returning `+machineCols,
		ids.NewString(), in.OrgID, in.Name, in.OS, in.Arch, in.Version, in.TokenHash, model.MachineStatusActive, in.CreatedBy)
}

// MachineByID loads a machine of the organization.
func (s *Store) MachineByID(ctx context.Context, orgID, id string) (*model.Machine, error) {
	return one[model.Machine](ctx, s.db, `select `+machineCols+` from machines where id = $1 and org_id = $2`, id, orgID)
}

// MachineByIDAny loads a machine regardless of its organization (views, admin).
func (s *Store) MachineByIDAny(ctx context.Context, id string) (*model.Machine, error) {
	return one[model.Machine](ctx, s.db, `select `+machineCols+` from machines where id = $1`, id)
}

// MachineByHash loads a machine from the SHA-256 of its token.
func (s *Store) MachineByHash(ctx context.Context, hash string) (*model.Machine, error) {
	return one[model.Machine](ctx, s.db, `select `+machineCols+` from machines where token_hash = $1`, hash)
}

func (s *Store) MachinesByOrg(ctx context.Context, orgID string) ([]model.Machine, error) {
	return many[model.Machine](ctx, s.db, `select `+machineCols+` from machines where org_id = $1 order by name, created_at limit 500`, orgID)
}

// UpdateMachine renames and/or changes the status of a machine (nil = keep).
func (s *Store) UpdateMachine(ctx context.Context, orgID, id string, name, status *string) error {
	return execOne(ctx, s.db, `update machines set name = coalesce($3, name), status = coalesce($4, status), updated_at = now() where id = $1 and org_id = $2`, id, orgID, name, status)
}

func (s *Store) DeleteMachine(ctx context.Context, orgID, id string) error {
	return execOne(ctx, s.db, `delete from machines where id = $1 and org_id = $2`, id, orgID)
}

// ---- Routes ----

func (s *Store) AddRoute(ctx context.Context, machineID, name, host string, port int) (*model.MachineRoute, error) {
	return one[model.MachineRoute](ctx, s.db, `insert into machine_routes (id, machine_id, name, host, port) values ($1,$2,$3,$4,$5) returning `+routeCols,
		ids.NewString(), machineID, name, host, port)
}

func (s *Store) RouteByID(ctx context.Context, machineID, id string) (*model.MachineRoute, error) {
	return one[model.MachineRoute](ctx, s.db, `select `+routeCols+` from machine_routes where id = $1 and machine_id = $2`, id, machineID)
}

func (s *Store) DeleteRoute(ctx context.Context, machineID, id string) error {
	return execOne(ctx, s.db, `delete from machine_routes where id = $1 and machine_id = $2`, id, machineID)
}

func (s *Store) RoutesByMachine(ctx context.Context, machineID string) ([]model.MachineRoute, error) {
	return many[model.MachineRoute](ctx, s.db, `select `+routeCols+` from machine_routes where machine_id = $1 order by name limit 200`, machineID)
}

// ---- Attachments ----

// AttachMachineEnv attaches (or re-attaches) a machine to an environment.
// routeIDs nil means every route of the machine; an empty list means none.
func (s *Store) AttachMachineEnv(ctx context.Context, machineID, envID string, routeIDs *[]string) error {
	var allowed any
	if routeIDs != nil {
		list := *routeIDs
		if list == nil {
			list = []string{}
		}
		allowed = list
	}
	_, err := exec(ctx, s.db, `insert into machine_envs (machine_id, env_id, route_ids) values ($1, $2, $3::text[])
		on conflict (machine_id, env_id) do update set route_ids = excluded.route_ids`, machineID, envID, allowed)
	return err
}

func (s *Store) DetachMachineEnv(ctx context.Context, machineID, envID string) error {
	return execOne(ctx, s.db, `delete from machine_envs where machine_id = $1 and env_id = $2`, machineID, envID)
}

// MachineEnv returns the attachment of a machine to an environment.
func (s *Store) MachineEnv(ctx context.Context, machineID, envID string) (*model.MachineEnv, error) {
	return one[model.MachineEnv](ctx, s.db, `select machine_id, env_id, route_ids, created_at from machine_envs where machine_id = $1 and env_id = $2`, machineID, envID)
}

// MachineEnvsByMachine lists the attachments of a machine.
func (s *Store) MachineEnvsByMachine(ctx context.Context, machineID string) ([]model.MachineEnv, error) {
	return many[model.MachineEnv](ctx, s.db, `select machine_id, env_id, route_ids, created_at from machine_envs where machine_id = $1 order by created_at`, machineID)
}

// EnvMachine is a machine attached to an environment with its route restriction.
type EnvMachine struct {
	model.Machine
	RouteIDs []string `db:"route_ids"`
}

// MachinesByEnv lists the machines attached to an environment.
func (s *Store) MachinesByEnv(ctx context.Context, envID string) ([]EnvMachine, error) {
	return many[EnvMachine](ctx, s.db, `select m.`+colsWithPrefix(machineCols, "m.")+`, me.route_ids
		from machine_envs me join machines m on m.id = me.machine_id
		where me.env_id = $1 order by m.name, m.created_at limit 200`, envID)
}

// EnvsByMachine lists the live environments a machine is attached to.
func (s *Store) EnvsByMachine(ctx context.Context, machineID string) ([]model.Environment, error) {
	return many[model.Environment](ctx, s.db, `select e.`+colsWithPrefix(envCols, "e.")+`
		from machine_envs me join environments e on e.id = me.env_id
		where me.machine_id = $1 and e.deleted_at is null order by e.name limit 200`, machineID)
}

// CountToolServersByMachine counts the servers reached through a machine,
// in one environment or (envID nil) anywhere.
func (s *Store) CountToolServersByMachine(ctx context.Context, machineID string, envID *string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from tool_servers where machine_id = $1 and ($2::uuid is null or env_id = $2::uuid)`, machineID, envID).Scan(&n)
	return n, wrap(err)
}

// ---- Events ----

// InsertMachineEvent appends to the machine's log and keeps it bounded.
func (s *Store) InsertMachineEvent(ctx context.Context, machineID, kind string, meta map[string]any) error {
	b := []byte("{}")
	if meta != nil {
		if enc, err := json.Marshal(meta); err == nil {
			b = enc
		}
	}
	if _, err := exec(ctx, s.db, `insert into machine_events (machine_id, kind, meta) values ($1, $2, $3)`, machineID, kind, b); err != nil {
		return err
	}
	_, err := exec(ctx, s.db, `delete from machine_events where machine_id = $1 and id <= coalesce((select id from machine_events where machine_id = $1 order by id desc offset $2 limit 1), 0)`, machineID, machineEventsKeep)
	return err
}

func (s *Store) MachineEvents(ctx context.Context, machineID string, limit int) ([]model.MachineEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	return many[model.MachineEvent](ctx, s.db, `select id, machine_id, ts, kind, meta from machine_events where machine_id = $1 order by id desc limit $2`, machineID, limit)
}

// ---- Enrolment tokens ----

// NewEnrollToken is the input for issuing a one-time enrolment token.
type NewEnrollToken struct {
	OrgID     string
	EnvID     *string
	TokenHash string
	ExpiresAt time.Time
	CreatedBy *string
}

func (s *Store) CreateEnrollToken(ctx context.Context, in NewEnrollToken) (*model.EnrollToken, error) {
	// Opportunistic cleanup: tokens are short-lived and single-use.
	_, _ = exec(ctx, s.db, `delete from enroll_tokens where expires_at < now() - interval '1 day'`)
	return one[model.EnrollToken](ctx, s.db, `insert into enroll_tokens (id, org_id, env_id, token_hash, expires_at, created_by)
		values ($1,$2,$3,$4,$5,$6) returning `+enrollCols, ids.NewString(), in.OrgID, in.EnvID, in.TokenHash, in.ExpiresAt, in.CreatedBy)
}

// EnrollTokenByID loads a token issued for an environment, so the console
// can tell whether a machine used it yet.
func (s *Store) EnrollTokenByID(ctx context.Context, orgID, envID, id string) (*model.EnrollToken, error) {
	return one[model.EnrollToken](ctx, s.db, `select `+enrollCols+` from enroll_tokens where id = $1 and org_id = $2 and env_id = $3`, id, orgID, envID)
}

// ConsumeEnrollToken burns an unexpired, unused token; the first caller wins.
func (s *Store) ConsumeEnrollToken(ctx context.Context, hash string) (*model.EnrollToken, error) {
	return one[model.EnrollToken](ctx, s.db, `update enroll_tokens set used_at = now() where token_hash = $1 and used_at is null and expires_at > now() returning `+enrollCols, hash)
}

// MarkEnrollTokenUsed records which machine a consumed token produced.
func (s *Store) MarkEnrollTokenUsed(ctx context.Context, id, machineID string) error {
	return execOne(ctx, s.db, `update enroll_tokens set used_by = $2 where id = $1`, id, machineID)
}

// ---- Admin ----

// AdminMachine is a machine with its organization name.
type AdminMachine struct {
	model.Machine
	OrgName string `db:"org_name"`
}

func (s *Store) AdminMachines(ctx context.Context, limit int) ([]AdminMachine, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return many[AdminMachine](ctx, s.db, `select m.`+colsWithPrefix(machineCols, "m.")+`, o.name as org_name
		from machines m join orgs o on o.id = m.org_id
		order by m.last_seen_at desc nulls last, m.created_at desc limit $1`, limit)
}

// ---- Relay contract ----
//
// The relay (package connect) declares an interface with these exact
// signatures over its own Machine/Route types, which have the same field
// sets so a pointer conversion adapts them.

// RelayMachine mirrors connect.Machine.
type RelayMachine struct {
	ID, OrgID, Name, Status, Version string
}

// RelayRoute mirrors connect.Route.
type RelayRoute struct {
	ID, MachineID, Name, Host string
	Port                      int
}

// MachineByTokenHash resolves an agent token (hashed) to its machine.
func (s *Store) MachineByTokenHash(ctx context.Context, hash string) (*RelayMachine, error) {
	var m RelayMachine
	err := s.db.QueryRow(ctx, `select id, org_id, name, status, version from machines where token_hash = $1`, hash).Scan(&m.ID, &m.OrgID, &m.Name, &m.Status, &m.Version)
	if err != nil {
		return nil, wrap(err)
	}
	return &m, nil
}

// MachineRoutes lists every route of a machine (what the agent may open).
func (s *Store) MachineRoutes(ctx context.Context, machineID string) ([]RelayRoute, error) {
	rows, err := s.db.Query(ctx, `select id, machine_id, name, host, port from machine_routes where machine_id = $1 order by name limit 200`, machineID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := []RelayRoute{}
	for rows.Next() {
		var r RelayRoute
		if err := rows.Scan(&r.ID, &r.MachineID, &r.Name, &r.Host, &r.Port); err != nil {
			return nil, wrap(err)
		}
		out = append(out, r)
	}
	return out, wrap(rows.Err())
}

// AllowedRoute returns the route of machineID that environment envID may use
// whose host:port equals target: the machine must be active and attached to
// the environment, and the route within the attachment's restriction.
func (s *Store) AllowedRoute(ctx context.Context, machineID, envID, target string) (*RelayRoute, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(target))
	if err != nil {
		return nil, ErrNotFound
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, ErrNotFound
	}
	var r RelayRoute
	err = s.db.QueryRow(ctx, `select r.id, r.machine_id, r.name, r.host, r.port
		from machine_routes r
		join machines m on m.id = r.machine_id
		join machine_envs me on me.machine_id = r.machine_id and me.env_id = $2
		where r.machine_id = $1 and m.status = $5
		  and lower(r.host) = lower($3) and r.port = $4
		  and (me.route_ids is null or r.id::text = any(me.route_ids))
		limit 1`, machineID, envID, strings.Trim(host, "[]"), port, model.MachineStatusActive).Scan(&r.ID, &r.MachineID, &r.Name, &r.Host, &r.Port)
	if err != nil {
		return nil, wrap(err)
	}
	return &r, nil
}

// TouchMachine records a heartbeat (and the agent version when reported).
func (s *Store) TouchMachine(ctx context.Context, machineID, version string) error {
	return execOne(ctx, s.db, `update machines set last_seen_at = now(), version = case when $2 <> '' then $2 else version end, updated_at = now() where id = $1`, machineID, version)
}

// SetMachineNetwork records the host name and addresses an agent reported
// when it connected (connect.NetworkReporter).
func (s *Store) SetMachineNetwork(ctx context.Context, machineID, hostname string, addrs []string) error {
	if addrs == nil {
		addrs = []string{}
	}
	return execOne(ctx, s.db, `update machines set hostname = $2, addresses = $3, updated_at = now() where id = $1`, machineID, hostname, addrs)
}

// IsNotFound reports whether err means the row does not exist.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }
