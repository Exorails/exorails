package gateway

import (
	"errors"

	"github.com/Exorails/exorails/backend/internal/model"
)

// checkPolicy enforces the environment's access policy (model.AuthPolicy*)
// on a resolved request. tokenInURL reports that the token came from the
// path (/e/<slug>/<token>) rather than the Authorization header. It returns
// an error message safe to show the agent, or nil when the request may
// proceed. Messages never carry the token.
func (g *Gateway) checkPolicy(ec *EnvContext, tokenInURL bool) error {
	switch ec.Env.AuthPolicy {
	case model.AuthPolicyHeader:
		if tokenInURL {
			return errors.New("This environment accepts its token only in a header: connect to " + g.envURL(ec) +
				" and send Authorization: Bearer <token>, or sign in with OAuth. An admin can change the access policy in the environment settings at " + g.appURL + ".")
		}
	case model.AuthPolicyOAuth:
		if ec.Key.Kind != "oauth" {
			return errors.New("This environment requires OAuth sign-in: connect to " + g.envURL(ec) +
				" without a token and let your client sign in. An admin can change the access policy in the environment settings at " + g.appURL + ".")
		}
	}
	return nil
}

// envURL is the token-less MCP endpoint of an environment.
func (g *Gateway) envURL(ec *EnvContext) string {
	return g.cfg.PublicMCPURL + "/e/" + ec.Env.PublicID
}
