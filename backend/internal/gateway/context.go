// Package gateway serves one MCP endpoint per environment URL: it resolves
// the token, aggregates the environment's upstream tools into a single MCP
// server, proxies calls with the vault credentials injected, enforces plan
// limits and writes the call log.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/store"
)

// Resolution errors.
var (
	ErrUnauthorized = errors.New("unknown or revoked token")
	ErrExpired      = errors.New("environment URL expired")
	ErrSuspended    = errors.New("environment suspended")
	ErrOrgSuspended = errors.New("organization suspended")
)

// ServerCtx is one upstream server of the environment with its credential
// material (ciphertext only; decryption happens per call).
type ServerCtx struct {
	Server model.ToolServer  `json:"server"`
	Secret *model.Secret     `json:"secret,omitempty"`
	Extra  []model.Secret    `json:"extra,omitempty"` // secrets referenced by header templates
	Grant  *model.OAuthGrant `json:"grant,omitempty"`
}

// EnvContext is everything the gateway needs to serve one token.
type EnvContext struct {
	Key     model.EnvironmentKey `json:"key"`
	Env     model.Environment    `json:"env"`
	Org     model.Org            `json:"org"`
	Limits  plans.Limits         `json:"limits"`
	Servers []ServerCtx          `json:"servers"`
	// Skills are the procedures the agent may load; not secrets, cached whole.
	Skills  []model.EnvSkill          `json:"skills,omitempty"`
	Browser *model.EnvBrowserSettings `json:"browser,omitempty"`
	// Version changes whenever the served configuration changes.
	Version string `json:"version"`
}

// envConfig is the token-independent part, cached per environment.
type envConfig struct {
	Env     model.Environment `json:"env"`
	Org     model.Org         `json:"org"`
	Limits  plans.Limits      `json:"limits"`
	Servers []ServerCtx       `json:"servers"`
	Skills  []model.EnvSkill          `json:"skills,omitempty"`
	Browser *model.EnvBrowserSettings `json:"browser,omitempty"`
	Version string            `json:"version"`
}

// ExpiredError is a key past its expires_at; it matches ErrExpired.
type ExpiredError struct{ At time.Time }

func (e *ExpiredError) Error() string {
	return "environment URL expired on " + e.At.UTC().Format("2 January 2006")
}

func (e *ExpiredError) Is(target error) bool { return target == ErrExpired }

// expiredMessage tells an agent its URL is over, naming the day when the
// resolver knows it. It reads the date off the error rather than reshaping
// its text, so the wording of one cannot silently break the other.
func (g *Gateway) expiredMessage(err error) string {
	var e *ExpiredError
	if errors.As(err, &e) {
		return "This URL expired on " + e.At.UTC().Format("2 January 2006") + " (UTC). Open the dashboard at " + g.appURL + " to get the current one."
	}
	return "This URL expired. Open the dashboard at " + g.appURL + " to get the current one."
}

// Resolver turns (slug, token) into an EnvContext with three cache levels.
type Resolver struct {
	store      *store.Store
	rdb        *redis.Client
	selfHosted bool

	mu     sync.Mutex
	keys   map[string]*localEntry // token hash -> key + env id
	envs   map[string]*localEnv   // env id -> config
	ttl    time.Duration
	maxLen int
}

type localEntry struct {
	key   model.EnvironmentKey
	envID string
	exp   time.Time
}

type localEnv struct {
	cfg *envConfig
	exp time.Time
}

// NewResolver builds a resolver with a short local TTL.
func NewResolver(st *store.Store, rdb *redis.Client) *Resolver {
	return &Resolver{store: st, rdb: rdb, keys: map[string]*localEntry{}, envs: map[string]*localEnv{}, ttl: 15 * time.Second, maxLen: 50000}
}

// Resolve authenticates a token for a slug.
func (r *Resolver) Resolve(ctx context.Context, publicID, token string) (*EnvContext, error) {
	if len(token) < 10 {
		return nil, ErrUnauthorized
	}
	hash := ids.Hash(token)
	key, err := r.key(ctx, hash)
	if err != nil {
		return nil, err
	}
	if key.RevokedAt != nil {
		return nil, ErrUnauthorized
	}
	if key.ExpiresAt != nil && key.ExpiresAt.Before(time.Now()) {
		return nil, &ExpiredError{At: *key.ExpiresAt}
	}
	cfg, err := r.env(ctx, key.EnvID)
	if err != nil {
		return nil, err
	}
	if cfg.Env.PublicID != publicID || cfg.Env.DeletedAt != nil {
		return nil, ErrUnauthorized
	}
	if cfg.Env.SuspendedAt != nil {
		return nil, fmt.Errorf("%w: %s", ErrSuspended, deref(cfg.Env.SuspendedReason))
	}
	if cfg.Org.PlanState == model.PlanStateSuspended {
		return nil, ErrOrgSuspended
	}
	return &EnvContext{Key: *key, Env: cfg.Env, Org: cfg.Org, Limits: cfg.Limits, Servers: cfg.Servers, Skills: cfg.Skills, Browser: cfg.Browser, Version: cfg.Version}, nil
}

