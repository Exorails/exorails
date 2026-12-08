package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

const envCols = `id, org_id, name, slug, public_id, dek_wrapped, key_version, tool_prefix_mode, call_timeout_ms, log_arguments, auth_policy, allowed_cidrs, key_ttl_days, config_version, suspended_at, suspended_reason, deleted_at, created_at, updated_at, connector_guides, open_to_all, dlp_enabled, dlp_config`

func (s *Store) CreateEnvironment(ctx context.Context, orgID, name, slug string, dekWrapped []byte, keyVersion int) (*model.Environment, error) {
	return s.InsertEnvironment(ctx, ids.NewString(), orgID, name, slug, dekWrapped, keyVersion)
}

// InsertEnvironment inserts an environment with a caller-chosen id (the DEK
// is bound to the id, so it must exist before wrapping).
func (s *Store) InsertEnvironment(ctx context.Context, id, orgID, name, slug string, dekWrapped []byte, keyVersion int) (*model.Environment, error) {
	return one[model.Environment](ctx, s.db, `insert into environments (id, org_id, name, slug, dek_wrapped, key_version) values ($1, $2, $3, $4, $5, $6) returning `+envCols,
		id, orgID, name, slug, dekWrapped, keyVersion)
}

func (s *Store) EnvironmentByID(ctx context.Context, id string) (*model.Environment, error) {
	return one[model.Environment](ctx, s.db, `select `+envCols+` from environments where id = $1 and deleted_at is null`, id)
}

// EnvironmentByPublicID resolves the identifier the gateway URL carries. It
// is global: unlike the slug, a public id names one environment across every
// organization, which is what an OAuth resource identifier has to do.
func (s *Store) EnvironmentByPublicID(ctx context.Context, publicID string) (*model.Environment, error) {
	return one[model.Environment](ctx, s.db, `select `+envCols+` from environments where public_id = $1 and deleted_at is null`, publicID)
}

func (s *Store) EnvironmentBySlug(ctx context.Context, orgID, slug string) (*model.Environment, error) {
	return one[model.Environment](ctx, s.db, `select `+envCols+` from environments where org_id = $1 and slug = $2 and deleted_at is null`, orgID, slug)
}

func (s *Store) EnvironmentsByOrg(ctx context.Context, orgID string) ([]model.Environment, error) {
	return many[model.Environment](ctx, s.db, `select `+envCols+` from environments where org_id = $1 and deleted_at is null order by created_at`, orgID)
}

