package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// CIMDPath is where the Client ID Metadata Document is served.
const CIMDPath = "/.well-known/oauth-client"

// UpstreamRedirectPath receives authorization codes from upstream servers.
const UpstreamRedirectPath = "/v1/oauth/upstream/callback"

// oauthAppAAD is the system-vault label of a pre-registered app secret.
func oauthAppAAD(appID string) string { return "oauth_app:" + appID }

// SealOAuthAppSecret encrypts an app secret under the system key.
func (s *Service) SealOAuthAppSecret(appID, secret string) ([]byte, error) {
	return s.Vault.SealSystem(oauthAppAAD(appID), []byte(secret))
}

// appRegistration turns a pre-registered app into a client registration.
func (s *Service) appRegistration(app *model.OAuthApp) *oauthclient.Registration {
	reg := &oauthclient.Registration{ClientID: app.ClientID, Kind: oauthclient.KindApp, TokenAuth: app.TokenAuth}
	if len(app.ClientSecretEnc) > 0 {
		if sec, err := s.Vault.OpenSystem(oauthAppAAD(app.ID), app.ClientSecretEnc); err == nil {
			reg.ClientSecret = string(sec)
		}
	}
	return reg
}

// staticOAuthApp looks up an admin-registered app for an issuer.
func (s *Service) staticOAuthApp(ctx context.Context) oauthclient.StaticLookup {
	return func(meta *oauthclient.ServerMeta) *oauthclient.Registration {
		if meta == nil {
			return nil
		}
		app, err := s.Store.OAuthAppByIssuer(ctx, meta.Issuer)
		if err != nil {
			return nil
		}
		return s.appRegistration(app)
	}
}

// grantRegistration rebuilds the client registration of a grant. Apps are
// re-read from the admin registry so a rotated secret applies immediately.
func (s *Service) grantRegistration(ctx context.Context, env *model.Environment, grant *model.OAuthGrant) oauthclient.Registration {
	kind, tokenAuth := grant.RegistrationInfo()
	reg := oauthclient.Registration{ClientID: grant.ClientID, Kind: kind, TokenAuth: tokenAuth}
	if kind == oauthclient.KindApp {
		if app, err := s.Store.OAuthAppByIssuer(ctx, grant.AppIssuer()); err == nil {
			return *s.appRegistration(app)
		}
	}
	if len(grant.ClientSecretEnc) > 0 {
		if dek, err := s.Creds.DEK(env); err == nil {
			if cs, err := vault.DecryptSecret(dek, env.ID, grant.Label("client"), grant.ClientSecretEnc); err == nil {
				reg.ClientSecret = string(cs)
			}
		}
	}
	return reg
}

// OAuthStart are the options of an authorization start.
type OAuthStart struct {
	// AnotherAccount asks the provider to let the person choose the
	// account (prompt=select_account) instead of suggesting the one the
	// source's index was built with (login_hint): "Use another account".
	// On a personal source it adds an account to the person's: a new
	// grant, the ones they have untouched.
	AnotherAccount bool
	// GrantID, on a personal source, is the person's account to authorize
	// again (an expired one); "" lets the start choose (personalTarget).
	GrantID string
}

// personalTarget is the person's grant an authorization on a personal
// source writes: the account named (GrantID), a grant being authorized
// that holds no token yet when another account is added, else the first
// that no longer works, else their first; nil for a new grant (their
// first account, or another one).
func personalTarget(grants []model.OAuthGrant, opt OAuthStart) (*model.OAuthGrant, error) {
	if opt.GrantID != "" {
		for i := range grants {
			if grants[i].ID == opt.GrantID {
				return &grants[i], nil
			}
		}
		return nil, Fail(404, "not_found", "This account is not connected here.")
	}
	if opt.AnotherAccount {
		for i := range grants {
			if len(grants[i].AccessTokenEnc) == 0 {
				return &grants[i], nil
			}
		}
		return nil, nil
	}
	for i := range grants {
		if grants[i].Status != "active" || len(grants[i].AccessTokenEnc) == 0 {
			return &grants[i], nil
		}
	}
	if len(grants) > 0 {
		return &grants[0], nil
	}
	return nil, nil
}

