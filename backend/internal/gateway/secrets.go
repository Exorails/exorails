package gateway

import (
	"context"

	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/notify"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

// secretRefs is kept for the resolver's header-template lookup.
func secretRefs(tpl string) []string { return creds.SecretRefs(tpl) }

// resolvedHeaders decrypts the credentials of one upstream server for one
// request through the shared resolver, with the grant the call runs under.
func (g *Gateway) resolvedHeaders(ctx context.Context, env *model.Environment, sc *ServerCtx, grant *model.OAuthGrant) (map[string]string, []string, error) {
	return g.creds.Headers(ctx, env, &creds.Material{Server: sc.Server, Secret: sc.Secret, Extra: sc.Extra, Grant: grant})
}

// grantFor returns the OAuth grant a call runs under: the server's shared
// grant, or on a personal server the calling person's first account that
// works (a remote server's call runs under one account; a connector's
// calls choose among them, connectorCall). When the person has none that
// works, it returns the sentence the agent reads instead.
func (g *Gateway) grantFor(ctx context.Context, ec *EnvContext, sc *ServerCtx) (*model.OAuthGrant, string) {
	if !sc.Server.Personal() {
		return sc.Grant, ""
	}
	grants, denied := g.grantsFor(ctx, ec, sc)
	if denied != "" {
		return nil, denied
	}
	return grants[0], ""
}

// connectLink opens the gateway with the connection of one personal tool
// offered.
func (g *Gateway) connectLink(ec *EnvContext, sc *ServerCtx) string {
	return notify.ConnectLink(g.appURL, &ec.Env, &sc.Server)
}

// grantExpired warns once when an OAuth grant dies: the org's owners and
// admins for a shared grant, the person for their own. gateway.go wires it
// as the resolver's OnGrantExpired; the API and the worker send the same
// email through notify, and a mark in Redis keeps it to one per lapse.
func (g *Gateway) grantExpired(grant *model.OAuthGrant, reason string) {
	notify.GrantExpired(context.Background(), notify.Deps{
		Store: g.st, Redis: g.rdb, Mailer: g.mailer, AppURL: g.appURL,
		OnGrantExpired: func(orgID, envID, envName, label, reason, link string) {
			if g.webhooks != nil {
				g.webhooks.DispatchAsync(webhooks.Event{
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
			}
		},
	}, grant, reason)
}
