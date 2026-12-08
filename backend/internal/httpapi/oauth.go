package httpapi

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// Consent for the inbound OAuth flow (the gateway is the authorization
// server; the dashboard shows the consent screen and calls these).

type consentInput struct {
	ClientID      string `json:"clientId"`
	RedirectURI   string `json:"redirectUri"`
	CodeChallenge string `json:"codeChallenge"`
	State         string `json:"state"`
	Resource      string `json:"resource"`
	Scope         string `json:"scope"`
	EnvID         string `json:"envId"`
}

func withParams(base string, params map[string]string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// oauthConsentInfo returns what the consent page needs: the client and the
// environments the user can grant. The agent asked for one environment by
// its public id, which is unique across organizations; without it the user
// picks from the environments they may use. The one asked for is listed even
// when they may not use it, so that approving says why it cannot be done
// instead of the page claiming the environment does not exist.
func (a *API) oauthConsentInfo(c fiber.Ctx) error {
	ctx := ctxOf(c)
	user := currentUser(c)
	client, err := a.st.OAuthClient(ctx, c.Query("client_id"))
	if err != nil {
		return fail(c, 404, "unknown_client", "This client is not registered. Start again from the agent.")
	}
	var uris []string
	_ = json.Unmarshal(client.RedirectURIs, &uris)
	wanted := c.Query("env")
	orgs, err := a.st.OrgsForUser(ctx, user.ID)
	if err != nil {
		return handle(c, err)
	}
	type candidate struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Slug    string `json:"slug"`
		OrgID   string `json:"orgId"`
		OrgName string `json:"orgName"`
	}
	out := []candidate{}
	for _, o := range orgs {
		envs, err := a.st.EnvironmentsByOrg(ctx, o.ID)
		if err != nil {
			continue
		}
		var usable map[string]bool
		for _, e := range envs {
			switch {
			case wanted != "":
				if e.PublicID != wanted {
					continue
				}
			default:
				if usable == nil {
					usable = map[string]bool{}
					ids, _ := a.st.EnvIDsUsableBy(ctx, o.ID, user.ID)
					for _, id := range ids {
						usable[id] = true
					}
				}
				if !usable[e.ID] {
					continue
				}
			}
			out = append(out, candidate{ID: e.ID, Name: e.Name, Slug: e.Slug, OrgID: o.ID, OrgName: o.Name})
		}
	}
	host := ""
	if u, err := url.Parse(c.Query("redirect_uri")); err == nil {
		host = u.Host
	}
	return ok(c, fiber.Map{"client": fiber.Map{"id": client.ID, "name": client.Name, "kind": client.Kind, "redirectHost": host}, "environments": out})
}

func (a *API) oauthApprove(c fiber.Ctx) error {
	var in consentInput
	if err := parse(c, &in); err != nil {
		return err
	}
	ctx := ctxOf(c)
	user := currentUser(c)
	client, err := a.st.OAuthClient(ctx, in.ClientID)
	if err != nil {
		return fail(c, 400, "unknown_client", "Unknown client.")
	}
	// Same rule as the gateway's authorize endpoint, including the loopback
	// ports a native client cannot know in advance (RFC 8252 §7.3).
	if !gateway.RedirectAllowed(client, in.RedirectURI) {
		return fail(c, 400, "bad_redirect", "The redirect URI is not registered for this client.")
	}
	if in.CodeChallenge == "" {
		return fail(c, 400, "pkce", "PKCE is required.")
	}
	env, err := a.st.EnvironmentByIDAdmin(ctx, in.EnvID)
	if err != nil || env.DeletedAt != nil {
		return fail(c, 404, "not_found", "Environment not found.")
	}
	if _, err := a.st.Membership(ctx, env.OrgID, user.ID); err != nil {
		return fail(c, 403, "not_member", "You are not a member of this environment's organization.")
	}
	// An agent gets the access of the person who approves it: only someone
	// who may use the environment can hand it out.
	may, err := a.st.MayUseEnv(ctx, env.OrgID, env.ID, user.ID)
	if err != nil {
		return handle(c, err)
	}
	if !may {
		return noAccess(c)
	}
	if in.Resource != "" && in.Resource != a.cfg.PublicMCPURL+"/e/"+env.PublicID {
		return fail(c, 400, "resource", "The requested resource does not match this environment.")
	}
	code := ids.NewOpaque()
	if err := a.st.CreateOAuthCode(ctx, &model.OAuthCode{CodeHash: ids.Hash(code), ClientID: client.ID, UserID: user.ID, EnvID: env.ID, RedirectURI: in.RedirectURI, CodeChallenge: in.CodeChallenge, Scope: strings.TrimSpace(in.Scope), ExpiresAt: time.Now().Add(10 * time.Minute)}); err != nil {
		return handle(c, err)
	}
	a.st.Audit(ctx, env.OrgID, &user.ID, "env.oauth_consent", "environment", env.ID, map[string]any{"client": client.Name}, ip(c))
	return ok(c, fiber.Map{"redirect": withParams(in.RedirectURI, map[string]string{"code": code, "state": in.State, "iss": a.cfg.PublicMCPURL})})
}

func (a *API) oauthDeny(c fiber.Ctx) error {
	var in consentInput
	if err := parse(c, &in); err != nil {
		return err
	}
	client, err := a.st.OAuthClient(ctxOf(c), in.ClientID)
	if err != nil {
		return fail(c, 400, "unknown_client", "Unknown client.")
	}
	if !gateway.RedirectAllowed(client, in.RedirectURI) {
		return fail(c, 400, "bad_redirect", "The redirect URI is not registered for this client.")
	}
	return ok(c, fiber.Map{"redirect": withParams(in.RedirectURI, map[string]string{"error": "access_denied", "error_description": "The user declined", "state": in.State, "iss": a.cfg.PublicMCPURL})})
}
