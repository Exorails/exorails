package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/redact"
)

// Skills are procedures the agent loads on demand. Each is a tool whose
// name and description sit in the tool list and whose call returns the
// body: the same progressive disclosure a skill installed on the agent's
// machine gets, with nothing to install and in every MCP client.

// addSkills registers the environment's enabled skills on the server.
func (g *Gateway) addSkills(srv *mcp.Server, es *envServer, ec *EnvContext) {
	for i := range ec.Skills {
		sk := &ec.Skills[i]
		if !sk.Enabled || !sk.Active {
			continue
		}
		name := sk.ToolName()
		if _, dup := es.tools[name]; dup {
			continue // a server alias claimed the name first
		}
		es.tools[name] = exposedTool{}
		tool := &mcp.Tool{
			Name:        name,
			Title:       sk.Name,
			Description: skillDescription(sk),
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		}
		srv.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return g.skillCall(ctx, req, caller(ctx, ec), sk)
		})
	}
}

// skillDescription is the line the agent reads to decide whether to load
// the skill: the author's description, framed as what calling it does.
func skillDescription(sk *model.EnvSkill) string {
	return fmt.Sprintf("Procedure: %s Call this to load the full instructions before starting a matching task, then follow them.", ensurePeriod(sk.Description))
}

func ensurePeriod(s string) string {
	if s == "" {
		return s
	}
	for _, end := range []string{".", "!", "?", "…"} {
		if strings.HasSuffix(s, end) {
			return s
		}
	}
	return s + "."
}

// skillCall returns the body. It is logged like a call so the dashboard can
// show which skills get read, and it is not counted against the plan: a
// procedure is not a call to one of the customer's systems.
func (g *Gateway) skillCall(_ context.Context, req *mcp.CallToolRequest, ec *EnvContext, sk *model.EnvSkill) (*mcp.CallToolResult, error) {
	start := time.Now()
	body := redact.String(sk.Body)
	row := model.Call{TS: start, OrgID: ec.Org.ID, EnvID: ec.Env.ID, KeyID: &ec.Key.ID, ToolName: req.Params.Name, Agent: agentName(req), Status: model.CallOK,
		LatencyMs: int(time.Since(start).Milliseconds()), OutBytes: len(body)}
	g.calls.record(row)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}}, nil
}

// enabledSkills counts the procedures the agent will see: the guides that
// come with its connectors and the skills attached to the environment.
func enabledSkills(ec *EnvContext) int {
	n := len(Guides(ec))
	for i := range ec.Skills {
		if ec.Skills[i].Enabled && ec.Skills[i].Active {
			n++
		}
	}
	return n
}