func (r *Resolver) key(ctx context.Context, hash string) (*model.EnvironmentKey, error) {
	now := time.Now()
	r.mu.Lock()
	if e, ok := r.keys[hash]; ok && e.exp.After(now) {
		k := e.key
		r.mu.Unlock()
		return &k, nil
	}
	r.mu.Unlock()

	// Redis: hash -> key JSON.
	if r.rdb != nil {
		if b, err := r.rdb.Get(ctx, "envkey:"+hash).Bytes(); err == nil {
			var k model.EnvironmentKey
			if json.Unmarshal(b, &k) == nil {
				r.remember(hash, &k)
				return &k, nil
			}
		}
	}
	k, err := r.store.EnvKeyByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	if r.rdb != nil && k.RevokedAt == nil {
		if b, err := json.Marshal(k); err == nil {
			r.rdb.Set(ctx, "envkey:"+hash, b, 5*time.Minute)
		}
	}
	r.remember(hash, k)
	return k, nil
}

func (r *Resolver) remember(hash string, k *model.EnvironmentKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.keys) > r.maxLen {
		r.keys = map[string]*localEntry{}
	}
	r.keys[hash] = &localEntry{key: *k, envID: k.EnvID, exp: time.Now().Add(r.ttl)}
}

func (r *Resolver) env(ctx context.Context, envID string) (*envConfig, error) {
	now := time.Now()
	r.mu.Lock()
	if e, ok := r.envs[envID]; ok && e.exp.After(now) {
		r.mu.Unlock()
		return e.cfg, nil
	}
	r.mu.Unlock()

	if r.rdb != nil {
		if b, err := r.rdb.Get(ctx, "envcfg:"+envID).Bytes(); err == nil {
			var c envConfig
			if json.Unmarshal(b, &c) == nil && r.hydrate(ctx, &c) == nil {
				r.rememberEnv(envID, &c)
				return &c, nil
			}
		}
	}
	c, err := r.load(ctx, envID)
	if err != nil {
		return nil, err
	}
	if r.rdb != nil {
		if b, err := json.Marshal(c); err == nil {
			r.rdb.Set(ctx, "envcfg:"+envID, b, 5*time.Minute)
		}
	}
	r.rememberEnv(envID, c)
	return c, nil
}

func (r *Resolver) rememberEnv(envID string, c *envConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.envs) > r.maxLen {
		r.envs = map[string]*localEnv{}
	}
	r.envs[envID] = &localEnv{cfg: c, exp: time.Now().Add(r.ttl)}
}

// hydrate refills the credential material of a configuration that came back
// from Redis.
//
// The model types hide their crypto material from JSON so that no handler
// can ever return it: the wrapped environment key, the ciphertext of every
// secret, and the encrypted token set of every OAuth grant. That protection
// applies to this cache too, which serializes the same structs, so what
// comes back carries the shape of the configuration and none of its keys.
// Reading them here keeps them in the database, where they belong, and out
// of a second store. Cache what the agent may see; read what it may not.
func (r *Resolver) hydrate(ctx context.Context, c *envConfig) error {
	env, err := r.store.EnvironmentByIDAdmin(ctx, c.Env.ID)
	if err != nil {
		return err
	}
	c.Env.DEKWrapped, c.Env.KeyVersion = env.DEKWrapped, env.KeyVersion

	secrets, err := r.store.SecretsByEnv(ctx, c.Env.ID)
	if err != nil {
		return err
	}
	cipherByID := make(map[string][]byte, len(secrets))
	for _, s := range secrets {
		cipherByID[s.ID] = s.Ciphertext
	}
	var grants map[string]model.OAuthGrant
	for i := range c.Servers {
		sc := &c.Servers[i]
		if sc.Secret != nil {
			sc.Secret.Ciphertext = cipherByID[sc.Secret.ID]
		}
		for j := range sc.Extra {
			sc.Extra[j].Ciphertext = cipherByID[sc.Extra[j].ID]
		}
		if sc.Grant == nil {
			continue
		}
		if grants == nil {
			list, err := r.store.GrantsByEnv(ctx, c.Env.ID)
			if err != nil {
				return err
			}
			grants = make(map[string]model.OAuthGrant, len(list))
			for _, g := range list {
				grants[g.ToolServerID] = g
			}
		}
		g, ok := grants[sc.Server.ID]
		if !ok {
			return errors.New("gateway: grant vanished while cached")
		}
		sc.Grant = &g
	}
	return nil
}

