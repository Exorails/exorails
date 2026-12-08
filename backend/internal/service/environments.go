package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"strings"
	"time"

	xconnect "github.com/Exorails/exorails/backend/internal/connect"
	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/redact"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/upstream"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// InvalidateToken drops a token from every gateway cache.
func (s *Service) InvalidateToken(ctx context.Context, hash string) {
	gateway.InvalidateToken(ctx, s.Redis, hash)
}

// CreateEnvironment creates an environment with its own vault key and the
// creator's URL token.
func (s *Service) CreateEnvironment(ctx context.Context, org *model.Org, user *model.User, name, slug string, ip string) (*model.Environment, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", FieldError("name", "Give the gateway a name.")
	}
	limits, err := s.Limits(ctx, org)
	if err != nil {
		return nil, "", err
	}
	if limits.MaxEnvs >= 0 {
		n, _ := s.Store.CountEnvironments(ctx, org.ID)
		if int64(n) >= limits.MaxEnvs {
			return nil, "", Fail(402, "limit_envs", fmt.Sprintf("The %s plan includes %d gateways. Upgrade to add more.", limits.PlanName, limits.MaxEnvs))
		}
	}
	base := ids.Slugify(slug)
	if base == "" {
		base = ids.Slugify(name)
	}
	if base == "" {
		base = "environment"
	}
	candidate := base
	for i := 2; i < 50; i++ {
		if _, err := s.Store.EnvironmentBySlug(ctx, org.ID, candidate); errors.Is(err, store.ErrNotFound) {
			break
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	envID := ids.NewString()
	wrapped, ver, err := s.Vault.NewDEK(envID)
	if err != nil {
		return nil, "", err
	}
	env, err := s.Store.InsertEnvironment(ctx, envID, org.ID, name, candidate, wrapped, ver)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, "", FieldError("slug", "This URL is already used by another gateway.")
		}
		return nil, "", err
	}
	token, err := s.issueKey(ctx, env, user)
	if err != nil {
		return nil, "", err
	}
	s.Store.Audit(ctx, org.ID, &user.ID, "env.create", "environment", env.ID, map[string]any{"name": name, "slug": candidate}, ip)
	return env, token, nil
}

// issueKey mints a URL token for a member. It expires after the
// environment's lifetime (KeyTTLDays; 0 = never).
func (s *Service) issueKey(ctx context.Context, env *model.Environment, user *model.User) (string, error) {
	token := ids.NewEnvKeyToken()
	var expires *time.Time
	if env.KeyTTLDays > 0 {
		t := time.Now().Add(time.Duration(env.KeyTTLDays) * 24 * time.Hour)
		expires = &t
	}
	if _, err := s.Store.CreateEnvKey(ctx, env.ID, &user.ID, "url", ids.Hash(token), ids.Prefix(token), "", nil, nil, expires); err != nil {
		return "", err
	}
	return token, nil
}

// KeyFor returns the member's live token prefix, creating a key on first
// access (members of shared environments get their own URL lazily). The
// full token is only known at creation or rotation time; RotateKey returns
// it.
func (s *Service) KeyFor(ctx context.Context, env *model.Environment, user *model.User) (*model.EnvironmentKey, string, error) {
	if k, err := s.Store.ActiveURLKey(ctx, env.ID, user.ID); err == nil {
		return k, "", nil
	}
	token, err := s.issueKey(ctx, env, user)
	if err != nil {
		return nil, "", err
	}
	k, err := s.Store.ActiveURLKey(ctx, env.ID, user.ID)
	return k, token, err
}

// RotateKey revokes the member's current URL token and issues a new one.
func (s *Service) RotateKey(ctx context.Context, env *model.Environment, user *model.User, ip string) (string, error) {
	if k, err := s.Store.ActiveURLKey(ctx, env.ID, user.ID); err == nil {
		_ = s.Store.RevokeEnvKey(ctx, k.ID)
		s.InvalidateToken(ctx, k.TokenHash)
	}
	token, err := s.issueKey(ctx, env, user)
	if err != nil {
		return "", err
	}
	s.Store.Audit(ctx, env.OrgID, &user.ID, "env.rotate_url", "environment", env.ID, nil, ip)
	return token, nil
}

// RevealToken cannot exist: tokens are stored hashed. The dashboard shows
// the full URL right after creation/rotation and keeps it in the browser
// session storage; afterwards the masked prefix is shown.

// UpdateEnvironment applies settings and refreshes the gateway.
func (s *Service) UpdateEnvironment(ctx context.Context, env *model.Environment, set store.EnvSettings, actor string, ip string) error {
	set.Name = strings.TrimSpace(set.Name)
	if set.Name == "" {
		set.Name = env.Name
	}
	switch set.ToolPrefixMode {
	case "auto", "always", "never":
	default:
		set.ToolPrefixMode = "auto"
	}
	if set.CallTimeoutMs < 1000 || set.CallTimeoutMs > int(s.Cfg.UpstreamTimeout.Milliseconds()) {
		set.CallTimeoutMs = int(s.Cfg.UpstreamTimeout.Milliseconds())
	}
	switch set.AuthPolicy {
	case model.AuthPolicyURL, model.AuthPolicyHeader, model.AuthPolicyOAuth:
	case "":
		// Keep what the environment has rather than falling back to the
		// permissive form: an omitted field must never loosen access.
		set.AuthPolicy = env.AuthPolicy
		if set.AuthPolicy == "" {
			set.AuthPolicy = model.AuthPolicyHeader
		}
	default:
		return FieldError("authPolicy", "Access policy must be url, header or oauth.")
	}
	cidrs, err := normalizeCIDRs(set.AllowedCIDRs)
	if err != nil {
		return FieldError("allowedCidrs", err.Error())
	}
	set.AllowedCIDRs = cidrs
	if set.KeyTTLDays < 0 || set.KeyTTLDays > 365 {
		return FieldError("keyTtlDays", "URL lifetime must be between 0 (never expires) and 365 days.")
	}
	if len(set.DLPConfig) > 0 {
		pol := redact.DefaultDLPPolicy()
		if err := json.Unmarshal(set.DLPConfig, &pol); err != nil {
			return FieldError("dlpConfig", "Invalid DLP configuration.")
		}
		norm, err := redact.NormalizeDLP(pol)
		if err != nil {
			return FieldError("dlpConfig", err.Error())
		}
		b, _ := json.Marshal(norm)
		set.DLPConfig = b
	}
	if err := s.Store.UpdateEnvironment(ctx, env.ID, set); err != nil {
		return err
	}
	if set.KeyTTLDays != env.KeyTTLDays {
		// A new lifetime applies to the URLs already issued, counted from
		// their creation; one that would already be over keeps a day of
		// grace (store.RetimeGrace) so agents are not cut mid-flight and
		// their holders get the expiry email. Rotate to cut access now.
		hashes, err := s.Store.RetimeURLKeys(ctx, env.ID, set.KeyTTLDays)
		if err != nil {
			return err
		}
		for _, h := range hashes {
			s.InvalidateToken(ctx, h)
		}
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "env.update", "environment", env.ID, set, ip)
	return nil
}