// StartUpstreamOAuth prepares the authorization of a tool server and returns
// the URL to send the user to. On a personal server the authorization is
// actor's own; returnTo is the console path they come back to (empty: the
// gateway's tools).
func (s *Service) StartUpstreamOAuth(ctx context.Context, env *model.Environment, ts *model.ToolServer, actor, returnTo string) (string, error) {
	return s.StartUpstreamOAuthWith(ctx, env, ts, actor, returnTo, OAuthStart{})
}

// StartUpstreamOAuthWith is StartUpstreamOAuth with options.
func (s *Service) StartUpstreamOAuthWith(ctx context.Context, env *model.Environment, ts *model.ToolServer, actor, returnTo string, opt OAuthStart) (string, error) {
	if ts.AuthMode != model.AuthOAuth {
		return "", Fail(400, "not_oauth", "This server does not use OAuth.")
	}
	personal := ts.Personal()
	var userID *string
	if personal {
		userID = &actor
	}
	redirect := s.Cfg.PublicAPIURL + UpstreamRedirectPath
	cimd := s.Cfg.PublicAPIURL + CIMDPath
	// A client registered earlier (dynamically, or the customer's own app)
	// is reused, by every person on a personal server.
	var existing *oauthclient.Registration
	if g, err := s.Store.RegistrationGrant(ctx, ts.ID); err == nil {
		if kind, _ := g.RegistrationInfo(); kind != oauthclient.KindApp {
			reg := s.grantRegistration(ctx, env, g)
			existing = &reg
		}
	}
	var started *oauthclient.Started
	var err error
	if ts.IsConnector() {
		// A SaaS connector authorizes at the provider itself (Google,
		// Microsoft), with the scopes its current options need.
		oc, ok := connectors.GetOAuth(*ts.Connector)
		if !ok {
			return "", Fail(400, "not_oauth", "This connector does not use OAuth.")
		}
		p := oc.OAuth(connectors.Config(ts.ConnectorOptions()))
		if opt.AnotherAccount {
			p.Params = withAccountChoice(p.Params)
		}
		apps := func(issuer string) *oauthclient.Registration {
			app, err := s.Store.OAuthAppByIssuer(ctx, issuer)
			if err != nil {
				return nil
			}
			return s.appRegistration(app)
		}
		started, err = oauthclient.StartProvider(ctx, s.Guard, oauthclient.Provider{Issuer: p.Issuer, AppIssuer: p.AppIssuer, Scopes: p.Scopes, Params: p.Params}, redirect, existing, apps)
	} else {
		started, err = oauthclient.Start(ctx, s.Guard, ts.URL, redirect, cimd, "Exorails", existing, s.staticOAuthApp(ctx))
	}
	if err != nil {
		var na *oauthclient.NeedsAppError
		if errors.As(err, &na) {
			_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, "this provider needs a registered OAuth app or a token")
			if ts.IsConnector() {
				return "", Fail(409, "oauth_needs_app", ts.Label+" is not enabled on this Exorails yet: no OAuth app is registered for its provider. Connect it with your own OAuth app credentials, or ask us to enable it.")
			}
			return "", Fail(409, "oauth_needs_app", "This provider does not register clients automatically. Use a personal token or API key for this server, or your own OAuth app credentials.")
		}
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, "authorization could not start: "+err.Error())
		return "", Fail(502, "oauth_discovery", "Could not start the authorization: "+err.Error())
	}
	dek, err := s.Creds.DEK(env)
	if err != nil {
		return "", err
	}
	grant := &model.OAuthGrant{ToolServerID: ts.ID, EnvID: env.ID, UserID: userID}
	verifierEnc, err := vault.EncryptSecret(dek, env.ID, grant.Label("pkce"), []byte(started.CodeVerifier))
	if err != nil {
		return "", err
	}
	var clientSecretEnc []byte
	if started.Registration.ClientSecret != "" && started.Registration.Kind != oauthclient.KindApp {
		clientSecretEnc, _ = vault.EncryptSecret(dek, env.ID, grant.Label("client"), []byte(started.Registration.ClientSecret))
	}
	metaMap := map[string]any{"kind": started.Registration.Kind, "token_auth": started.Registration.TokenAuth, "actor": actor, "started_at": time.Now().UTC()}
	if started.AppIssuer != "" && started.AppIssuer != started.AuthorizationServer {
		metaMap["app_issuer"] = started.AppIssuer
	}
	if returnTo != "" {
		metaMap["return_to"] = returnTo
	}
	var cur *model.OAuthGrant
	if personal {
		grants, lerr := s.Store.PersonalGrants(ctx, ts.ID, actor)
		if lerr != nil {
			return "", lerr
		}
		if cur, err = personalTarget(grants, opt); err != nil {
			return "", err
		}
		if cur == nil {
			err = store.ErrNotFound
		}
	} else {
		cur, err = s.Store.GrantByToolServer(ctx, ts.ID)
	}
	if err == nil && cur.Account() != "" {
		metaMap["account"] = cur.Account()
	}
	if err == nil && !personal && cur.AccountID() != "" {
		// The tokens kept meanwhile are still that account's.
		metaMap["account_id"] = cur.AccountID()
	}
	if err == nil && !personal && cur.Actor() != "" && cur.Actor() != actor {
		// Someone else's shared authorization stays theirs until this flow
		// completes (FinishUpstreamOAuth promotes the starter): starting
		// one, and leaving it, must not hand their account to the starter.
		metaMap["actor"], metaMap["pending_actor"] = cur.Actor(), actor
	}
	meta, _ := json.Marshal(metaMap)
	state := ids.Hash(started.State)
	grant.Resource, grant.AuthorizationServer, grant.ClientID, grant.ClientSecretEnc, grant.ClientMetadata = started.Resource, started.AuthorizationServer, started.Registration.ClientID, clientSecretEnc, meta
	grant.Scopes, grant.Status, grant.StateHash, grant.PKCEVerifierEnc = started.Scopes, "pending", &state, verifierEnc
	if cur != nil {
		grant.ID = cur.ID
		grant.AccessTokenEnc, grant.RefreshTokenEnc, grant.ExpiresAt = cur.AccessTokenEnc, cur.RefreshTokenEnc, cur.ExpiresAt
		if cur.Status == "active" {
			grant.Status = "active" // re-authorizing keeps the old grant usable meanwhile
		}
	}
	if err := s.Store.UpsertGrant(ctx, grant); err != nil {
		return "", err
	}
	return started.AuthorizeURL, nil
}