func (s *Store) CountEnvironments(ctx context.Context, orgID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from environments where org_id = $1 and deleted_at is null`, orgID).Scan(&n)
	return n, wrap(err)
}

// EnvSettings are the user-editable environment settings.
type EnvSettings struct {
	Name           string
	ToolPrefixMode string
	CallTimeoutMs  int
	LogArguments   bool
	AuthPolicy     string   // model.AuthPolicy*
	AllowedCIDRs   []string // empty = any address
	KeyTTLDays     int      // 0 = never
	// ConnectorGuides is applied only when set; nil keeps the stored value.
	ConnectorGuides *bool
	// OpenToAll is applied only when set: everyone in the organization may
	// use the environment, or only its admins and its access list.
	OpenToAll *bool
	// DLPEnabled and DLPConfig control tool output redaction/blocking.
	DLPEnabled *bool
	DLPConfig  json.RawMessage
}

func (s *Store) UpdateEnvironment(ctx context.Context, id string, set EnvSettings) error {
	cidrs := set.AllowedCIDRs
	if cidrs == nil {
		cidrs = []string{}
	}
	var dlpCfg any
	if len(set.DLPConfig) > 0 {
		dlpCfg = set.DLPConfig
	}
	return execOne(ctx, s.db, `update environments set name = $2, tool_prefix_mode = $3, call_timeout_ms = $4, log_arguments = $5, auth_policy = $6, allowed_cidrs = $7, key_ttl_days = $8, connector_guides = coalesce($9, connector_guides),
		open_to_all = coalesce($10, open_to_all), dlp_enabled = coalesce($11, dlp_enabled), dlp_config = coalesce($12::jsonb, dlp_config), config_version = config_version + 1, updated_at = now()
		where id = $1 and deleted_at is null`, id, set.Name, set.ToolPrefixMode, set.CallTimeoutMs, set.LogArguments, set.AuthPolicy, cidrs, set.KeyTTLDays, set.ConnectorGuides,
		set.OpenToAll, set.DLPEnabled, dlpCfg)
}

// EnvironmentsWithKeyVersionNot lists live environments whose DEK is wrapped
// under another KEK version (rewrap job).
func (s *Store) EnvironmentsWithKeyVersionNot(ctx context.Context, version int, limit int) ([]model.Environment, error) {
	return many[model.Environment](ctx, s.db, `select `+envCols+` from environments where deleted_at is null and key_version <> $1 and length(dek_wrapped) > 0 limit $2`, version, limit)
}

// SetEnvDEK stores a rewrapped DEK.
func (s *Store) SetEnvDEK(ctx context.Context, id string, wrapped []byte, version int) error {
	return execOne(ctx, s.db, `update environments set dek_wrapped = $2, key_version = $3, updated_at = now() where id = $1`, id, wrapped, version)
}

// RotateOAuthKey replaces the access and refresh tokens of an OAuth key.
func (s *Store) RotateOAuthKey(ctx context.Context, id, tokenHash, prefix, refreshHash string, expiresAt time.Time) error {
	return execOne(ctx, s.db, `update environment_keys set token_hash = $2, token_prefix = $3, refresh_token_hash = $4, expires_at = $5 where id = $1 and revoked_at is null`, id, tokenHash, prefix, refreshHash, expiresAt)
}

// BumpEnvConfig increments the config version (invalidates gateway caches).
func (s *Store) BumpEnvConfig(ctx context.Context, id string) error {
	_, err := exec(ctx, s.db, `update environments set config_version = config_version + 1, updated_at = now() where id = $1`, id)
	return err
}

// BumpOrgConfig increments the config version of every live environment of
// an organization: a limit override changes what its gateways serve, and a
// missed invalidation message must not keep the old limits.
func (s *Store) BumpOrgConfig(ctx context.Context, orgID string) error {
	_, err := exec(ctx, s.db, `update environments set config_version = config_version + 1, updated_at = now() where org_id = $1 and deleted_at is null`, orgID)
	return err
}

func (s *Store) SuspendEnvironment(ctx context.Context, id, reason string, suspend bool) error {
	if suspend {
		return execOne(ctx, s.db, `update environments set suspended_at = now(), suspended_reason = $2, config_version = config_version + 1, updated_at = now() where id = $1 and deleted_at is null`, id, reason)
	}
	return execOne(ctx, s.db, `update environments set suspended_at = null, suspended_reason = null, config_version = config_version + 1, updated_at = now() where id = $1 and deleted_at is null`, id)
}

// DeleteEnvironment soft-deletes the environment and destroys its wrapped
// DEK so the secrets become unrecoverable (crypto-shredding). Keys are
// revoked, servers and secrets rows removed.
func (s *Store) DeleteEnvironment(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *Store) error {
		if err := execOne(ctx, tx.db, `update environments set deleted_at = now(), dek_wrapped = ''::bytea, config_version = config_version + 1, updated_at = now() where id = $1 and deleted_at is null`, id); err != nil {
			return err
		}
		if _, err := exec(ctx, tx.db, `update environment_keys set revoked_at = now() where env_id = $1 and revoked_at is null`, id); err != nil {
			return err
		}
		if _, err := exec(ctx, tx.db, `delete from tool_servers where env_id = $1`, id); err != nil {
			return err
		}
		_, err := exec(ctx, tx.db, `delete from secrets where env_id = $1`, id)
		return err
	})
}

// EnvSummary lists environments with counters for the dashboard table.
type EnvSummary struct {
	model.Environment
	ToolsCount   int        `db:"tools_count" json:"toolsCount"`
	SecretsCount int        `db:"secrets_count" json:"secretsCount"`
	Calls30d     int64      `db:"calls_30d" json:"calls30d"`
	LastCallAt   *time.Time `db:"last_call_at" json:"lastCallAt"`
	// MembersCount is the organization when the environment is open to
	// all, else its access list.
	MembersCount int `db:"members_count" json:"membersCount"`
	// PeopleCount is who may use the environment by the access rule
	// (CountEnvAudience: owners and admins always, everyone when it is
	// open to all, else the people on its list).
	PeopleCount int `db:"people_count" json:"peopleCount"`
}

func (s *Store) EnvironmentSummaries(ctx context.Context, orgID string) ([]EnvSummary, error) {
	return many[EnvSummary](ctx, s.db, `select e.id, e.org_id, e.name, e.slug, e.public_id, e.dek_wrapped, e.key_version, e.tool_prefix_mode, e.call_timeout_ms, e.log_arguments, e.config_version,
		e.suspended_at, e.suspended_reason, e.deleted_at, e.created_at, e.updated_at, e.open_to_all,
		(select count(*) from tool_servers t where t.env_id = e.id) as tools_count,
		(select count(*) from secrets x where x.env_id = e.id) as secrets_count,
		coalesce((select sum(d.calls) from env_daily_stats d where d.env_id = e.id and d.day >= current_date - 30), 0) as calls_30d,
		(select max(k.last_used_at) from environment_keys k where k.env_id = e.id) as last_call_at,
		case when e.open_to_all then (select count(*) from memberships m where m.org_id = e.org_id) else (select count(*) from environment_members em where em.env_id = e.id) end as members_count,
		(select count(*) from memberships who where who.org_id = e.org_id and `+mayUsePredicate("who.user_id")+`) as people_count
		from environments e where e.org_id = $1 and e.deleted_at is null order by e.created_at`, orgID)
}

// ---- Environment keys (URL tokens, one per member; OAuth tokens) ----

const keyCols = `id, env_id, user_id, kind, token_hash, token_prefix, label, oauth_client_id, refresh_token_hash, expires_at, expiry_notified_at, last_used_at, revoked_at, created_at`

func (s *Store) CreateEnvKey(ctx context.Context, envID string, userID *string, kind, tokenHash, prefix, label string, clientID *string, refreshHash *string, expiresAt *time.Time) (*model.EnvironmentKey, error) {
	return one[model.EnvironmentKey](ctx, s.db, `insert into environment_keys (id, env_id, user_id, kind, token_hash, token_prefix, label, oauth_client_id, refresh_token_hash, expires_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) returning `+keyCols, ids.NewString(), envID, userID, kind, tokenHash, prefix, label, clientID, refreshHash, expiresAt)
}

func (s *Store) EnvKeyByHash(ctx context.Context, hash string) (*model.EnvironmentKey, error) {
	return one[model.EnvironmentKey](ctx, s.db, `select `+keyCols+` from environment_keys where token_hash = $1`, hash)
}

func (s *Store) EnvKeyByRefreshHash(ctx context.Context, hash string) (*model.EnvironmentKey, error) {
	return one[model.EnvironmentKey](ctx, s.db, `select `+keyCols+` from environment_keys where refresh_token_hash = $1 and revoked_at is null`, hash)
}

// ActiveURLKey returns the live URL key of a member in an environment.
func (s *Store) ActiveURLKey(ctx context.Context, envID, userID string) (*model.EnvironmentKey, error) {
	return one[model.EnvironmentKey](ctx, s.db, `select `+keyCols+` from environment_keys where env_id = $1 and user_id = $2 and kind = 'url' and revoked_at is null and (expires_at is null or expires_at > now()) order by created_at desc limit 1`, envID, userID)
}

func (s *Store) EnvKeys(ctx context.Context, envID string) ([]model.EnvironmentKey, error) {
	return many[model.EnvironmentKey](ctx, s.db, `select `+keyCols+` from environment_keys where env_id = $1 and revoked_at is null order by created_at`, envID)
}

// KeyWithUser joins a key with its holder for access reviews.
type KeyWithUser struct {
	model.EnvironmentKey
	UserEmail *string `db:"user_email" json:"userEmail"`
	UserName  *string `db:"user_name" json:"userName"`
	EnvName   string  `db:"env_name" json:"envName"`
	EnvSlug   string  `db:"env_slug" json:"envSlug"`
}

func (s *Store) AccessReview(ctx context.Context, orgID string) ([]KeyWithUser, error) {
	return many[KeyWithUser](ctx, s.db, `select k.id, k.env_id, k.user_id, k.kind, k.token_hash, k.token_prefix, k.label, k.oauth_client_id, k.refresh_token_hash, k.expires_at, k.last_used_at, k.revoked_at, k.created_at,
		u.email as user_email, u.name as user_name, e.name as env_name, e.slug as env_slug
		from environment_keys k join environments e on e.id = k.env_id left join users u on u.id = k.user_id
		where e.org_id = $1 and e.deleted_at is null and k.revoked_at is null order by e.name, u.email`, orgID)
}

func (s *Store) RevokeEnvKey(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update environment_keys set revoked_at = now() where id = $1 and revoked_at is null`, id)
}