// normalizeCIDRs parses the allow-list: bare addresses become /32 or /128,
// prefixes are canonicalized, duplicates dropped, at most maxCIDRs kept.
func normalizeCIDRs(in []string) ([]string, error) {
	const maxCIDRs = 50
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		var p netip.Prefix
		if strings.Contains(s, "/") {
			pp, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("%q is not a valid CIDR (like 203.0.113.0/24)", s)
			}
			p = pp.Masked()
		} else {
			a, err := netip.ParseAddr(s)
			if err != nil {
				return nil, fmt.Errorf("%q is not a valid IP address or CIDR", s)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		if seen[p.String()] {
			continue
		}
		seen[p.String()] = true
		out = append(out, p.String())
		if len(out) > maxCIDRs {
			return nil, fmt.Errorf("at most %d addresses or ranges", maxCIDRs)
		}
	}
	return out, nil
}

// DeleteEnvironment destroys the environment (crypto-shredding) and all URLs.
func (s *Service) DeleteEnvironment(ctx context.Context, org *model.Org, env *model.Environment, actor string, ip string) error {
	hashes, _ := s.Store.RevokeAllEnvKeys(ctx, env.ID)
	if s.OnEnvDeleted != nil {
		s.OnEnvDeleted(ctx, env.ID)
	}
	if err := s.Store.DeleteEnvironment(ctx, env.ID); err != nil {
		return err
	}
	for _, h := range hashes {
		s.InvalidateToken(ctx, h)
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, org.ID, &actor, "env.delete", "environment", env.ID, map[string]any{"slug": env.Slug}, ip)
	return nil
}

// ---- Secrets ----

// AddSecret encrypts and stores a value; it is never returned again.
func (s *Service) AddSecret(ctx context.Context, env *model.Environment, name, value, actor, ip string) (*model.Secret, error) {
	name = ids.SecretName(name)
	if name == "" {
		return nil, FieldError("name", "Give the secret a name, like NOTION_TOKEN.")
	}
	if value == "" {
		return nil, FieldError("value", "Paste the secret value.")
	}
	if len(value) > 16384 {
		return nil, FieldError("value", "Secret values are limited to 16 KB.")
	}
	dek, err := s.Creds.DEK(env)
	if err != nil {
		return nil, err
	}
	ct, err := vault.EncryptSecret(dek, env.ID, name, []byte(value))
	if err != nil {
		return nil, err
	}
	sec, err := s.Store.CreateSecret(ctx, env.ID, name, ct, actor)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, Fail(409, "secret_exists", "A secret named "+name+" already exists in this environment. Rotate it instead.")
		}
		return nil, err
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "secret.create", "secret", sec.ID, map[string]any{"name": name}, ip)
	return sec, nil
}

// RotateSecret replaces a value.
func (s *Service) RotateSecret(ctx context.Context, env *model.Environment, secretID, value, actor, ip string) error {
	if value == "" {
		return FieldError("value", "Paste the new value.")
	}
	sec, err := s.Store.SecretByID(ctx, env.ID, secretID)
	if err != nil {
		return err
	}
	dek, err := s.Creds.DEK(env)
	if err != nil {
		return err
	}
	ct, err := vault.EncryptSecret(dek, env.ID, sec.Name, []byte(value))
	if err != nil {
		return err
	}
	if err := s.Store.RotateSecret(ctx, env.ID, secretID, ct); err != nil {
		return err
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "secret.rotate", "secret", secretID, map[string]any{"name": sec.Name}, ip)
	return nil
}

// DeleteSecret removes a secret unless a tool still uses it.
func (s *Service) DeleteSecret(ctx context.Context, env *model.Environment, secretID, actor, ip string) error {
	users, err := s.Store.SecretUsers(ctx, env.ID)
	if err != nil {
		return err
	}
	if aliases := users[secretID]; len(aliases) > 0 {
		return Fail(409, "secret_in_use", "Used by "+strings.Join(aliases, ", ")+". Remove it from the tool first.")
	}
	sec, err := s.Store.SecretByID(ctx, env.ID, secretID)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteSecret(ctx, env.ID, secretID); err != nil {
		return err
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "secret.delete", "secret", secretID, map[string]any{"name": sec.Name}, ip)
	return nil
}

// ---- Tool servers ----

