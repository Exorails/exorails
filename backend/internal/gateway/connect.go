package gateway

import (
	"errors"

	xconnect "github.com/Exorails/exorails/backend/internal/connect"
	"github.com/Exorails/exorails/backend/internal/connectors"
)

// netFor picks the network path of one tool server: the SSRF guard for a
// public target, or an Exorails Connect relay dialer when the server is
// reached through one of the customer's machines. The relay authorizes the
// machine, the environment and the exact target on every dial, so the
// gateway only has to name them.
func (g *Gateway) netFor(ec *EnvContext, sc *ServerCtx) (connectors.Dialer, error) {
	if !sc.Server.IsViaMachine() {
		return g.creds.Guard, nil
	}
	if !g.cfg.ConnectEnabled() {
		return nil, errors.New("private network reach is not enabled on this gateway")
	}
	return xconnect.NewRelayDialer(g.cfg.RelayInternalURL, g.cfg.RelaySharedSecret, *sc.Server.MachineID, ec.Env.ID), nil
}
