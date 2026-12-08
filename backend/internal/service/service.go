// Package service holds the use cases shared by the HTTP API, the worker and
// the admin: accounts, environments, tools, secrets, team. Handlers stay thin.
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/notify"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/upstream"
	"github.com/Exorails/exorails/backend/internal/vault"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

// Error is a user-facing failure with an HTTP status.
type Error struct {
	Status  int
	Code    string
	Message string
	Field   string
}

func (e *Error) Error() string { return e.Message }

// Fail builds a user-facing error.
func Fail(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// FieldError builds a validation error bound to a field.
func FieldError(field, msg string) *Error {
	return &Error{Status: 400, Code: "validation", Message: msg, Field: field}
}

// AsError extracts a service error.
func AsError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// Service bundles the dependencies of every use case.
type Service struct {
	Cfg    *config.Config
	Store  *store.Store
	Redis  *redis.Client
	Vault  *vault.Vault
	Mailer mailer.Mailer
	Guard    *netguard.Guard
	Dialer   *upstream.Dialer
	Creds    *creds.Resolver
	Webhooks *webhooks.Dispatcher
	// Billing is an optional hook (nil in self-hosted mode).
	Billing BillingHooks
	// OnMemberRemoved is called when a member leaves an organization (nil when browser service is unset).
	OnMemberRemoved func(ctx context.Context, orgID, userID string)
	// OnEnvDeleted is called when a gateway is deleted (nil when browser service is unset).
	OnEnvDeleted func(ctx context.Context, envID string)
}

// BillingHooks are the billing operations the core use cases call into.
type BillingHooks interface {
	SyncSeats(ctx context.Context, org *model.Org) error
	// CancelSubscription ends a company's paid subscription at once, when
	// the company is deleted with its last account: nobody would be left
	// to cancel it, and the card would go on being charged. It reports
	// whether a subscription was canceled; an error means one may still be
	// running.
	CancelSubscription(ctx context.Context, org *model.Org) (bool, error)
}

// New wires a service.
func New(cfg *config.Config, st *store.Store, rdb *redis.Client, v *vault.Vault, m mailer.Mailer) *Service {
	guard := &netguard.Guard{AllowPrivate: cfg.SSRFAllowPrivate}
	wh := webhooks.New(st, v, guard, cfg.PublicAppURL)
	s := &Service{Cfg: cfg, Store: st, Redis: rdb, Vault: v, Mailer: m, Guard: guard, Dialer: upstream.NewDialer(guard, cfg.GitSHA), Webhooks: wh}
	s.Creds = creds.New(v, guard, st, rdb)
	s.Creds.OnInvalidate = func(envID string) { gateway.InvalidateEnv(context.Background(), rdb, envID) }
	// The API (probes, OAuth) and the worker (probes) refresh grants too:
	// whichever process sees one die warns, once per lapse.
	s.Creds.OnGrantExpired = func(grant *model.OAuthGrant, reason string) {
		notify.GrantExpired(context.Background(), notify.Deps{
			Store: st, Redis: rdb, Mailer: m, AppURL: cfg.PublicAppURL,
			OnGrantExpired: func(orgID, envID, envName, label, reason, link string) {
				wh.DispatchAsync(webhooks.Event{
					Type:     webhooks.EventGrantExpired,
					OrgID:    orgID,
					EnvID:    envID,
					EnvName:  envName,
					Title:    "OAuth connection expired: " + label,
					Summary:  "The OAuth authorization for " + label + " on gateway " + envName + " expired (" + reason + ").",
					Severity: "warn",
					URL:      link,
					Data:     map[string]any{"tool": label, "reason": reason},
				})
			},
		}, grant, reason)
	}
	return s
}

// Limits computes the effective limits of an org.
func (s *Service) Limits(ctx context.Context, org *model.Org) (plans.Limits, error) {
	seats, _ := s.Store.CountMembers(ctx, org.ID)
	if s.Cfg.SelfHosted {
		return plans.SelfHostedLimits(*org, seats), nil
	}
	plan, err := s.Store.Plan(ctx, org.PlanCode)
	if err != nil {
		return plans.Limits{}, err
	}
	overrides, err := s.Store.LimitOverrides(ctx, org.ID)
	if err != nil {
		return plans.Limits{}, err
	}
	return plans.Effective(*plan, *org, overrides, seats), nil
}

// EnvURL is the MCP URL of an environment for one token.
func (s *Service) EnvURL(env *model.Environment, token string) string {
	return fmt.Sprintf("%s/e/%s/%s", s.Cfg.PublicMCPURL, env.PublicID, token)
}

// EnvBaseURL is the endpoint without a token: what agents point at when the
// token travels in the Authorization header, and what OAuth clients sign in
// to. It is the form new environments accept.
func (s *Service) EnvBaseURL(env *model.Environment) string {
	return fmt.Sprintf("%s/e/%s", s.Cfg.PublicMCPURL, env.PublicID)
}

// EnvURLFor is the address to hand back with a freshly minted token: the
// environment's access policy decides whether the token may travel in it.
// Returning the token form to an environment that refuses it hands the user
// an address the gateway answers 401 to.
func (s *Service) EnvURLFor(env *model.Environment, token string) string {
	if env.AuthPolicy == model.AuthPolicyURL {
		return s.EnvURL(env, token)
	}
	return s.EnvBaseURL(env)
}

// EnvURLMasked shows the URL with a hidden token (listings), or the plain
// address when this environment does not accept a token in it.
func (s *Service) EnvURLMasked(env *model.Environment, prefix string) string {
	if env.AuthPolicy != model.AuthPolicyURL {
		return s.EnvBaseURL(env)
	}
	return fmt.Sprintf("%s/e/%s/%s", s.Cfg.PublicMCPURL, env.PublicID, strings.TrimSuffix(prefix, "…")+"…")
}

// InvalidateEnv refreshes gateway caches after any environment change.
func (s *Service) InvalidateEnv(ctx context.Context, envID string) {
	gateway.InvalidateEnv(ctx, s.Redis, envID)
	s.Creds.Forget(envID)
}

// InvalidateOrg refreshes every environment of an org.
func (s *Service) InvalidateOrg(ctx context.Context, orgID string) {
	gateway.InvalidateOrg(ctx, s.Store, s.Redis, orgID)
}

// IsStaffEmail reports whether an email is in the bootstrap staff list.
func (s *Service) IsStaffEmail(email string) bool {
	e := strings.ToLower(strings.TrimSpace(email))
	for _, x := range s.Cfg.StaffEmails {
		if x == e {
			return true
		}
	}
	return false
}

// RoleAtLeast compares org roles.
func RoleAtLeast(role, min string) bool {
	rank := map[string]int{model.RoleMember: 1, model.RoleAdmin: 2, model.RoleOwner: 3}
	return rank[role] >= rank[min]
}