// NewToolInput is the request to add a server to an environment.
type NewToolInput struct {
	CatalogID   string
	Alias       string
	Label       string
	URL         string
	Transport   string
	AuthMode    string
	HeaderName  string
	SecretID    string // existing secret
	SecretName  string // or a new one
	SecretValue string
	Headers     []model.HeaderTemplate
	TimeoutMs   *int
	// The customer's own OAuth app, for providers without dynamic
	// registration (GitHub, Slack…) when a token is not wanted.
	OAuthClientID     string
	OAuthClientSecret string
	OAuthTokenAuth    string
	// SkipValidation keeps a server whose first probe failed (admin tools).
	SkipValidation bool
	// GrantMode: whose account an OAuth server uses; empty picks the
	// default (each person's own for mail and calendars, shared otherwise).
	GrantMode string
	// Connectors (kind = connector): the gateway runs the tools itself.
	Connector       string
	ConnectorConfig map[string]any
	// Exorails Connect: reach the system through a machine's route instead
	// of the public internet (the machine must be attached to the env).
	MachineID string
	// RouteTarget is a host:port typed in the form: when no RouteID is given
	// it becomes a route of the machine, so a private server can be added
	// without declaring the route beforehand.
	RouteTarget string
	RouteID     string
}

var aliasRe = strings.NewReplacer(" ", "_", "-", "_", ".", "_")

// freeAlias is alias when no server of the environment has it, else the
// first of alias-2, alias-3… that is free, and its number.
func (s *Service) freeAlias(ctx context.Context, envID, alias string) (string, int, error) {
	servers, err := s.Store.ToolServersByEnv(ctx, envID)
	if err != nil {
		return "", 0, err
	}
	taken := map[string]bool{}
	for _, t := range servers {
		taken[t.Alias] = true
	}
	if !taken[alias] {
		return alias, 1, nil
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		cand := alias
		if len(cand)+len(suffix) > 32 {
			cand = strings.TrimRight(cand[:32-len(suffix)], "-")
		}
		if cand += suffix; !taken[cand] {
			return cand, n, nil
		}
	}
}

// isCode reports an Error with this code.
func isCode(err error, code string) bool {
	var se *Error
	return errors.As(err, &se) && se.Code == code
}

