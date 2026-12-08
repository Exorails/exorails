package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/model"
)

// A person may connect several accounts to a personal source (two Gmail
// addresses): its tools then take an "account" argument, the address of the
// one to use. A tool that only reads runs under every account when none is
// named, each answer under its account's address; a tool that acts needs
// the account named, never guessing on which account to send or create.

// accountArg is the argument a personal source's tools take.
const accountArg = "account"

// accountArgSchema describes it to the agent.
var accountArgSchema = map[string]any{
	"type": "string",
	"description": "The address of the account to use, when the person connected several to this source: " +
		"a tool that reads looks in every account if omitted; one that acts needs it.",
}

// withAccountArg adds the account argument to a personal source's tool
// schema.
func withAccountArg(schema json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(schema, &m) != nil || m == nil {
		m = map[string]any{"type": "object"}
	}
	props, _ := m["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	if _, taken := props[accountArg]; taken {
		return schema // the provider's own argument: left as it is
	}
	props[accountArg] = accountArgSchema
	m["properties"] = props
	out, err := json.Marshal(m)
	if err != nil {
		return schema
	}
	return out
}

// grantsFor returns the grants a personal source's call may run under:
// every account of the calling person that works, the oldest first. When
// none works, it returns the sentence the agent reads instead.
func (g *Gateway) grantsFor(ctx context.Context, ec *EnvContext, sc *ServerCtx) ([]*model.OAuthGrant, string) {
	name := serverName(sc)
	if ec.Key.UserID == nil {
		return nil, fmt.Sprintf("Exorails: %s is read with each person's own account, and this URL belongs to no one. Use your personal URL from %s.", name, g.appURL)
	}
	list, err := g.st.PersonalGrants(ctx, sc.Server.ID, *ec.Key.UserID)
	var working []*model.OAuthGrant
	expired := false
	for i := range list {
		gr := &list[i]
		switch {
		case gr.Status == "active" && len(gr.AccessTokenEnc) > 0:
			working = append(working, gr)
		case len(gr.AccessTokenEnc) > 0, gr.Status == "expired", gr.Status == "revoked":
			expired = true
		}
	}
	switch {
	case len(working) > 0:
		return working, ""
	case err == nil && expired:
		return nil, fmt.Sprintf("Exorails: your %s connection expired. Reconnect it at %s, then ask again.", name, g.connectLink(ec, sc))
	}
	return nil, fmt.Sprintf("Exorails: %s is read with each person's own account, and yours is not connected yet. Connect it at %s, then ask again.", name, g.connectLink(ec, sc))
}

// serverName is how a source is named to the agent.
func serverName(sc *ServerCtx) string {
	if sc.Server.Label != "" {
		return sc.Server.Label
	}
	return sc.Server.Alias
}

// pickAccounts chooses the accounts a call runs under: the one named (its
// address, whatever the case), else every one for a tool that only reads,
// else the only one. refuse is what the agent reads instead: an address
// that is not one of the person's, or an action on several accounts with
// none named.
func pickAccounts(grants []*model.OAuthGrant, named string, readOnly bool, name string) ([]*model.OAuthGrant, string) {
	if named != "" {
		for _, gr := range grants {
			if strings.EqualFold(gr.Account(), named) {
				return []*model.OAuthGrant{gr}, ""
			}
		}
		return nil, fmt.Sprintf("Exorails: %s is not one of your %s accounts (%s). Name one of them in %s.", named, name, accountList(grants), accountArg)
	}
	if len(grants) == 1 || readOnly {
		return grants, ""
	}
	return nil, fmt.Sprintf("Exorails: you connected several %s accounts (%s): name the one to use in %s, then call again.", name, accountList(grants), accountArg)
}

func accountList(grants []*model.OAuthGrant) string {
	names := make([]string, len(grants))
	for i, gr := range grants {
		names[i] = accountName(gr, i)
	}
	return strings.Join(names, ", ")
}

// accountName is an account's address, or its rank when the provider did
// not say it.
func accountName(gr *model.OAuthGrant, i int) string {
	if a := gr.Account(); a != "" {
		return a
	}
	return fmt.Sprintf("account %d", i+1)
}

// takeAccount removes the account argument from a call's arguments (the
// gateway's, not the provider's) and returns it.
func takeAccount(args json.RawMessage) (json.RawMessage, string) {
	var m map[string]json.RawMessage
	if len(args) == 0 || json.Unmarshal(args, &m) != nil {
		return args, ""
	}
	raw, ok := m[accountArg]
	if !ok {
		return args, ""
	}
	delete(m, accountArg)
	var named string
	_ = json.Unmarshal(raw, &named)
	out, err := json.Marshal(m)
	if err != nil {
		return args, strings.TrimSpace(named)
	}
	return out, strings.TrimSpace(named)
}

// readOnly reports a connector tool that only reads (its readOnlyHint).
func (g *Gateway) readOnly(sc *ServerCtx, toolName string) bool {
	c, ok := connectors.Get(deref(sc.Server.Connector))
	if !ok {
		return false
	}
	for _, t := range c.Tools(connectors.Config(sc.Server.ConnectorOptions())) {
		if t.Name == toolName {
			var ann struct {
				ReadOnly bool `json:"readOnlyHint"`
			}
			_ = json.Unmarshal(t.Annotations, &ann)
			return ann.ReadOnly
		}
	}
	return false
}

// mergeAccounts puts the answers of several accounts together, each under
// its account's address; the call failed only when every account's did.
func mergeAccounts(grants []*model.OAuthGrant, results []*mcp.CallToolResult) *mcp.CallToolResult {
	out := &mcp.CallToolResult{}
	failed := 0
	for i, r := range results {
		head := "Account " + accountName(grants[i], i) + ":"
		if r == nil || r.IsError {
			failed++
			head = "Account " + accountName(grants[i], i) + " (could not be read):"
		}
		out.Content = append(out.Content, &mcp.TextContent{Text: head})
		if r != nil {
			out.Content = append(out.Content, r.Content...)
		}
	}
	out.IsError = failed == len(results)
	return out
}
