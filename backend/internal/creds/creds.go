// Package creds resolves the credentials of an upstream server for one
// request: it unwraps the environment key, decrypts the secret(s) referenced
// by the server configuration and, for OAuth servers, refreshes the access
// token when needed. Nothing here caches a plaintext secret.
package creds

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// ErrGrantExpired is returned when an OAuth grant can no longer be used.
var ErrGrantExpired = errors.New("authorization expired")

// ErrNotAuthorized is returned when an OAuth server has no grant yet.
var ErrNotAuthorized = errors.New("not authorized yet")

// ErrCredentialUnavailable is returned when a token could not be refreshed
// for a reason that may pass: the provider is down or throttling, the
// network failed, the request was cancelled. The grant stays active; only a
// permanent refusal of the token endpoint expires it (ErrGrantExpired).
var ErrCredentialUnavailable = errors.New("credential temporarily unavailable")

var secretRefRe = regexp.MustCompile(`\{\{\s*secret:([A-Z0-9_]+)\s*\}\}`)

// SecretRefs lists the secret names referenced by a header template.
func SecretRefs(tpl string) []string {
	var out []string
	for _, m := range secretRefRe.FindAllStringSubmatch(tpl, -1) {
		out = append(out, m[1])
	}
	return out
}

// Material is the ciphertext material of one server.
type Material struct {
	Server model.ToolServer
	Secret *model.Secret
	Extra  []model.Secret
	Grant  *model.OAuthGrant
}

// Resolver decrypts credentials on demand.
type Resolver struct {
	Vault *vault.Vault
	Guard *netguard.Guard
	Store *store.Store
	Redis *redis.Client

	mu   sync.Mutex
	deks map[string]dekEntry
	// refresh serializes the OAuth refresh of one grant, keyed by grant id.
	refresh map[string]*sync.Mutex
	// OnGrantExpired is called (once per failure) when a refresh fails.
	OnGrantExpired func(grant *model.OAuthGrant, reason string)
	// OnInvalidate is called after the grant row changed.
	OnInvalidate func(envID string)
}

type dekEntry struct {
	dek     []byte
	version int
	exp     time.Time
}

// New builds a resolver.
func New(v *vault.Vault, g *netguard.Guard, st *store.Store, rdb *redis.Client) *Resolver {
	return &Resolver{Vault: v, Guard: g, Store: st, Redis: rdb, deks: map[string]dekEntry{}}
}

// DEK returns the unwrapped key of an environment (cached for an hour).
// Each caller gets its own copy: Forget zeroes the cached one, and a key
// still in use by a request must not change under it.
//
// The wrapped key and its version are hidden from JSON (model.Environment),
// so an environment that reached the caller through the gateway's Redis
// cache arrives with neither. Read the row back rather than fail: the only
// alternative is to keep the wrapped key in a second store, and it is meant
// to live in exactly one. A KEK rotation rewraps the same DEK, so a cached
// key stays correct across it; a new DEK arrives with Forget.
func (r *Resolver) DEK(env *model.Environment) ([]byte, error) {
	wrapped, version := env.DEKWrapped, env.KeyVersion
	r.mu.Lock()
	if e, ok := r.deks[env.ID]; ok && e.exp.After(time.Now()) && (version == 0 || e.version == version) {
		dek := append([]byte(nil), e.dek...)
		r.mu.Unlock()
		return dek, nil
	}
	r.mu.Unlock()
	if len(wrapped) == 0 || version == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		row, err := r.Store.EnvironmentByIDAdmin(ctx, env.ID)
		if err != nil {
			return nil, err
		}
		wrapped, version = row.DEKWrapped, row.KeyVersion
	}
	dek, err := r.Vault.UnwrapDEK(env.ID, wrapped, version)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if len(r.deks) > 20000 {
		for k, e := range r.deks {
			vault.Zero(e.dek)
			delete(r.deks, k)
		}
	}
	r.deks[env.ID] = dekEntry{dek: dek, version: version, exp: time.Now().Add(time.Hour)}
	r.mu.Unlock()
	return append([]byte(nil), dek...), nil
}