// AddToolServer validates, stores, probes and exposes a new upstream server.
func (s *Service) AddToolServer(ctx context.Context, org *model.Org, env *model.Environment, in NewToolInput, actor, ip string) (*model.ToolServer, error) {
	// What the request left to the defaults: a second source of the same
	// kind (another Drive account, another database) gets a free name, a
	// numbered label and a secret of its own instead of the first one's.
	aliasDefaulted := strings.TrimSpace(in.Alias) == ""
	labelDefaulted := strings.TrimSpace(in.Label) == ""
	secretDefaulted := strings.TrimSpace(in.SecretName) == ""
	limits, err := s.Limits(ctx, org)
	if err != nil {
		return nil, err
	}
	if limits.MaxToolsPerEnv >= 0 {
		n, _ := s.Store.CountToolServers(ctx, env.ID)
		if int64(n) >= limits.MaxToolsPerEnv {
			return nil, Fail(402, "limit_tools", fmt.Sprintf("The %s plan allows %d tools per gateway. Upgrade to add more.", limits.PlanName, limits.MaxToolsPerEnv))
		}
	}
	var cat *model.CatalogEntry
	if in.CatalogID != "" {
		c, err := s.Store.CatalogEntry(ctx, in.CatalogID)
		if err != nil || !c.Active {
			return nil, FieldError("catalogId", "Unknown catalogue entry.")
		}
		cat = c
		if c.Kind == model.KindConnector && c.Connector != nil && in.Connector == "" {
			in.Connector = *c.Connector
		}
		if in.URL == "" {
			in.URL = c.URL
		}
		if in.Alias == "" {
			in.Alias = c.ID
		}
		if in.Label == "" {
			in.Label = c.Name
		}
		if in.Transport == "" {
			in.Transport = c.Transport
		}
		if in.AuthMode == "" {
			switch c.AuthMode {
			case "oauth":
				in.AuthMode = model.AuthOAuth
			case "token":
				in.AuthMode = model.AuthBearer
			case "url":
				if in.SecretValue != "" || in.SecretID != "" {
					in.AuthMode = model.AuthBearer
				} else {
					in.AuthMode = model.AuthNone
				}
			default:
				in.AuthMode = model.AuthNone
			}
		}
		if in.SecretName == "" && c.SecretName != nil {
			in.SecretName = *c.SecretName
		}
	}
	// Connectors: no upstream URL, the credential is the connection itself.
	var conn connectors.Connector
	var connCfg connectors.Config
	if in.Connector != "" {
		c, ok := connectors.Get(in.Connector)
		if !ok {
			return nil, FieldError("connector", "Unknown connector.")
		}
		// "scoped" limited a document source to a knowledge index that no
		// longer exists: it is never taken from a request.
		opts := maps.Clone(in.ConnectorConfig)
		delete(opts, "scoped")
		cfg, err := c.Validate(connectors.Config(opts))
		if err != nil {
			return nil, FieldError("connectorConfig", err.Error())
		}
		conn, connCfg = c, cfg
		in.URL, in.Transport, in.AuthMode = "", "http", model.AuthConnector
		if in.Alias == "" {
			in.Alias = c.Spec().Type
		}
		if in.Label == "" {
			in.Label = c.Spec().Name
		}
		if _, oauth := c.(connectors.OAuthConnector); oauth {
			// A SaaS connector: the credential is a grant on the customer's
			// account, obtained after creation like an OAuth MCP server's.
			in.AuthMode, in.SecretID, in.SecretValue = model.AuthOAuth, "", ""
		} else {
			hasSecret := in.SecretID != "" || strings.TrimSpace(in.SecretValue) != ""
			if !hasSecret && !c.Spec().SecretOptional {
				return nil, FieldError("secretValue", c.Spec().SecretLabel+" is required.")
			}
			if in.SecretName == "" {
				in.SecretName = strings.ToUpper(c.Spec().Type) + "_" + map[string]string{"dsn": "DSN", "url": "URL", "credentials": "CREDENTIALS"}[c.Spec().SecretKind]
			}
			// A connector with an optional, unset secret uses no auth.
			if !hasSecret {
				in.AuthMode = model.AuthConnector
			}
		}
	}
	if in.Transport == "" {
		in.Transport = "http"
	}
	if in.Transport != "http" && in.Transport != "sse" {
		return nil, FieldError("transport", "Transport must be Streamable HTTP or SSE.")
	}
	// Through a machine: private addresses are the point, so the SSRF guard
	// does not apply to the target; the route pins what can be opened.
	var viaMachine *model.Machine
	var viaRoute *model.MachineRoute
	// What resolveVia opened on the customer's network, so a refused add can
	// close it again rather than leave a route and a widened allow-list.
	var routeGrant *RouteGrant
	if strings.TrimSpace(in.MachineID) != "" {
		m, r, grant, err := s.resolveVia(ctx, org, env, strings.TrimSpace(in.MachineID), strings.TrimSpace(in.RouteID), strings.TrimSpace(in.RouteTarget), firstNonEmpty(in.Alias, in.Connector))
		if err != nil {
			return nil, err
		}
		viaMachine, viaRoute, routeGrant = m, r, grant
	}
	// Anything opened on the customer's network above is closed again unless
	// the server actually joins: a duplicate name, a rejected credential or a
	// failed probe must not leave a route behind, nor an environment whose
	// route allow-list quietly grew.
	kept := false
	defer func() {
		if !kept {
			s.UndoRouteGrant(ctx, routeGrant)
		}
	}()
	// A private SSH route and the SSH address must identify the same target,
	// even while the machine is offline and no probe can check the connection.
	if in.Connector == "ssh" && viaRoute != nil {
		if !strings.EqualFold(fmt.Sprint(connCfg["host"]), viaRoute.Host) || fmt.Sprint(connCfg["port"]) != fmt.Sprint(viaRoute.Port) {
			return nil, FieldError("connectorConfig", "The SSH host and port must match the selected private network destination.")
		}
	}
	if conn == nil {
		if viaMachine != nil {
			if err := validatePrivateURL(in.URL); err != nil {
				return nil, FieldError("url", "An http(s) URL for the server on the machine's network is needed ("+err.Error()+").")
			}
		} else if _, err := s.Guard.ValidateURL(in.URL); err != nil {
			return nil, FieldError("url", "An https URL for the server is needed ("+err.Error()+").")
		}
	}
	alias := strings.ToLower(aliasRe.Replace(strings.TrimSpace(in.Alias)))
	alias = strings.Trim(ids.Slugify(alias), "-")
	if alias == "" {
		return nil, FieldError("name", "Give the server a short name, like github.")
	}
	if len(alias) > 32 {
		alias = alias[:32]
	}
	if aliasDefaulted {
		var n int
		if alias, n, err = s.freeAlias(ctx, env.ID, alias); err != nil {
			return nil, err
		}
		if n > 1 && labelDefaulted && strings.TrimSpace(in.Label) != "" {
			in.Label = fmt.Sprintf("%s %d", strings.TrimSpace(in.Label), n)
		}
	}
	switch in.AuthMode {
	case "", model.AuthNone:
		in.AuthMode = model.AuthNone
	case model.AuthBearer, model.AuthHeader, model.AuthOAuth, model.AuthConnector:
	default:
		return nil, FieldError("auth", "Unknown authentication mode.")
	}
	if in.AuthMode == model.AuthOAuth && cat == nil {
		// Custom OAuth servers are supported: the grant flow is started
		// after creation.
	}
	grantMode := model.GrantShared
	switch in.GrantMode {
	case "":
		if in.AuthMode == model.AuthOAuth && conn != nil && connectors.PersonalByDefault(conn.Spec().Type) {
			grantMode = model.GrantPersonal
		}
	case model.GrantShared, model.GrantPersonal:
		if in.AuthMode != model.AuthOAuth && in.GrantMode == model.GrantPersonal {
			return nil, FieldError("grantMode", "Only a server authorized with OAuth can use each person's own account.")
		}
		grantMode = in.GrantMode
	default:
		return nil, FieldError("grantMode", "Accounts must be shared or personal.")
	}
	if in.AuthMode == model.AuthHeader && strings.TrimSpace(in.HeaderName) == "" {
		return nil, FieldError("headerName", "Name the header the key goes in, like X-API-Key.")
	}
	var secretID *string
	createdSecret := false
	if in.AuthMode == model.AuthBearer || in.AuthMode == model.AuthHeader || in.AuthMode == model.AuthConnector {
		switch {
		case in.SecretID != "":
			if _, err := s.Store.SecretByID(ctx, env.ID, in.SecretID); err != nil {
				return nil, FieldError("secretId", "Unknown secret.")
			}
			secretID = &in.SecretID
		case in.SecretValue != "":
			name := in.SecretName
			if name == "" {
				name = strings.ToUpper(alias) + "_TOKEN"
			}
			sec, err := s.AddSecret(ctx, env, name, in.SecretValue, actor, ip)
			// A default name another server's secret already has: this
			// server's secret gets its own (POSTGRES_DSN_2), the other
			// server keeps its credential.
			for n := 2; secretDefaulted && isCode(err, "secret_exists") && n <= 99; n++ {
				sec, err = s.AddSecret(ctx, env, fmt.Sprintf("%s_%d", name, n), in.SecretValue, actor, ip)
			}
			createdSecret = err == nil
			if err != nil {
				var se *Error
				if errors.As(err, &se) && se.Code == "secret_exists" {
					// Reuse the existing secret by name: rotate it with the new value.
					existing, err2 := s.Store.SecretByName(ctx, env.ID, ids.SecretName(name))
					if err2 != nil {
						return nil, err
					}
					if err := s.RotateSecret(ctx, env, existing.ID, in.SecretValue, actor, ip); err != nil {
						return nil, err
					}
					sec = existing
				} else {
					return nil, err
				}
			}
			secretID = &sec.ID
		default:
			if in.AuthMode != model.AuthConnector {
				return nil, FieldError("secretValue", "Name and value are needed for the key.")
			}
			// A connector whose secret is optional (a public API) uses none.
		}
	}
	for _, h := range in.Headers {
		for _, ref := range creds.SecretRefs(h.Value) {
			if _, err := s.Store.SecretByName(ctx, env.ID, ref); err != nil {
				return nil, FieldError("headers", "Header references secret "+ref+" which does not exist in this gateway.")
			}
		}
	}
	var catID *string
	if cat != nil {
		catID = &cat.ID
	}
	nts := store.NewToolServer{EnvID: env.ID, CatalogID: catID, Alias: alias, Label: strings.TrimSpace(in.Label), URL: strings.TrimSpace(in.URL), Transport: in.Transport, AuthMode: in.AuthMode, HeaderName: strings.TrimSpace(in.HeaderName), SecretID: secretID, Headers: in.Headers, TimeoutMs: in.TimeoutMs, GrantMode: grantMode}
	if conn != nil {
		typ := conn.Spec().Type
		cfgJSON, _ := json.Marshal(connCfg)
		nts.Kind, nts.Connector, nts.ConnectorConfig = model.KindConnector, &typ, cfgJSON
	}
	auditMeta := map[string]any{"alias": alias, "catalog": in.CatalogID}
	if viaMachine != nil {
		nts.MachineID, nts.RouteID = &viaMachine.ID, &viaRoute.ID
		auditMeta["machine"], auditMeta["route"] = viaMachine.Name, viaRoute.Target()
	}
	ts, err := s.Store.CreateToolServer(ctx, nts)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, FieldError("name", alias+" is already in this gateway.")
		}
		return nil, err
	}
	s.Store.Audit(ctx, env.OrgID, &actor, "tool.add", "tool_server", ts.ID, auditMeta, ip)
	if in.AuthMode == model.AuthOAuth {
		if strings.TrimSpace(in.OAuthClientID) != "" {
			if err := s.SetCustomOAuthClient(ctx, env, ts, strings.TrimSpace(in.OAuthClientID), in.OAuthClientSecret, in.OAuthTokenAuth); err != nil {
				_ = s.Store.DeleteToolServer(ctx, env.ID, ts.ID)
				return nil, err
			}
		}
		reason := "authorize this server to connect it"
		if ts.Personal() {
			reason = reasonEachPerson
		}
		if conn != nil {
			// A SaaS connector's tools are known before the authorization:
			// list them so the console shows what is coming.
			_ = s.Store.SetToolServerProbe(ctx, ts.ID, model.ToolStatusNeedsAuth, reason, conn.Tools(connCfg))
		} else {
			_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, reason)
		}
	} else {
		// Validation: a server only joins the environment if it answers
		// tools/list with the credential given.
		status, reason, _ := s.ProbeToolServer(ctx, env, ts)
		// A server reached through a machine whose tunnel is not usable yet
		// (machine offline) is kept as "unknown"; when the probe did run
		// through the tunnel and failed, it is refused like a public one.
		if status != model.ToolStatusOK && !in.SkipValidation && !(ts.IsViaMachine() && status == model.ToolStatusUnknown) {
			_ = s.Store.DeleteToolServer(ctx, env.ID, ts.ID)
			if createdSecret && secretID != nil {
				_ = s.Store.DeleteSecret(ctx, env.ID, *secretID)
			}
			s.Store.Audit(ctx, env.OrgID, &actor, "tool.add_refused", "tool_server", ts.ID, map[string]any{"alias": alias, "status": status, "reason": reason}, ip)
			s.InvalidateEnv(ctx, env.ID)
			if conn != nil {
				field := "secretValue"
				if status != model.ToolStatusNeedsAuth {
					field = "connectorConfig"
				}
				msg := "Could not connect"
				if reason != "" {
					msg += ": " + reason
				}
				return nil, FieldError(field, msg+".")
			}
			if status == model.ToolStatusNeedsAuth {
				msg := "The server rejected the credential"
				if reason != "" {
					msg += " (" + reason + ")"
				}
				return nil, FieldError("secretValue", msg+". Check the key and try again.")
			}
			msg := "The server did not answer tools/list"
			if reason != "" {
				msg += ": " + reason
			}
			return nil, FieldError("url", msg+". Check the address, then try again.")
		}
	}
	s.InvalidateEnv(ctx, env.ID)
	kept = true
	return s.Store.ToolServerByID(ctx, env.ID, ts.ID)
}