func (s *Store) RevokeEnvKeysForUser(ctx context.Context, orgID, userID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `update environment_keys k set revoked_at = now() from environments e where e.id = k.env_id and e.org_id = $1 and k.user_id = $2 and k.revoked_at is null returning k.token_hash`, orgID, userID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		hashes = append(hashes, h)
	}
	return hashes, rows.Err()
}

func (s *Store) RevokeAllEnvKeys(ctx context.Context, envID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `update environment_keys set revoked_at = now() where env_id = $1 and revoked_at is null returning token_hash`, envID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		hashes = append(hashes, h)
	}
	return hashes, rows.Err()
}

func (s *Store) TouchEnvKeys(ctx context.Context, keyIDs []string) error {
	if len(keyIDs) == 0 {
		return nil
	}
	_, err := exec(ctx, s.db, `update environment_keys set last_used_at = now() where id = any($1)`, keyIDs)
	return err
}

// ---- Secrets ----

const secretCols = `id, env_id, name, ciphertext, created_by, created_at, rotated_at, last_used_at`

func (s *Store) CreateSecret(ctx context.Context, envID, name string, ciphertext []byte, createdBy string) (*model.Secret, error) {
	return one[model.Secret](ctx, s.db, `insert into secrets (id, env_id, name, ciphertext, created_by) values ($1, $2, $3, $4, $5) returning `+secretCols,
		ids.NewString(), envID, name, ciphertext, createdBy)
}

func (s *Store) SecretByID(ctx context.Context, envID, id string) (*model.Secret, error) {
	return one[model.Secret](ctx, s.db, `select `+secretCols+` from secrets where id = $1 and env_id = $2`, id, envID)
}