// Forget drops a cached environment key.
func (r *Resolver) Forget(envID string) {
	r.mu.Lock()
	if e, ok := r.deks[envID]; ok {
		vault.Zero(e.dek)
		delete(r.deks, envID)
	}
	r.mu.Unlock()
}

// SecretValue decrypts one secret of an environment (connectors: the
// connection string or credentials). The caller zeroes the buffer.
func (r *Resolver) SecretValue(env *model.Environment, s *model.Secret) ([]byte, error) {
	if s == nil {
		return nil, errors.New("no secret attached")
	}
	dek, err := r.DEK(env)
	if err != nil {
		return nil, fmt.Errorf("vault: %w", err)
	}
	return vault.DecryptSecret(dek, env.ID, s.Name, s.Ciphertext)
}

// Headers returns the HTTP headers for one upstream request and the raw
// secret values that were injected (for redaction). Values are ephemeral.
func (r *Resolver) Headers(ctx context.Context, env *model.Environment, m *Material) (map[string]string, []string, error) {
	dek, err := r.DEK(env)
	if err != nil {
		return nil, nil, fmt.Errorf("vault: %w", err)
	}
	headers := map[string]string{}
	var values []string
	decrypt := func(s *model.Secret) (string, error) {
		pt, err := vault.DecryptSecret(dek, env.ID, s.Name, s.Ciphertext)
		if err != nil {
			return "", err
		}
		v := string(pt)
		vault.Zero(pt)
		values = append(values, v)
		return v, nil
	}
	switch m.Server.AuthMode {
	case model.AuthBearer:
		if m.Secret == nil {
			return nil, nil, errors.New("no secret attached")
		}
		v, err := decrypt(m.Secret)
		if err != nil {
			return nil, nil, err
		}
		headers["Authorization"] = "Bearer " + v
	case model.AuthHeader:
		if m.Secret == nil {
			return nil, nil, errors.New("no secret attached")
		}
		v, err := decrypt(m.Secret)
		if err != nil {
			return nil, nil, err
		}
		name := m.Server.HeaderName
		if name == "" {
			name = "Authorization"
		}
		headers[name] = v
	case model.AuthOAuth:
		tok, err := r.accessToken(ctx, env, m, dek)
		if err != nil {
			return nil, nil, err
		}
		values = append(values, tok)
		headers["Authorization"] = "Bearer " + tok
	}
	byName := map[string]model.Secret{}
	for _, s := range m.Extra {
		byName[s.Name] = s
	}
	for _, h := range m.Server.ExtraHeaders() {
		var rerr error
		val := secretRefRe.ReplaceAllStringFunc(h.Value, func(match string) string {
			name := secretRefRe.FindStringSubmatch(match)[1]
			s, ok := byName[name]
			if !ok {
				rerr = fmt.Errorf("secret %s not found", name)
				return ""
			}
			v, err := decrypt(&s)
			if err != nil {
				rerr = err
				return ""
			}
			return v
		})
		if rerr != nil {
			return nil, nil, rerr
		}
		if h.Name != "" {
			headers[h.Name] = strings.TrimSpace(val)
		}
	}
	return headers, values, nil
}

// AccessToken returns the live access token of an OAuth grant, for the
// connectors that call a provider's API themselves (Gmail, Outlook…). The
// value is ephemeral: it goes into one session and nowhere else.
func (r *Resolver) AccessToken(ctx context.Context, env *model.Environment, m *Material) (string, error) {
	dek, err := r.DEK(env)
	if err != nil {
		return "", fmt.Errorf("vault: %w", err)
	}
	return r.accessToken(ctx, env, m, dek)
}

// ForceRefresh is AccessToken without the live-token shortcut, for a caller
// whose token the provider just refused (401) although it had not expired.
// It is serialized with every other refresh of the grant and reads the row
// first: when another process refreshed it meanwhile, that token is
// returned and the provider is not asked again.
func (r *Resolver) ForceRefresh(ctx context.Context, env *model.Environment, m *Material) (string, error) {
	dek, err := r.DEK(env)
	if err != nil {
		return "", fmt.Errorf("vault: %w", err)
	}
	return r.token(ctx, env, m, dek, true)
}

