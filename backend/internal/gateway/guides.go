package gateway

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/skills"
)

// Guides are the procedures shipped with the connectors. They are not
// catalogue skills: an environment that carries a PostgreSQL server serves
// the PostgreSQL guide, nobody attaches it, and it costs no skill slot.
// Two general ones ride along — how an agent works with Exorails, always;
// and how private networks work, when a server is reached through a
// customer machine.

var (
	guidesOnce  sync.Once
	guideBySlug map[string]model.Skill
)

// guideCatalogue parses the embedded content once.
func guideCatalogue() map[string]model.Skill {
	guidesOnce.Do(func() {
		guideBySlug = map[string]model.Skill{}
		list, err := skills.Embedded()
		if err != nil {
			return
		}
		for _, sk := range list {
			guideBySlug[sk.Slug] = sk
		}
	})
	return guideBySlug
}

// guideSlugFor maps a connector type to its guide.
func guideSlugFor(connector string) string {
	switch connector {
	case "http":
		return "http-openapi"
	default:
		return connector
	}
}

// Guides lists the guides an environment serves, in a stable order: the
// general one, then one per connector type present, then the private
// network one when a server goes through a machine.
func Guides(ec *EnvContext) []model.Skill {
	if !ec.Env.ConnectorGuides {
		return nil
	}
	cat := guideCatalogue()
	var out []model.Skill
	add := func(slug string) {
		if sk, ok := cat[slug]; ok {
			out = append(out, sk)
		}
	}
	add("connect-your-agent")
	seen := map[string]bool{}
	viaMachine := false
	for i := range ec.Servers {
		s := &ec.Servers[i].Server
		if s.IsViaMachine() {
			viaMachine = true
		}
		if s.Connector == nil || *s.Connector == "" {
			continue
		}
		slug := guideSlugFor(*s.Connector)
		if seen[slug] {
			continue
		}
		seen[slug] = true
		add(slug)
	}
	if viaMachine {
		add("private-network")
	}
	return out
}

// addGuides registers the environment's guides as skill tools.
func (g *Gateway) addGuides(srv *mcp.Server, es *envServer, ec *EnvContext) int {
	n := 0
	for _, sk := range Guides(ec) {
		sk := sk
		name := sk.ToolName()
		if _, dup := es.tools[name]; dup {
			continue
		}
		es.tools[name] = exposedTool{}
		tool := &mcp.Tool{
			Name:        name,
			Title:       sk.Name,
			Description: skillDescription(&model.EnvSkill{Skill: sk}),
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		}
		view := &model.EnvSkill{Skill: sk, Enabled: true}
		srv.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return g.skillCall(ctx, req, caller(ctx, ec), view)
		})
		n++
	}
	return n
}