func (s *Store) SecretByName(ctx context.Context, envID, name string) (*model.Secret, error) {
	return one[model.Secret](ctx, s.db, `select `+secretCols+` from secrets where env_id = $1 and name = $2`, envID, name)
}

func (s *Store) SecretsByEnv(ctx context.Context, envID string) ([]model.Secret, error) {
	return many[model.Secret](ctx, s.db, `select `+secretCols+` from secrets where env_id = $1 order by name`, envID)
}

func (s *Store) RotateSecret(ctx context.Context, envID, id string, ciphertext []byte) error {
	return execOne(ctx, s.db, `update secrets set ciphertext = $3, rotated_at = now() where id = $1 and env_id = $2`, id, envID, ciphertext)
}

func (s *Store) DeleteSecret(ctx context.Context, envID, id string) error {
	return execOne(ctx, s.db, `delete from secrets where id = $1 and env_id = $2`, id, envID)
}

func (s *Store) TouchSecrets(ctx context.Context, secretIDs []string) error {
	if len(secretIDs) == 0 {
		return nil
	}
	_, err := exec(ctx, s.db, `update secrets set last_used_at = now() where id = any($1)`, secretIDs)
	return err
}

// SecretUsers returns the aliases of tool servers using a secret.
func (s *Store) SecretUsers(ctx context.Context, envID string) (map[string][]string, error) {
	rows, err := s.db.Query(ctx, `select secret_id, alias from tool_servers where env_id = $1 and secret_id is not null order by alias`, envID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var sid, alias string
		if err := rows.Scan(&sid, &alias); err != nil {
			return nil, err
		}
		out[sid] = append(out[sid], alias)
	}
	return out, rows.Err()
}

// ---- Tool servers ----

const toolCols = `id, env_id, catalog_id, alias, label, url, transport, auth_mode, header_name, secret_id, headers, status, status_reason, last_probe_at, tools_snapshot, tool_filter, timeout_ms, created_at, updated_at, kind, connector, connector_config, machine_id, route_id, grant_mode, approval_tools, approval_timeout_seconds`

// NewToolServer is the input for creating a tool server.
type NewToolServer struct {
	EnvID      string
	CatalogID  *string
	Alias      string
	Label      string
	URL        string
	Transport  string
	AuthMode   string
	HeaderName string
	SecretID   *string
	Headers    []model.HeaderTemplate
	TimeoutMs  *int
	// Connectors.
	Kind            string
	Connector       *string
	ConnectorConfig json.RawMessage
	// Exorails Connect: reached through a machine's route.
	MachineID *string
	RouteID   *string
	// GrantMode: whose account an OAuth server uses (model.Grant*).
	GrantMode string
}

func (s *Store) CreateToolServer(ctx context.Context, in NewToolServer) (*model.ToolServer, error) {
	h, _ := json.Marshal(in.Headers)
	if in.Headers == nil {
		h = []byte("[]")
	}
	if in.HeaderName == "" {
		in.HeaderName = "Authorization"
	}
	if in.Kind == "" {
		in.Kind = model.KindRemote
	}
	cfg := in.ConnectorConfig
	if len(cfg) == 0 {
		cfg = json.RawMessage("{}")
	}
	grantMode := in.GrantMode
	if grantMode != model.GrantPersonal {
		grantMode = model.GrantShared
	}
	return one[model.ToolServer](ctx, s.db, `insert into tool_servers (id, env_id, catalog_id, alias, label, url, transport, auth_mode, header_name, secret_id, headers, timeout_ms, kind, connector, connector_config, machine_id, route_id, grant_mode)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) returning `+toolCols,
		ids.NewString(), in.EnvID, in.CatalogID, in.Alias, in.Label, in.URL, in.Transport, in.AuthMode, in.HeaderName, in.SecretID, h, in.TimeoutMs, in.Kind, in.Connector, cfg, in.MachineID, in.RouteID, grantMode)
}

// SetGrantMode switches whose account an OAuth server uses.
func (s *Store) SetGrantMode(ctx context.Context, envID, id, mode string) error {
	return execOne(ctx, s.db, `update tool_servers set grant_mode = $3, updated_at = now() where id = $1 and env_id = $2`, id, envID, mode)
}

// ErrScopedConfig refuses connector options that carry "scoped": the key
// limited a document source to folders of a knowledge index, which no
// longer exists. No connector reads it, and none may be given it.
var ErrScopedConfig = errors.New(`store: connector options may not carry "scoped"`)