// SetCustomOAuthClient stores the customer's own OAuth app credentials for a
// server (providers without dynamic registration, like GitHub or Slack).
func (s *Service) SetCustomOAuthClient(ctx context.Context, env *model.Environment, ts *model.ToolServer, clientID, clientSecret, tokenAuth string) error {
	dek, err := s.Creds.DEK(env)
	if err != nil {
		return err
	}
	var secretEnc []byte
	if clientSecret != "" {
		// The registration lives on the shared row, personal server or not.
		label := (&model.OAuthGrant{ToolServerID: ts.ID}).Label("client")
		if secretEnc, err = vault.EncryptSecret(dek, env.ID, label, []byte(clientSecret)); err != nil {
			return err
		}
	}
	if tokenAuth == "" {
		tokenAuth = oauthclient.TokenAuthPost
	}
	meta, _ := json.Marshal(map[string]any{"kind": oauthclient.KindCustom, "token_auth": tokenAuth})
	grant := &model.OAuthGrant{ToolServerID: ts.ID, EnvID: env.ID, ClientID: clientID, ClientSecretEnc: secretEnc, ClientMetadata: meta, Status: "pending"}
	if g, err := s.Store.GrantByToolServer(ctx, ts.ID); err == nil {
		grant.ID = g.ID
	}
	return s.Store.UpsertGrant(ctx, grant)
}