// UpdateToolServer patches a server and re-probes when the endpoint changed.
func (s *Service) UpdateToolServer(ctx context.Context, env *model.Environment, ts *model.ToolServer, p store.ToolServerPatch, actor, ip string) (*model.ToolServer, error) {
	if p.URL != nil {
		if ts.IsViaMachine() {
			if err := validatePrivateURL(*p.URL); err != nil {
				return nil, FieldError("url", "An http(s) URL for the server on the machine's network is needed.")
			}
		} else if _, err := s.Guard.ValidateURL(*p.URL); err != nil {
			return nil, FieldError("url", "An https URL for the server is needed.")
		}
	}
	if p.Alias != nil {
		a := strings.Trim(ids.Slugify(strings.ToLower(aliasRe.Replace(*p.Alias))), "-")
		if a == "" {
			return nil, FieldError("name", "Give the server a short name.")
		}
		p.Alias = &a
	}
	if p.SecretID != nil && *p.SecretID != "" {
		if _, err := s.Store.SecretByID(ctx, env.ID, *p.SecretID); err != nil {
			return nil, FieldError("secretId", "Unknown secret.")
		}
	}
	if p.ApprovalTools != nil {
		clean := make([]string, 0, len(*p.ApprovalTools))
		seen := map[string]bool{}
		for _, raw := range *p.ApprovalTools {
			n := strings.TrimSpace(raw)
			if n == "" || seen[n] {
				continue
			}
			if len(n) > 128 {
				return nil, FieldError("approvalTools", "Tool name is too long.")
			}
			seen[n] = true
			clean = append(clean, n)
		}
		p.ApprovalTools = &clean
	}
	if p.ApprovalTimeoutSeconds != nil {
		if *p.ApprovalTimeoutSeconds < 30 || *p.ApprovalTimeoutSeconds > 1800 {
			return nil, FieldError("approvalTimeoutSeconds", "Approval timeout must be between 30 and 1800 seconds.")
		}
	}
	if err := s.Store.UpdateToolServer(ctx, env.ID, ts.ID, p); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, FieldError("name", "That name is already used in this environment.")
		}
		return nil, err
	}
	updated, err := s.Store.ToolServerByID(ctx, env.ID, ts.ID)
	if err != nil {
		return nil, err
	}
	approvalOnly := (p.ApprovalTools != nil || p.ApprovalTimeoutSeconds != nil) &&
		p.Alias == nil && p.Label == nil && p.URL == nil && p.Transport == nil &&
		p.AuthMode == nil && p.HeaderName == nil && p.SecretID == nil && !p.ClearSecret && p.Headers == nil
	if updated.AuthMode != model.AuthOAuth && !approvalOnly {
		s.ProbeToolServer(ctx, env, updated)
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "tool.update", "tool_server", ts.ID, nil, ip)
	return s.Store.ToolServerByID(ctx, env.ID, ts.ID)
}