// SetConnectorConfig replaces the options of a connector server. Options
// that carry "scoped" are refused (ErrScopedConfig), and a "scoped" key a
// row may still hold goes.
func (s *Store) SetConnectorConfig(ctx context.Context, envID, id string, cfg json.RawMessage) error {
	if len(cfg) == 0 || string(cfg) == "null" {
		cfg = json.RawMessage("{}")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(cfg, &keys); err != nil {
		return fmt.Errorf("store: connector options are not a JSON object: %w", err)
	}
	if _, ok := keys["scoped"]; ok {
		return ErrScopedConfig
	}
	return execOne(ctx, s.db, `update tool_servers set connector_config = $3::jsonb - 'scoped', updated_at = now() where id = $1 and env_id = $2`, id, envID, cfg)
}

// MergeConnectorConfig adds what a probe learnt (the account, a time zone)
// to a connector's options without reading them first, so it cannot write
// back a stale copy. "scoped" is never merged.
func (s *Store) MergeConnectorConfig(ctx context.Context, envID, id string, facts map[string]any) error {
	b, err := json.Marshal(facts)
	if err != nil {
		return err
	}
	if facts == nil {
		b = []byte("{}")
	}
	return execOne(ctx, s.db, `update tool_servers set connector_config = connector_config || ($3::jsonb - 'scoped'), updated_at = now()
		where id = $1 and env_id = $2`, id, envID, b)
}

// ForgetConnectorAccount drops the account address a probe recorded in a
// connector's options (the account was disconnected).
func (s *Store) ForgetConnectorAccount(ctx context.Context, envID, id string) error {
	return execOne(ctx, s.db, `update tool_servers set connector_config = connector_config - 'account', updated_at = now()
		where id = $1 and env_id = $2`, id, envID)
}

// SetToolsSnapshot replaces the cached tool list of a server without
// touching its status.
func (s *Store) SetToolsSnapshot(ctx context.Context, id string, tools []model.ToolSnapshot) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if tools == nil {
		b = []byte("[]")
	}
	return execOne(ctx, s.db, `update tool_servers set tools_snapshot = $2, updated_at = now() where id = $1`, id, b)
}

func (s *Store) ToolServerByID(ctx context.Context, envID, id string) (*model.ToolServer, error) {
	return one[model.ToolServer](ctx, s.db, `select `+toolCols+` from tool_servers where id = $1 and env_id = $2`, id, envID)
}

func (s *Store) ToolServerByIDAny(ctx context.Context, id string) (*model.ToolServer, error) {
	return one[model.ToolServer](ctx, s.db, `select `+toolCols+` from tool_servers where id = $1`, id)
}

func (s *Store) ToolServersByEnv(ctx context.Context, envID string) ([]model.ToolServer, error) {
	return many[model.ToolServer](ctx, s.db, `select `+toolCols+` from tool_servers where env_id = $1 order by created_at`, envID)
}