// FinishUpstreamOAuth exchanges the code, stores the tokens and probes the
// server. It returns the environment and the grant for the redirect; an
// error after the tokens were stored means the server did not answer with
// them.
func (s *Service) FinishUpstreamOAuth(ctx context.Context, state, code string) (*model.Environment, *model.ToolServer, *model.OAuthGrant, error) {
	grant, err := s.Store.GrantByState(ctx, ids.Hash(state))
	if err != nil {
		return nil, nil, nil, Fail(400, "oauth_state", "This authorization link is not valid anymore. Start again from the dashboard.")
	}
	env, err := s.Store.EnvironmentByIDAdmin(ctx, grant.EnvID)
	if err != nil {
		return nil, nil, grant, Fail(400, "oauth_state", "Environment not found.")
	}
	ts, err := s.Store.ToolServerByID(ctx, env.ID, grant.ToolServerID)
	if err != nil {
		return env, nil, grant, Fail(400, "oauth_state", "Server not found.")
	}
	if grant.UserID == nil {
		// Whoever started this authorization becomes its authorizer: not
		// someone who has left the company since.
		if starter := grant.Starter(); starter != "" {
			if _, err := s.Store.Membership(ctx, env.OrgID, starter); err != nil {
				_ = s.Store.ClearGrantState(ctx, grant.ID)
				return env, ts, grant, Fail(400, "oauth_state", "This authorization link is not valid anymore. Start again from the dashboard.")
			}
		}
	}
	dek, err := s.Creds.DEK(env)
	if err != nil {
		return env, ts, grant, err
	}
	verifier, err := vault.DecryptSecret(dek, env.ID, grant.Label("pkce"), grant.PKCEVerifierEnc)
	if err != nil {
		return env, ts, grant, Fail(400, "oauth_state", "Authorization state could not be verified.")
	}
	defer vault.Zero(verifier)
	reg := s.grantRegistration(ctx, env, grant)
	tok, err := oauthclient.Exchange(ctx, s.Guard, grant.AuthorizationServer, reg, code, string(verifier), s.Cfg.PublicAPIURL+UpstreamRedirectPath, grant.Resource)
	if err != nil {
		_ = s.Store.SetGrantStatus(ctx, grant.ID, "pending", "token exchange failed: "+err.Error())
		return env, ts, grant, Fail(502, "oauth_exchange", "The authorization server refused the code: "+err.Error())
	}
	if err := s.Creds.StoreTokens(ctx, env, grant, dek, tok); err != nil {
		return env, ts, grant, err
	}
	if grant.UserID == nil {
		// The person who completed the consent authorized the account now.
		if err := s.Store.PromoteGrantActor(ctx, grant.ID); err != nil {
			slog.Warn("oauth: promote the authorizer", "grant", grant.ID, "err", err)
		}
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusUnknown, "")
	}
	s.InvalidateEnv(ctx, env.ID)
	if grant.UserID != nil {
		s.Store.Audit(ctx, env.OrgID, grant.UserID, "tool.connect", "tool_server", ts.ID, map[string]any{"alias": ts.Alias}, "")
	} else {
		// The person who started the flow authorized the account.
		var by *string
		if starter := grant.Starter(); starter != "" {
			by = &starter
		}
		s.Store.Audit(ctx, env.OrgID, by, "tool.authorize", "tool_server", ts.ID, map[string]any{"alias": ts.Alias}, "")
	}
	fresh, _ := s.Store.ToolServerByID(ctx, env.ID, ts.ID)
	if fresh != nil {
		// Validation: the grant is only useful if the server answers with it.
		var status, reason string
		if grant.UserID != nil {
			cur, err := s.Store.GrantByID(ctx, grant.ID)
			if err != nil {
				return env, fresh, grant, err
			}
			status, reason, _ = s.ProbeToolServerAs(ctx, env, fresh, cur)
			// The probe learnt the account: an account the person had
			// connected already is this grant now, not two.
			if after, err := s.Store.GrantByID(ctx, grant.ID); err == nil && after.Account() != "" {
				if err := s.Store.DedupePersonalGrants(ctx, grant.ID, ts.ID, *grant.UserID, after.Account()); err != nil {
					slog.Warn("oauth: merge a person's accounts", "grant", grant.ID, "err", err)
				}
				grant = after
			}
		} else {
			status, reason, _ = s.ProbeToolServer(ctx, env, fresh)
		}
		if status != model.ToolStatusOK {
			msg := "Authorized, but the server did not answer with the new grant"
			if reason != "" {
				msg += ": " + reason
			}
			if grant.UserID != nil {
				return env, fresh, grant, Fail(502, "oauth_probe", msg+".")
			}
			return env, fresh, grant, Fail(502, "oauth_probe", msg+". Probe it again from the Tools tab.")
		}
	}
	return env, ts, grant, nil
}