// RemoveToolServer deletes a server; its secret stays.
func (s *Service) RemoveToolServer(ctx context.Context, env *model.Environment, ts *model.ToolServer, actor, ip string) error {
	if err := s.Store.DeleteToolServer(ctx, env.ID, ts.ID); err != nil {
		return err
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "tool.remove", "tool_server", ts.ID, map[string]any{"alias": ts.Alias}, ip)
	return nil
}

// Material assembles the credential material of a server, with its shared
// grant.
func (s *Service) Material(ctx context.Context, env *model.Environment, ts *model.ToolServer) (*creds.Material, error) {
	return s.materialWith(ctx, env, ts, nil)
}

// materialWith assembles the credential material of a server with one
// person's grant, or the shared one when grant is nil.
func (s *Service) materialWith(ctx context.Context, env *model.Environment, ts *model.ToolServer, grant *model.OAuthGrant) (*creds.Material, error) {
	m := &creds.Material{Server: *ts}
	if ts.SecretID != nil {
		if sec, err := s.Store.SecretByID(ctx, env.ID, *ts.SecretID); err == nil {
			m.Secret = sec
		}
	}
	for _, h := range ts.ExtraHeaders() {
		for _, name := range creds.SecretRefs(h.Value) {
			if sec, err := s.Store.SecretByName(ctx, env.ID, name); err == nil {
				m.Extra = append(m.Extra, *sec)
			}
		}
	}
	switch {
	case grant != nil:
		m.Grant = grant
	case ts.AuthMode == model.AuthOAuth && !ts.Personal():
		if g, err := s.Store.GrantByToolServer(ctx, ts.ID); err == nil {
			m.Grant = g
		}
	}
	return m, nil
}

// ProbeToolServer connects to the upstream, refreshes the tool snapshot and
// the status. It runs synchronously with a bounded timeout. A personal
// server is probed with the most recently used working grant of its people.
func (s *Service) ProbeToolServer(ctx context.Context, env *model.Environment, ts *model.ToolServer) (status string, reason string, tools []model.ToolSnapshot) {
	return s.probe(ctx, env, ts, nil)
}

// ProbeToolServerAs probes a personal server with one person's grant, the
// one they just authorized.
func (s *Service) ProbeToolServerAs(ctx context.Context, env *model.Environment, ts *model.ToolServer, grant *model.OAuthGrant) (status string, reason string, tools []model.ToolSnapshot) {
	return s.probe(ctx, env, ts, grant)
}

func (s *Service) probe(ctx context.Context, env *model.Environment, ts *model.ToolServer, grant *model.OAuthGrant) (status string, reason string, tools []model.ToolSnapshot) {
	var net connectors.Dialer = s.Guard
	if ts.IsViaMachine() {
		d, reason := s.machineNet(ctx, env, ts)
		if d == nil {
			return s.probeViaMachine(ctx, ts, reason)
		}
		net = d
	}
	if ts.Personal() && grant == nil {
		g, err := s.Store.LatestPersonalGrant(ctx, ts.ID)
		if err != nil {
			return s.awaitPeople(ctx, ts)
		}
		grant = g
	}
	if ts.IsConnector() {
		return s.probeConnector(ctx, env, ts, net, grant)
	}
	m, err := s.materialWith(ctx, env, ts, grant)
	if err != nil {
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusUnreachable, err.Error())
		return model.ToolStatusUnreachable, err.Error(), nil
	}
	headerFn := func(hctx context.Context) (map[string]string, error) {
		h, _, err := s.Creds.Headers(hctx, env, m)
		return h, err
	}
	if ts.AuthMode != model.AuthNone {
		if _, _, err := s.Creds.Headers(ctx, env, m); err != nil {
			if errors.Is(err, creds.ErrCredentialUnavailable) {
				// The provider's token endpoint failed for a reason that
				// passes: the authorization is fine, the status stays.
				return model.ToolStatusUnreachable, credentialUnavailable, nil
			}
			reason := "credential unavailable: " + err.Error()
			if !ts.Personal() {
				_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, reason)
			}
			return model.ToolStatusNeedsAuth, reason, nil
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	spec := upstream.Spec{URL: ts.URL, Transport: ts.Transport, Headers: headerFn, Timeout: 20 * time.Second}
	if ts.IsViaMachine() {
		spec.Net = net
	}
	tools, status, reason = s.Dialer.Probe(pctx, spec)
	switch {
	case status == model.ToolStatusOK:
		// "ok" means the server answered tools/list. When no credential was
		// configured, say so if the tools themselves hint at one.
		if ts.AuthMode == model.AuthNone {
			reason = upstream.CredentialHint(tools)
		}
		_ = s.Store.SetToolServerProbe(ctx, ts.ID, status, reason, tools)
		if ts.SecretID != nil {
			_ = s.Store.TouchSecrets(ctx, []string{*ts.SecretID})
		}
	case ts.Personal() && status == model.ToolStatusNeedsAuth:
		// One person's authorization was refused; the server is fine.
		_ = s.Store.SetGrantStatus(ctx, grant.ID, "expired", reason)
	default:
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, status, reason)
	}
	return status, reason, tools
}