func (s *Store) CountToolServers(ctx context.Context, envID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from tool_servers where env_id = $1`, envID).Scan(&n)
	return n, wrap(err)
}

// ToolServerPatch updates the editable fields of a tool server.
type ToolServerPatch struct {
	Alias        *string
	Label        *string
	URL          *string
	Transport    *string
	AuthMode     *string
	HeaderName   *string
	SecretID     *string
	ClearSecret  bool
	Headers      *[]model.HeaderTemplate
	ToolFilter             *model.ToolFilter
	TimeoutMs              *int
	ClearTimeout           bool
	ApprovalTools          *[]string
	ApprovalTimeoutSeconds *int
}

func (s *Store) UpdateToolServer(ctx context.Context, envID, id string, p ToolServerPatch) error {
	cur, err := s.ToolServerByID(ctx, envID, id)
	if err != nil {
		return err
	}
	if p.Alias != nil {
		cur.Alias = *p.Alias
	}
	if p.Label != nil {
		cur.Label = *p.Label
	}
	if p.URL != nil {
		cur.URL = *p.URL
	}
	if p.Transport != nil {
		cur.Transport = *p.Transport
	}
	if p.AuthMode != nil {
		cur.AuthMode = *p.AuthMode
	}
	if p.HeaderName != nil {
		cur.HeaderName = *p.HeaderName
	}
	if p.SecretID != nil {
		cur.SecretID = p.SecretID
	}
	if p.ClearSecret {
		cur.SecretID = nil
	}
	if p.Headers != nil {
		b, _ := json.Marshal(*p.Headers)
		cur.Headers = b
	}
	if p.ToolFilter != nil {
		b, _ := json.Marshal(*p.ToolFilter)
		cur.ToolFilter = b
	}
	if p.TimeoutMs != nil {
		cur.TimeoutMs = p.TimeoutMs
	}
	if p.ClearTimeout {
		cur.TimeoutMs = nil
	}
	if p.ApprovalTools != nil {
		cur.ApprovalTools = *p.ApprovalTools
	}
	if cur.ApprovalTools == nil {
		cur.ApprovalTools = []string{}
	}
	if p.ApprovalTimeoutSeconds != nil {
		cur.ApprovalTimeoutSeconds = *p.ApprovalTimeoutSeconds
	}
	if cur.ApprovalTimeoutSeconds <= 0 {
		cur.ApprovalTimeoutSeconds = 300
	}
	return execOne(ctx, s.db, `update tool_servers set alias = $3, label = $4, url = $5, transport = $6, auth_mode = $7, header_name = $8, secret_id = $9, headers = $10, tool_filter = $11, timeout_ms = $12, approval_tools = $13, approval_timeout_seconds = $14, updated_at = now()
		where id = $1 and env_id = $2`, id, envID, cur.Alias, cur.Label, cur.URL, cur.Transport, cur.AuthMode, cur.HeaderName, cur.SecretID, cur.Headers, cur.ToolFilter, cur.TimeoutMs, cur.ApprovalTools, cur.ApprovalTimeoutSeconds)
}

func (s *Store) SetToolServerProbe(ctx context.Context, id, status, reason string, tools []model.ToolSnapshot) error {
	b, _ := json.Marshal(tools)
	if tools == nil {
		b = []byte("[]")
	}
	return execOne(ctx, s.db, `update tool_servers set status = $2, status_reason = $3, tools_snapshot = $4, last_probe_at = now(), updated_at = now() where id = $1`, id, status, reason, b)
}

func (s *Store) SetToolServerStatus(ctx context.Context, id, status, reason string) error {
	return execOne(ctx, s.db, `update tool_servers set status = $2, status_reason = $3, last_probe_at = now(), updated_at = now() where id = $1`, id, status, reason)
}

func (s *Store) DeleteToolServer(ctx context.Context, envID, id string) error {
	return execOne(ctx, s.db, `delete from tool_servers where id = $1 and env_id = $2`, id, envID)
}

// ToolServersDueForProbe lists servers whose last probe is older than age.
func (s *Store) ToolServersDueForProbe(ctx context.Context, age time.Duration, limit int) ([]model.ToolServer, error) {
	return many[model.ToolServer](ctx, s.db, `select t.`+colsWithPrefix(toolCols, "t.")+` from tool_servers t join environments e on e.id = t.env_id
		where e.deleted_at is null and e.suspended_at is null and (t.last_probe_at is null or t.last_probe_at < now() - $1::interval) order by t.last_probe_at nulls first limit $2`, age, limit)
}

// ---- OAuth grants (upstream) ----

const grantCols = `id, tool_server_id, env_id, user_id, resource, authorization_server, client_id, client_secret_enc, client_metadata, access_token_enc, refresh_token_enc, expires_at, scopes, status, state_hash, pkce_verifier_enc, last_error, created_at, updated_at`

// GrantByToolServer returns the shared grant of a server.
func (s *Store) GrantByToolServer(ctx context.Context, toolServerID string) (*model.OAuthGrant, error) {
	return one[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where tool_server_id = $1 and user_id is null`, toolServerID)
}

// PersonalGrant returns one person's grant on a server that works best: a
// working one first, then the oldest (a person may connect several
// accounts; PersonalGrants lists them).
func (s *Store) PersonalGrant(ctx context.Context, toolServerID, userID string) (*model.OAuthGrant, error) {
	return one[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where tool_server_id = $1 and user_id = $2
		order by (status = 'active' and access_token_enc is not null) desc, created_at, id limit 1`, toolServerID, userID)
}

// PersonalGrants returns every grant of one person on a server, the oldest
// first: one per account they connected (and one being authorized).
func (s *Store) PersonalGrants(ctx context.Context, toolServerID, userID string) ([]model.OAuthGrant, error) {
	return many[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where tool_server_id = $1 and user_id = $2 order by created_at, id`, toolServerID, userID)
}

// DeletePersonalGrantByID removes one account a person connected to a
// server; ErrNotFound when it is not theirs.
func (s *Store) DeletePersonalGrantByID(ctx context.Context, toolServerID, userID, grantID string) error {
	return execOne(ctx, s.db, `delete from oauth_grants where id = $1 and tool_server_id = $2 and user_id = $3`, grantID, toolServerID, userID)
}

// DedupePersonalGrants removes a person's other grants on a server for the
// same account (keep just authorized it again), and ones being authorized
// that hold no token: what an abandoned authorization left.
func (s *Store) DedupePersonalGrants(ctx context.Context, keepID, toolServerID, userID, account string) error {
	_, err := exec(ctx, s.db, `delete from oauth_grants where tool_server_id = $2 and user_id = $3 and id <> $1
		and ((lower(coalesce(client_metadata->>'account', '')) = lower($4) and $4 <> '') or (access_token_enc is null and state_hash is null))`,
		keepID, toolServerID, userID, account)
	return err
}

// GrantByID returns a grant, shared or personal.
func (s *Store) GrantByID(ctx context.Context, id string) (*model.OAuthGrant, error) {
	return one[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where id = $1`, id)
}

func (s *Store) GrantByState(ctx context.Context, stateHash string) (*model.OAuthGrant, error) {
	return one[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where state_hash = $1`, stateHash)
}