// liveToken returns the stored access token while it is still comfortably
// valid. The second result reports whether it may be used as is.
func (r *Resolver) liveToken(env *model.Environment, grant *model.OAuthGrant, dek []byte) (string, bool) {
	if len(grant.AccessTokenEnc) == 0 || (grant.ExpiresAt != nil && time.Until(*grant.ExpiresAt) <= 60*time.Second) {
		return "", false
	}
	pt, err := vault.DecryptSecret(dek, env.ID, grant.Label("access"), grant.AccessTokenEnc)
	if err != nil {
		return "", false
	}
	tok := string(pt)
	vault.Zero(pt)
	return tok, true
}

// refreshLock returns the mutex guarding one grant's refresh.
func (r *Resolver) refreshLock(grantID string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refresh == nil {
		r.refresh = map[string]*sync.Mutex{}
	}
	mu, ok := r.refresh[grantID]
	if !ok {
		mu = &sync.Mutex{}
		r.refresh[grantID] = mu
	}
	return mu
}

// accessToken returns a live OAuth access token, refreshing when close to
// expiry and persisting the new tokens.
//
// The grant handed in is a snapshot of a cached configuration, and the
// header function runs on every HTTP request of an upstream session. A
// provider that rotates its refresh token — OAuth 2.1 recommends it, and
// Stripe does it — kills the old one the moment the new pair is issued, so
// two requests a second apart would refresh twice and the second would be
// told its token is invalid. One refresh at a time per grant, and the row
// re-read inside the lock, because that row is the only shared truth.
func (r *Resolver) accessToken(ctx context.Context, env *model.Environment, m *Material, dek []byte) (string, error) {
	return r.token(ctx, env, m, dek, false)
}

