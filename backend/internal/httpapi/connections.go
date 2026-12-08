package httpapi

import (
	"context"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
)

// ---- Each person's own accounts ----
//
// A personal server (mail, calendar) is called with the account of the
// person calling. These routes are theirs: anyone who may use the gateway
// lists, connects and disconnects their own accounts, and nobody else's.

// grantState says whether a person's grant can be used: "" when it works,
// "expired" when it did once, "missing" when it never did.
func grantState(g *model.OAuthGrant) string {
	switch {
	case g == nil:
		return "missing"
	case g.Status == "active" && len(g.AccessTokenEnc) > 0:
		return ""
	case len(g.AccessTokenEnc) > 0 || g.Status == "expired" || g.Status == "revoked":
		return "expired"
	}
	return "missing"
}

// connectionState says where a person stands with a personal server:
// "connected", "missing", "expired", or "scopes" when the server now needs
// permissions their authorization did not give.
func connectionState(ts model.ToolServer, g *model.OAuthGrant) string {
	switch grantState(g) {
	case "missing":
		return "missing"
	case "expired":
		return "expired"
	}
	if ts.IsConnector() {
		if c, ok := connectors.Get(*ts.Connector); ok {
			if oc, ok := c.(connectors.OAuthConnector); ok && !connectors.ScopesCover(g.Scopes, oc.OAuth(connectors.Config(ts.ConnectorOptions())).Scopes) {
				return "scopes"
			}
		}
	}
	return "connected"
}

// accountView is one personal server as its person sees it: where they
// stand overall (status, from their best grant: account names its
// address) and each account they connected (accounts).
func accountView(ts model.ToolServer, grants []model.OAuthGrant) fiber.Map {
	label := ts.Label
	if label == "" {
		label = ts.Alias
	}
	best := bestGrant(grants)
	v := fiber.Map{"toolId": ts.ID, "alias": ts.Alias, "label": label, "connector": ts.Connector, "catalogId": ts.CatalogID, "status": connectionState(ts, best), "account": nil}
	if best != nil && best.Account() != "" {
		v["account"] = best.Account()
	}
	accounts := []fiber.Map{}
	for i := range grants {
		g := &grants[i]
		if len(g.AccessTokenEnc) == 0 && g.Status != "expired" && g.Status != "revoked" {
			continue // an authorization under way, or one left: no account yet
		}
		accounts = append(accounts, fiber.Map{"grantId": g.ID, "account": g.Account(), "status": connectionState(ts, g)})
	}
	v["accounts"] = accounts
	return v
}

// bestGrant is the grant that says where a person stands: a working one
// first, then one that worked once.
func bestGrant(grants []model.OAuthGrant) *model.OAuthGrant {
	var best *model.OAuthGrant
	for i := range grants {
		g := &grants[i]
		switch {
		case grantState(g) == "":
			return g
		case best == nil, grantState(best) == "missing" && grantState(g) == "expired":
			best = g
		}
	}
	return best
}

// accountsOf lists the personal servers among tools with the person's
// standing on each, from their grants (every environment's, keyed by server).
func accountsOf(tools []model.ToolServer, mine map[string][]model.OAuthGrant) []fiber.Map {
	out := []fiber.Map{}
	for _, t := range tools {
		if t.Personal() {
			out = append(out, accountView(t, mine[t.ID]))
		}
	}
	return out
}

// grantsOf indexes a person's grants by server, the oldest first.
func (a *API) grantsOf(ctx context.Context, userID string) map[string][]model.OAuthGrant {
	out := map[string][]model.OAuthGrant{}
	if list, err := a.st.PersonalGrantsOfUser(ctx, userID); err == nil {
		for i := range list {
			out[list[i].ToolServerID] = append(out[list[i].ToolServerID], list[i])
		}
	}
	return out
}

func (a *API) myConnections(c fiber.Ctx) error {
	ctx := ctxOf(c)
	tools, err := a.st.ToolServersByEnv(ctx, currentEnv(c).ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"accounts": accountsOf(tools, a.grantsOf(ctx, currentUser(c).ID))})
}

// personalTool loads a server of the gateway that people connect with
// their own account.
func (a *API) personalTool(c fiber.Ctx) (*model.ToolServer, error) {
	ts, err := a.toolOf(c)
	if err != nil {
		return nil, err
	}
	if !ts.Personal() {
		return nil, service.Fail(400, "not_personal", "This server is connected once for everyone by an admin.")
	}
	return ts, nil
}

func (a *API) connectMine(c fiber.Ctx) error {
	ts, err := a.personalTool(c)
	if err != nil {
		return handle(c, err)
	}
	// {"another": true} adds an account to the person's; {"grant": id}
	// authorizes that account again.
	var in struct {
		ReturnTo string `json:"returnTo"`
		Another  bool   `json:"another"`
		Grant    string `json:"grant"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	env := currentEnv(c)
	back := safeReturn(in.ReturnTo)
	if back == "" {
		back = "/gateways/" + url.PathEscape(env.Slug) + "/connect"
	}
	authURL, err := a.svc.StartUpstreamOAuthWith(ctxOf(c), env, ts, currentUser(c).ID, back, service.OAuthStart{AnotherAccount: in.Another, GrantID: strings.TrimSpace(in.Grant)})
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"authorizeUrl": authURL})
}

func (a *API) disconnectMine(c fiber.Ctx) error {
	ts, err := a.personalTool(c)
	if err != nil {
		return handle(c, err)
	}
	// ?grant=id disconnects that account alone.
	if err := a.svc.DisconnectPersonal(ctxOf(c), currentEnv(c), ts, currentUser(c).ID, strings.TrimSpace(c.Query("grant")), ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

// safeReturn keeps a return path inside the console's gateways (/gateways
// and below, or the old /envs the console still redirects), never another
// site.
func safeReturn(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || len(p) > 300 || strings.ContainsAny(p, "\\\r\n") || strings.HasPrefix(p, "//") {
		return ""
	}
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return ""
	}
	inside := func(root string) bool { return u.Path == root || strings.HasPrefix(u.Path, root+"/") }
	if !inside("/gateways") && !inside("/envs") || strings.Contains(u.Path, "..") {
		return ""
	}
	return p
}

// withParam adds one query parameter to a console path.
func withParam(p, key, value string) string {
	sep := "?"
	if strings.Contains(p, "?") {
		sep = "&"
	}
	return p + sep + key + "=" + url.QueryEscape(value)
}