// RevokeUpstreamOAuth forgets the grant of a server: the shared one, or on
// a personal server every person's. Nothing is revoked at the provider.
func (s *Service) RevokeUpstreamOAuth(ctx context.Context, env *model.Environment, ts *model.ToolServer) error {
	if ts.Personal() {
		if err := s.Store.DeletePersonalGrants(ctx, ts.ID); err != nil {
			return err
		}
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, reasonEachPerson)
		s.InvalidateEnv(ctx, env.ID)
		return nil
	}
	if err := s.Store.DeleteGrant(ctx, ts.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	// The address the probe learnt belongs to the account disconnected:
	// the next authorization suggests no account.
	if err := s.Store.ForgetConnectorAccount(ctx, env.ID, ts.ID); err != nil {
		return err
	}
	_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, "account disconnected; authorize an account to use this server again")
	_ = s.Store.BumpEnvConfig(ctx, env.ID)
	s.InvalidateEnv(ctx, env.ID)
	return nil
}

// withAccountChoice returns params asking the provider to let the person
// choose the account (prompt=select_account, kept with a consent prompt
// the provider needs), with no login_hint, never changing the connector's
// own map.
func withAccountChoice(params map[string]string) map[string]string {
	out := maps.Clone(params)
	if out == nil {
		out = map[string]string{}
	}
	delete(out, "login_hint")
	prompt := strings.Fields(out["prompt"])
	if !slices.Contains(prompt, "select_account") {
		prompt = append([]string{"select_account"}, prompt...)
	}
	out["prompt"] = strings.Join(prompt, " ")
	return out
}

// ClientMetadataDocument is the CIMD served by the API.
func (s *Service) ClientMetadataDocument() map[string]any {
	return oauthclient.ClientMetadataDocument(s.Cfg.PublicAPIURL+CIMDPath, "Exorails", s.Cfg.PublicAPIURL+UpstreamRedirectPath, s.Cfg.PublicWebURL)
}