// token returns a live access token; force skips the stored token unless
// another process replaced it since m was read.
func (r *Resolver) token(ctx context.Context, env *model.Environment, m *Material, dek []byte, force bool) (string, error) {
	grant := m.Grant
	if grant == nil || grant.Status == "pending" || len(grant.AccessTokenEnc) == 0 {
		return "", ErrNotAuthorized
	}
	if grant.Status == "revoked" || grant.Status == "expired" {
		return "", ErrGrantExpired
	}
	if !force {
		if tok, ok := r.liveToken(env, grant, dek); ok {
			return tok, nil
		}
	}

	mu := r.refreshLock(grant.ID)
	mu.Lock()
	defer mu.Unlock()
	if cur, err := r.Store.GrantByID(ctx, grant.ID); err == nil {
		if cur.Status == "revoked" || cur.Status == "expired" {
			return "", ErrGrantExpired
		}
		// Forced, the stored token is the one just refused, unless it is
		// no longer the one the caller held: then someone refreshed it.
		if !force || !bytes.Equal(cur.AccessTokenEnc, grant.AccessTokenEnc) {
			if tok, ok := r.liveToken(env, cur, dek); ok {
				return tok, nil
			}
		}
		grant = cur
	}

	if len(grant.RefreshTokenEnc) == 0 {
		reason := "access token expired and no refresh token was issued"
		if force {
			reason = "access token refused and no refresh token was issued"
		}
		r.expire(grant, reason)
		return "", ErrGrantExpired
	}
	rt, err := vault.DecryptSecret(dek, env.ID, grant.Label("refresh"), grant.RefreshTokenEnc)
	if err != nil {
		return "", err
	}
	defer vault.Zero(rt)
	kind, tokenAuth := grant.RegistrationInfo()
	reg := oauthclient.Registration{ClientID: grant.ClientID, Kind: kind, TokenAuth: tokenAuth}
	if len(grant.ClientSecretEnc) > 0 {
		if cs, err := vault.DecryptSecret(dek, env.ID, grant.Label("client"), grant.ClientSecretEnc); err == nil {
			reg.ClientSecret = string(cs)
			vault.Zero(cs)
		}
	}
	if kind == oauthclient.KindApp && r.Vault != nil {
		// Pre-registered apps are read live so a rotated secret applies.
		if app, err := r.Store.OAuthAppByIssuer(ctx, grant.AppIssuer()); err == nil {
			reg.ClientID, reg.TokenAuth, reg.ClientSecret = app.ClientID, app.TokenAuth, ""
			if len(app.ClientSecretEnc) > 0 {
				if sec, err := r.Vault.OpenSystem("oauth_app:"+app.ID, app.ClientSecretEnc); err == nil {
					reg.ClientSecret = string(sec)
				}
			}
		}
	}
	tok, err := oauthclient.Refresh(ctx, r.Guard, grant.AuthorizationServer, reg, string(rt), grant.Resource)
	if err != nil {
		// Another replica holds the same grant and may have rotated it while
		// this refresh was in flight. Killing an authorization is not
		// recoverable without the customer, so look at the row first: a token
		// set written since the one used here means the grant is alive and
		// this failure is the echo of someone else's success.
		if cur, cerr := r.Store.GrantByID(ctx, grant.ID); cerr == nil && !bytes.Equal(cur.RefreshTokenEnc, grant.RefreshTokenEnc) {
			if live, ok := r.liveToken(env, cur, dek); ok {
				return live, nil
			}
		}
		// Only the token endpoint saying the grant is dead expires it. A
		// deploy cancelling the request, a network error or a provider
		// outage must not cost the customer an authorization.
		if permanentRefusal(err) {
			r.expire(grant, "refresh failed: "+err.Error())
			return "", fmt.Errorf("%w: %v", ErrGrantExpired, err)
		}
		return "", fmt.Errorf("%w: %v", ErrCredentialUnavailable, err)
	}
	if err := r.StoreTokens(ctx, env, grant, dek, tok); err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

// permanentRefusal reports whether a refresh failed because the token
// endpoint refused the grant for good: an OAuth code that means the
// refresh token, the client or the consent is no longer valid, or a 400 or
// 401 without a code. Everything else (network and context errors, 5xx,
// 429, temporarily_unavailable, server_error, a discovery failure) may pass.
func permanentRefusal(err error) bool {
	var te *oauthclient.TokenError
	if !errors.As(err, &te) {
		return false
	}
	switch te.Code {
	case "invalid_grant", "invalid_client", "unauthorized_client", "invalid_scope",
		"interaction_required", "consent_required", "login_required", "access_denied",
		// The same refusals under their provider names: Slack answers
		// invalid_refresh_token, GitHub bad_refresh_token and
		// incorrect_client_credentials, each with a 200.
		"invalid_refresh_token", "bad_refresh_token", "incorrect_client_credentials":
		return true
	case "":
		return te.Status == 400 || te.Status == 401
	}
	return false
}

// StoreTokens encrypts and persists a token set on a grant.
func (r *Resolver) StoreTokens(ctx context.Context, env *model.Environment, grant *model.OAuthGrant, dek []byte, tok *oauthclient.Token) error {
	accessEnc, err := vault.EncryptSecret(dek, env.ID, grant.Label("access"), []byte(tok.AccessToken))
	if err != nil {
		return err
	}
	var refreshEnc []byte
	if tok.RefreshToken != "" {
		refreshEnc, _ = vault.EncryptSecret(dek, env.ID, grant.Label("refresh"), []byte(tok.RefreshToken))
	}
	var exp *time.Time
	if !tok.Expiry.IsZero() {
		e := tok.Expiry
		exp = &e
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Store.SetGrantTokens(sctx, grant.ID, accessEnc, refreshEnc, exp, "active", ""); err != nil {
		return err
	}
	// The shared grant is part of the environment's cached configuration;
	// a person's own is read on each call and needs no invalidation, which
	// would otherwise drop everyone's sessions at every person's refresh.
	if r.OnInvalidate != nil && grant.UserID == nil {
		r.OnInvalidate(env.ID)
	}
	return nil
}

func (r *Resolver) expire(grant *model.OAuthGrant, reason string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Store.SetGrantStatus(ctx, grant.ID, "expired", reason)
		if grant.UserID == nil {
			// One person's lapsed authorization is theirs to renew; the
			// source itself still works for everyone else.
			_ = r.Store.SetToolServerStatus(ctx, grant.ToolServerID, model.ToolStatusNeedsAuth, "authorization expired")
			if r.OnInvalidate != nil {
				r.OnInvalidate(grant.EnvID)
			}
		}
		if r.OnGrantExpired != nil {
			r.OnGrantExpired(grant, reason)
		}
	}()
}