// GrantsByEnv returns the shared grants of an environment, for the
// gateway's configuration: one query instead of one per OAuth server.
// Personal grants are read per call, for the person calling.
func (s *Store) GrantsByEnv(ctx context.Context, envID string) ([]model.OAuthGrant, error) {
	return many[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where env_id = $1 and user_id is null`, envID)
}

// RegistrationGrant returns a grant of the server that holds a client
// registration, the shared one first: every person's authorization reuses
// the client the first one registered.
func (s *Store) RegistrationGrant(ctx context.Context, toolServerID string) (*model.OAuthGrant, error) {
	return one[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where tool_server_id = $1 and client_id <> ''
		order by (user_id is null) desc, updated_at desc limit 1`, toolServerID)
}

// PersonalGrantsOfUser returns every personal grant of a person, all
// environments included, the oldest first (the order a person's accounts
// are listed in).
func (s *Store) PersonalGrantsOfUser(ctx context.Context, userID string) ([]model.OAuthGrant, error) {
	return many[model.OAuthGrant](ctx, s.db, `select `+grantCols+` from oauth_grants where user_id = $1 order by created_at, id`, userID)
}

// ActivePersonalGrants counts, per server of an environment, the people
// whose own authorization works.
func (s *Store) ActivePersonalGrants(ctx context.Context, envID string) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `select tool_server_id, count(distinct user_id) from oauth_grants where env_id = $1 and user_id is not null and status = 'active' group by tool_server_id`, envID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// LatestPersonalGrant returns the most recently refreshed working personal
// grant of a server (the worker probes with it), of a person who may still
// use its environment: never the account of someone deleted or gone.
func (s *Store) LatestPersonalGrant(ctx context.Context, toolServerID string) (*model.OAuthGrant, error) {
	return one[model.OAuthGrant](ctx, s.db, `select g.`+colsWithPrefix(grantCols, "g.")+` from oauth_grants g join environments e on e.id = g.env_id
		where g.tool_server_id = $1 and g.user_id is not null and g.status = 'active' and `+mayUsePredicate("g.user_id")+`
		order by g.updated_at desc limit 1`, toolServerID)
}

// UpsertGrant writes the whole grant row (used by the OAuth flow): the
// shared grant of the server, or the personal one of g.UserID.
func (s *Store) UpsertGrant(ctx context.Context, g *model.OAuthGrant) error {
	if g.ID == "" {
		g.ID = ids.NewString()
	}
	if len(g.ClientMetadata) == 0 {
		g.ClientMetadata = json.RawMessage("{}")
	}
	// The shared grant is one per server; a person's grants are several
	// (one per account), each written by its id.
	target := `(tool_server_id) where user_id is null`
	if g.UserID != nil {
		target = `(id)`
	}
	_, err := exec(ctx, s.db, `insert into oauth_grants (id, tool_server_id, env_id, user_id, resource, authorization_server, client_id, client_secret_enc, client_metadata, access_token_enc, refresh_token_enc, expires_at, scopes, status, state_hash, pkce_verifier_enc, last_error)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		on conflict `+target+` do update set resource = excluded.resource, authorization_server = excluded.authorization_server, client_id = excluded.client_id, client_secret_enc = excluded.client_secret_enc,
		client_metadata = excluded.client_metadata, access_token_enc = excluded.access_token_enc, refresh_token_enc = excluded.refresh_token_enc, expires_at = excluded.expires_at, scopes = excluded.scopes,
		status = excluded.status, state_hash = excluded.state_hash, pkce_verifier_enc = excluded.pkce_verifier_enc, last_error = excluded.last_error, updated_at = now()`,
		g.ID, g.ToolServerID, g.EnvID, g.UserID, g.Resource, g.AuthorizationServer, g.ClientID, g.ClientSecretEnc, g.ClientMetadata, g.AccessTokenEnc, g.RefreshTokenEnc, g.ExpiresAt, g.Scopes, g.Status, g.StateHash, g.PKCEVerifierEnc, g.LastError)
	return err
}

// SetGrantTokens stores a fresh token set on one grant.
func (s *Store) SetGrantTokens(ctx context.Context, grantID string, accessEnc, refreshEnc []byte, expiresAt *time.Time, status, lastError string) error {
	return execOne(ctx, s.db, `update oauth_grants set access_token_enc = $2, refresh_token_enc = coalesce($3, refresh_token_enc), expires_at = $4, status = $5, last_error = $6, state_hash = null, pkce_verifier_enc = null, updated_at = now()
		where id = $1`, grantID, accessEnc, refreshEnc, expiresAt, status, lastError)
}

func (s *Store) SetGrantStatus(ctx context.Context, grantID, status, lastError string) error {
	return execOne(ctx, s.db, `update oauth_grants set status = $2, last_error = $3, updated_at = now() where id = $1`, grantID, status, lastError)
}