// awaitPeople records a personal server nobody has authorized yet (or whose
// authorizations all lapsed): a connector's tools are known without one.
func (s *Service) awaitPeople(ctx context.Context, ts *model.ToolServer) (string, string, []model.ToolSnapshot) {
	var tools []model.ToolSnapshot
	if ts.IsConnector() {
		if c, ok := connectors.Get(*ts.Connector); ok {
			if cfg, err := c.Validate(connectors.Config(ts.ConnectorOptions())); err == nil {
				tools = c.Tools(cfg)
			}
		}
	}
	if len(tools) > 0 {
		_ = s.Store.SetToolServerProbe(ctx, ts.ID, model.ToolStatusNeedsAuth, reasonEachPerson, tools)
	} else {
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, reasonEachPerson)
	}
	return model.ToolStatusNeedsAuth, reasonEachPerson, tools
}

// machineNet returns the relay dialer to reach a server through its
// machine, or nil with the reason the tunnel cannot be used right now
// (Connect disabled here, machine disabled or offline).
func (s *Service) machineNet(ctx context.Context, env *model.Environment, ts *model.ToolServer) (connectors.Dialer, string) {
	if ts.MachineID == nil {
		return nil, "no machine"
	}
	name := "the machine"
	m, err := s.Store.MachineByIDAny(ctx, *ts.MachineID)
	if err == nil {
		name = "machine " + m.Name
	}
	if !s.Cfg.ConnectEnabled() {
		return nil, "reached through " + name + "; Exorails Connect is not enabled on this deployment"
	}
	if m != nil && m.Status != model.MachineStatusActive {
		return nil, name + " is disabled"
	}
	if s.Redis != nil {
		if n, err := s.Redis.Exists(ctx, OnlineKey(*ts.MachineID)).Result(); err == nil && n == 0 {
			return nil, name + " is offline"
		}
	}
	return xconnect.NewRelayDialer(s.Cfg.RelayInternalURL, s.Cfg.RelaySharedSecret, *ts.MachineID, env.ID), ""
}

// probeViaMachine records a server reached through a Connect machine whose
// tunnel is not usable right now: it is kept with status unknown and the
// reason (connectors still expose their static tool list) and is verified
// on the next probe or the first call through the tunnel.
func (s *Service) probeViaMachine(ctx context.Context, ts *model.ToolServer, reason string) (string, string, []model.ToolSnapshot) {
	var tools []model.ToolSnapshot
	if ts.IsConnector() {
		if c, ok := connectors.Get(*ts.Connector); ok {
			if cfg, err := c.Validate(connectors.Config(ts.ConnectorOptions())); err == nil {
				tools = c.Tools(cfg)
			}
		}
	}
	if len(tools) > 0 {
		_ = s.Store.SetToolServerProbe(ctx, ts.ID, model.ToolStatusUnknown, reason, tools)
	} else {
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusUnknown, reason)
	}
	return model.ToolStatusUnknown, reason, tools
}

// validatePrivateURL accepts an http(s) URL with a host, without the SSRF
// guard: targets behind a machine are private by design.
func validatePrivateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("scheme must be http or https")
	}
	if u.Hostname() == "" {
		return errors.New("host is missing")
	}
	return nil
}