// DescribeGrant summarizes a grant for the API without secrets.
func DescribeGrant(g *model.OAuthGrant) map[string]any {
	if g == nil {
		return nil
	}
	kind, _ := g.RegistrationInfo()
	out := map[string]any{"status": g.Status, "scopes": g.Scopes, "authorizationServer": g.AuthorizationServer, "lastError": g.LastError, "registration": kind}
	if g.ExpiresAt != nil {
		out["expiresAt"] = g.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

// OAuthReadiness says whether an OAuth catalogue entry can be authorized
// without the customer's own app: the provider registers clients (DCR or
// CIMD) or an admin app exists for its issuer.
func (s *Service) OAuthReadiness(ctx context.Context, entries []model.CatalogEntry) {
	apps, _ := s.Store.OAuthApps(ctx)
	for i := range entries {
		e := &entries[i]
		if e.AuthMode != "oauth" {
			continue
		}
		if e.OAuthIssuer == nil && e.Kind == model.KindConnector && e.Connector != nil {
			// A SaaS connector's issuer is known from the code: the one its
			// app is filed under.
			if oc, ok := connectors.GetOAuth(*e.Connector); ok {
				p := oc.OAuth(nil)
				iss := p.Issuer
				if p.AppIssuer != "" {
					iss = p.AppIssuer
				}
				e.OAuthIssuer = &iss
			}
		}
		ready := e.OAuthDCR != nil && *e.OAuthDCR
		if !ready && e.OAuthIssuer != nil {
			for _, app := range apps {
				if sameIssuer(app.Issuer, *e.OAuthIssuer) {
					ready = true
					break
				}
			}
		}
		if e.OAuthDCR == nil && e.OAuthIssuer == nil && e.ProbedAt == nil {
			// Not probed yet: assume the common case (DCR) so the button is
			// offered; Start falls back to a clear error otherwise.
			ready = true
		}
		e.OAuthReady = &ready
	}
}

// SyncOAuthApps registers the OAuth clients configured in the environment
// (GOOGLE_CLIENT_ID/SECRET, MICROSOFT_CLIENT_ID/SECRET) in the app registry,
// so the Google Workspace and Microsoft 365 connectors authorize with the
// same client the sign-in uses. For these two issuers the environment is
// the source of truth: the rows are rewritten at every start.
func (s *Service) SyncOAuthApps(ctx context.Context) error {
	type configured struct{ issuer, name, id, secret, env string }
	var errs []error
	for _, c := range []configured{
		{connectors.GoogleIssuer, "Google (Exorails sign-in and Workspace)", s.Cfg.GoogleClientID, s.Cfg.GoogleClientSecret, "GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET"},
		{connectors.MicrosoftIssuer, "Microsoft (Exorails sign-in and 365)", s.Cfg.MicrosoftClientID, s.Cfg.MicrosoftClientSecret, "MICROSOFT_CLIENT_ID / MICROSOFT_CLIENT_SECRET"},
	} {
		if strings.TrimSpace(c.id) == "" {
			continue
		}
		app := &model.OAuthApp{Issuer: c.issuer, Name: c.name, ClientID: strings.TrimSpace(c.id), TokenAuth: oauthclient.TokenAuthPost, Notes: "Managed from the API environment (" + c.env + "); edits here are overwritten at the next start."}
		if cur, err := s.Store.OAuthAppByIssuer(ctx, c.issuer); err == nil && strings.EqualFold(strings.TrimRight(cur.Issuer, "/"), strings.TrimRight(c.issuer, "/")) {
			app.ID, app.CreatedBy, app.Scopes = cur.ID, cur.CreatedBy, cur.Scopes
		} else {
			app.ID = ids.NewString()
		}
		if c.secret != "" {
			enc, err := s.SealOAuthAppSecret(app.ID, c.secret)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			app.ClientSecretEnc = enc
		}
		if err := s.Store.UpsertOAuthApp(ctx, app); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sameIssuer compares two issuers: exact after trimming, else same host.
func sameIssuer(a, b string) bool {
	na := strings.ToLower(strings.TrimRight(strings.TrimSpace(a), "/"))
	nb := strings.ToLower(strings.TrimRight(strings.TrimSpace(b), "/"))
	if na == nb {
		return true
	}
	ua, erra := url.Parse(na)
	ub, errb := url.Parse(nb)
	return erra == nil && errb == nil && ua.Host != "" && ua.Host == ub.Host
}