// PromoteGrantActor makes the person who started a completed
// authorization of a shared grant its actor (the authorizer): the
// pending_actor StartUpstreamOAuth recorded, when there is one.
func (s *Store) PromoteGrantActor(ctx context.Context, grantID string) error {
	_, err := exec(ctx, s.db, `update oauth_grants set client_metadata = (client_metadata - 'pending_actor') || jsonb_build_object('actor', client_metadata->'pending_actor')
		where id = $1 and client_metadata ? 'pending_actor'`, grantID)
	return err
}

// ClearGrantState ends an authorization in progress on a grant: its state
// no longer matches a callback, and the pending_actor who started it is
// forgotten. The grant's tokens and status stay.
func (s *Store) ClearGrantState(ctx context.Context, grantID string) error {
	_, err := exec(ctx, s.db, `update oauth_grants set state_hash = null, pkce_verifier_enc = null, client_metadata = client_metadata - 'pending_actor', updated_at = now()
		where id = $1`, grantID)
	return err
}

// SetGrantAccount records the address the provider reported for a grant.
func (s *Store) SetGrantAccount(ctx context.Context, grantID, account string) error {
	return execOne(ctx, s.db, `update oauth_grants set client_metadata = client_metadata || jsonb_build_object('account', $2::text) where id = $1`, grantID, account)
}

// SetGrantAccountID records the provider's stable id of the account a
// shared grant's token belongs to; "" forgets it (the account is unknown).
func (s *Store) SetGrantAccountID(ctx context.Context, grantID, accountID string) error {
	if accountID == "" {
		_, err := exec(ctx, s.db, `update oauth_grants set client_metadata = client_metadata - 'account_id' where id = $1`, grantID)
		return err
	}
	_, err := exec(ctx, s.db, `update oauth_grants set client_metadata = client_metadata || jsonb_build_object('account_id', $2::text) where id = $1`, grantID, accountID)
	return err
}

// DeleteGrant forgets the shared grant of a server.
func (s *Store) DeleteGrant(ctx context.Context, toolServerID string) error {
	_, err := exec(ctx, s.db, `delete from oauth_grants where tool_server_id = $1 and user_id is null`, toolServerID)
	return err
}

// DeletePersonalGrant forgets one person's grant on a server.
func (s *Store) DeletePersonalGrant(ctx context.Context, toolServerID, userID string) error {
	return execOne(ctx, s.db, `delete from oauth_grants where tool_server_id = $1 and user_id = $2`, toolServerID, userID)
}

// DeletePersonalGrants forgets every person's grant on a server.
func (s *Store) DeletePersonalGrants(ctx context.Context, toolServerID string) error {
	_, err := exec(ctx, s.db, `delete from oauth_grants where tool_server_id = $1 and user_id is not null`, toolServerID)
	return err
}

// DeletePersonalGrantsOfUser forgets what a person authorized in the
// environments of an organization (they left it), or in one environment
// when envID is set (they lost access to that environment). It returns the
// environments touched.
func (s *Store) DeletePersonalGrantsOfUser(ctx context.Context, orgID, envID, userID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `delete from oauth_grants g using environments e
		where e.id = g.env_id and e.org_id = $1 and ($2 = '' or g.env_id::text = $2) and g.user_id = $3 returning g.env_id`, orgID, envID, userID)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// DeletePersonalGrantsOutsideAccess forgets the personal grants of people
// who can no longer use an environment made members-only: everyone but its
// members and the organization's owners and admins.
func (s *Store) DeletePersonalGrantsOutsideAccess(ctx context.Context, envID, orgID string) error {
	_, err := exec(ctx, s.db, `delete from oauth_grants g where g.env_id = $1 and g.user_id is not null
		and not exists (select 1 from environment_members em where em.env_id = $1 and em.user_id = g.user_id)
		and not exists (select 1 from memberships m where m.org_id = $2 and m.user_id = g.user_id and m.role in ('owner', 'admin'))`, envID, orgID)
	return err
}

// ClearSharedGrant drops the tokens of a server's shared grant and keeps
// its client registration (the server went personal).
func (s *Store) ClearSharedGrant(ctx context.Context, toolServerID string) error {
	_, err := exec(ctx, s.db, `update oauth_grants set access_token_enc = null, refresh_token_enc = null, expires_at = null, status = 'pending', state_hash = null, pkce_verifier_enc = null, last_error = '', updated_at = now()
		where tool_server_id = $1 and user_id is null`, toolServerID)
	return err
}

// colsWithPrefix prefixes every column of a comma-separated list.
func colsWithPrefix(cols, prefix string) string {
	out := ""
	for i, c := range splitCols(cols) {
		if i > 0 {
			out += ", " + prefix
		}
		out += c
	}
	return out
}

func splitCols(cols string) []string {
	var out []string
	cur := ""
	for _, r := range cols {
		switch r {
		case ',':
			out = append(out, trim(cur))
			cur = ""
		case '\n', '\t':
		default:
			cur += string(r)
		}
	}
	if t := trim(cur); t != "" {
		out = append(out, t)
	}
	return out
}

func trim(s string) string {
	for len(s) > 0 && (s[0] == ' ') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}