// probeConnector opens the customer's system with the vaulted credential,
// records what the connection taught us (host key fingerprint, version)
// and refreshes the tool list for the current options.
func (s *Service) probeConnector(ctx context.Context, env *model.Environment, ts *model.ToolServer, net connectors.Dialer, grant *model.OAuthGrant) (string, string, []model.ToolSnapshot) {
	c, ok := connectors.Get(deref(ts.Connector))
	if !ok {
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusUnreachable, "unknown connector")
		return model.ToolStatusUnreachable, "unknown connector", nil
	}
	cfg, err := c.Validate(connectors.Config(ts.ConnectorOptions()))
	if err != nil {
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusUnreachable, err.Error())
		return model.ToolStatusUnreachable, err.Error(), nil
	}
	var value []byte
	switch {
	case ts.AuthMode == model.AuthOAuth:
		// A SaaS connector: the live access token of the grant.
		m, _ := s.materialWith(ctx, env, ts, grant)
		tok, err := s.Creds.AccessToken(ctx, env, m)
		if err != nil {
			if errors.Is(err, creds.ErrCredentialUnavailable) {
				// A refresh that failed for a reason that passes (a deploy,
				// a provider outage) is not a lapsed authorization.
				return model.ToolStatusUnreachable, credentialUnavailable, nil
			}
			reason := "authorize this source to connect it"
			if errors.Is(err, creds.ErrGrantExpired) {
				reason = "authorization expired; authorize this source again"
			} else if !errors.Is(err, creds.ErrNotAuthorized) {
				reason = "credential unavailable: " + err.Error()
			}
			if !ts.Personal() {
				_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, reason)
			}
			return model.ToolStatusNeedsAuth, reason, nil
		}
		value = []byte(tok)
		defer vault.Zero(value)
	case ts.SecretID != nil:
		secret, _ := s.Store.SecretByID(ctx, env.ID, *ts.SecretID)
		v, err := s.Creds.SecretValue(env, secret)
		if err != nil {
			reason := "credential unavailable: " + err.Error()
			_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, reason)
			return model.ToolStatusNeedsAuth, reason, nil
		}
		value = v
		defer vault.Zero(value)
	}
	pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	sess, err := c.Open(pctx, net, cfg, value)
	if err != nil {
		return s.connectorFailed(ctx, ts, grant, err)
	}
	defer sess.Close()
	if err := sess.Ping(pctx); err != nil {
		return s.connectorFailed(ctx, ts, grant, err)
	}
	// The row as it is now: this probe ran on a copy, and the source may
	// have changed meanwhile.
	fresh, err := s.Store.ToolServerByID(ctx, env.ID, ts.ID)
	if err != nil {
		return model.ToolStatusUnknown, "the source was removed while it was probed", nil
	}
	if fresh.GrantMode != ts.GrantMode {
		// It switched between one shared account and each person's own:
		// what this probe learnt is about accounts no longer used (a switch
		// to personal forgets the shared account's address on purpose).
		return model.ToolStatusUnknown, "the source changed while it was probed; probe it again", nil
	}
	if ts.Personal() {
		// What the provider says about a person's account is theirs: it is
		// kept on their grant, not on the source everyone sees.
		if acct, _ := sess.Facts()["account"].(string); acct != "" {
			_ = s.Store.SetGrantAccount(ctx, grant.ID, acct)
		}
	} else if facts := sess.Facts(); len(facts) > 0 {
		// Merged into the stored options rather than written back from this
		// copy, which may be stale.
		_ = s.Store.MergeConnectorConfig(ctx, env.ID, ts.ID, facts)
		for k, v := range facts {
			cfg[k] = v
		}
	}
	tools := c.Tools(cfg)
	_ = s.Store.SetToolServerProbe(ctx, ts.ID, model.ToolStatusOK, "", tools)
	if ts.SecretID != nil {
		_ = s.Store.TouchSecrets(ctx, []string{*ts.SecretID})
	}
	return model.ToolStatusOK, "", tools
}

// credentialUnavailable is the reason a probe gives when the authorization
// could not be used for a reason that passes.
const credentialUnavailable = "the authorization could not be used right now; try again in a moment"

// connectorFailed records why a connector could not be opened or pinged. A
// refused credential marks the source needs_auth (one person's account on
// a personal source); a rate limit leaves the status alone: the source
// works, it must wait.
func (s *Service) connectorFailed(ctx context.Context, ts *model.ToolServer, grant *model.OAuthGrant, err error) (string, string, []model.ToolSnapshot) {
	reason := err.Error()
	if connectors.IsRateLimited(err) {
		return model.ToolStatusUnreachable, reason, nil
	}
	status := model.ToolStatusUnreachable
	if connectors.IsKind(err, connectors.ErrKindAuth) || strings.Contains(strings.ToLower(reason), "authentication") {
		status = model.ToolStatusNeedsAuth
	}
	if ts.Personal() && status == model.ToolStatusNeedsAuth && grant != nil {
		// One person's account was refused; the source is fine.
		_ = s.Store.SetGrantStatus(ctx, grant.ID, "expired", reason)
		return status, reason, nil
	}
	_ = s.Store.SetToolServerStatus(ctx, ts.ID, status, reason)
	return status, reason, nil
}

// UpdateConnectorConfig changes the options of a connector server (read-only
// flag, limits, allowed commands) and re-probes it.
func (s *Service) UpdateConnectorConfig(ctx context.Context, env *model.Environment, ts *model.ToolServer, opts map[string]any, actor, ip string) (*model.ToolServer, error) {
	if !ts.IsConnector() {
		return nil, Fail(400, "not_connector", "This server is not a connector.")
	}
	c, _ := connectors.Get(*ts.Connector)
	merged := ts.ConnectorOptions()
	for k, v := range opts {
		merged[k] = v
	}
	// "scoped" limited a document source to a knowledge index that no
	// longer exists: neither a request nor a stored row brings it back.
	delete(merged, "scoped")
	cfg, err := c.Validate(connectors.Config(merged))
	if err != nil {
		return nil, FieldError("connectorConfig", err.Error())
	}
	b, _ := json.Marshal(cfg)
	if err := s.Store.SetConnectorConfig(ctx, env.ID, ts.ID, b); err != nil {
		return nil, err
	}
	fresh, err := s.Store.ToolServerByID(ctx, env.ID, ts.ID)
	if err != nil {
		return nil, err
	}
	s.ProbeToolServer(ctx, env, fresh)
	if oc, ok := c.(connectors.OAuthConnector); ok && fresh.AuthMode == model.AuthOAuth && !fresh.Personal() {
		// Turning read-only off needs the write scopes: the grant in hand
		// still reads, but the new tools need a new authorization. On a
		// personal source each person is asked when they next connect.
		if g, err := s.Store.GrantByToolServer(ctx, ts.ID); err == nil && g.Status == "active" && !connectors.ScopesCover(g.Scopes, oc.OAuth(cfg).Scopes) {
			_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, "authorize again to grant the new permissions")
		}
	}
	_ = s.Store.BumpEnvConfig(ctx, env.ID)
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "tool.update", "tool_server", ts.ID, map[string]any{"connectorConfig": cfg}, ip)
	return s.Store.ToolServerByID(ctx, env.ID, ts.ID)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// PlanLimitsFor is a convenience for handlers.
func (s *Service) PlanLimitsFor(ctx context.Context, org *model.Org) plans.Limits {
	l, _ := s.Limits(ctx, org)
	return l
}

// firstNonEmpty returns the first value that is not blank.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