// load assembles the environment configuration from the database.
func (r *Resolver) load(ctx context.Context, envID string) (*envConfig, error) {
	env, err := r.store.EnvironmentByIDAdmin(ctx, envID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	org, err := r.store.OrgByID(ctx, env.OrgID)
	if err != nil {
		return nil, ErrUnauthorized
	}
	plan, err := r.store.Plan(ctx, org.PlanCode)
	if err != nil {
		return nil, err
	}
	overrides, err := r.store.LimitOverrides(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	seats, _ := r.store.CountMembers(ctx, org.ID)
	var limits plans.Limits
	if r.selfHosted {
		limits = plans.SelfHostedLimits(*org, seats)
	} else {
		limits = plans.Effective(*plan, *org, overrides, seats)
	}

	servers, err := r.store.ToolServersByEnv(ctx, envID)
	if err != nil {
		return nil, err
	}
	secrets, err := r.store.SecretsByEnv(ctx, envID)
	if err != nil {
		return nil, err
	}
	byID := map[string]model.Secret{}
	byName := map[string]model.Secret{}
	for _, s := range secrets {
		byID[s.ID] = s
		byName[s.Name] = s
	}
	cfg := &envConfig{Env: *env, Org: *org, Limits: limits}
	for _, ts := range servers {
		sc := ServerCtx{Server: ts}
		if ts.SecretID != nil {
			if s, ok := byID[*ts.SecretID]; ok {
				sc.Secret = &s
			}
		}
		for _, h := range ts.ExtraHeaders() {
			for _, name := range secretRefs(h.Value) {
				if s, ok := byName[name]; ok {
					sc.Extra = append(sc.Extra, s)
				}
			}
		}
		if ts.AuthMode == model.AuthOAuth {
			if g, err := r.store.GrantByToolServer(ctx, ts.ID); err == nil {
				sc.Grant = g
			}
		}
		cfg.Servers = append(cfg.Servers, sc)
	}
	if sk, err := r.store.SkillsByEnv(ctx, envID); err == nil {
		cfg.Skills = sk
	}
	if br, err := r.store.EnvBrowserSettings(ctx, envID); err == nil {
		cfg.Browser = br
	}
	brVer := ""
	if cfg.Browser != nil && cfg.Browser.Enabled {
		brVer = ":br=" + cfg.Browser.Mode + ":" + cfg.Browser.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	cfg.Version = env.ID + ":" + strconv.FormatInt(env.ConfigVersion, 10) + ":" + org.UpdatedAt.UTC().Format(time.RFC3339Nano) + ":" + plan.UpdatedAt.UTC().Format(time.RFC3339Nano) + brVer
	return cfg, nil
}

// Invalidate handles a pub/sub message ("env:<id>" or "token:<hash>").
func (r *Resolver) Invalidate(msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case len(msg) > 4 && msg[:4] == "env:":
		id := msg[4:]
		delete(r.envs, id)
		for h, e := range r.keys {
			if e.envID == id {
				delete(r.keys, h)
			}
		}
	case len(msg) > 6 && msg[:6] == "token:":
		delete(r.keys, msg[6:])
	case msg == "all":
		r.envs = map[string]*localEnv{}
		r.keys = map[string]*localEntry{}
	}
}

// InvalidateEnv is called by the API after any change: clears Redis and
// notifies every replica.
func InvalidateEnv(ctx context.Context, rdb *redis.Client, envID string) {
	if rdb == nil {
		return
	}
	rdb.Del(ctx, "envcfg:"+envID)
	_ = cache.Publish(ctx, rdb, "env:"+envID)
}

// InvalidateToken drops one token from every cache (rotation, revocation).
func InvalidateToken(ctx context.Context, rdb *redis.Client, tokenHash string) {
	if rdb == nil {
		return
	}
	rdb.Del(ctx, "envkey:"+tokenHash)
	_ = cache.Publish(ctx, rdb, "token:"+tokenHash)
}

// InvalidateOrg refreshes every environment of an org (plan or cap change).
func InvalidateOrg(ctx context.Context, st *store.Store, rdb *redis.Client, orgID string) {
	envs, err := st.EnvironmentsByOrg(ctx, orgID)
	if err != nil {
		return
	}
	for _, e := range envs {
		InvalidateEnv(ctx, rdb, e.ID)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
