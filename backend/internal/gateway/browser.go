package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/browserd"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/redact"
)

// BrowserRunner executes isolated browser MCP tools on behalf of the gateway.
type BrowserRunner interface {
	Enabled() bool
	ExecTool(ctx context.Context, org *model.Org, env *model.Environment, userID *string, tool string, args map[string]any) (browserd.ExecResult, error)
}

type browserToolSpec struct {
	name     string
	title    string
	desc     string
	schema   string
	readOnly bool
}

var browserTools = []browserToolSpec{
	{
		name: "browser_navigate", title: "Browser navigate",
		desc:   "Open an http/https URL in the isolated browser and return the updated accessibility snapshot with @e refs.",
		schema: `{"type":"object","properties":{"url":{"type":"string","description":"Public http or https URL to open."}},"required":["url"]}`,
	},
	{
		name: "browser_snapshot", title: "Browser snapshot", readOnly: true,
		desc:   "Read the current page accessibility tree with interactive @e1/@e2 refs. Password fields are always redacted.",
		schema: `{"type":"object","properties":{"maxBytes":{"type":"integer","description":"Optional max output size (up to 32768)."}}}`,
	},
	{
		name: "browser_click", title: "Browser click",
		desc:   "Click an interactive element by its @e ref from the latest browser_snapshot.",
		schema: `{"type":"object","properties":{"ref":{"type":"string","description":"Element reference such as @e1."}},"required":["ref"]}`,
	},
	{
		name: "browser_type", title: "Browser type",
		desc:   "Type text into an input element by its @e ref. Set clear=true to replace existing text, submit=true to press Enter.",
		schema: `{"type":"object","properties":{"ref":{"type":"string"},"text":{"type":"string"},"clear":{"type":"boolean"},"submit":{"type":"boolean"}},"required":["ref","text"]}`,
	},
	{
		name: "browser_select", title: "Browser select",
		desc:   "Select an option by value or visible label on a <select> element (@e ref).",
		schema: `{"type":"object","properties":{"ref":{"type":"string"},"value":{"type":"string"}},"required":["ref","value"]}`,
	},
	{
		name: "browser_press", title: "Browser press key",
		desc:   "Press a keyboard key (Enter, Tab, Escape, Backspace, ArrowDown, ArrowUp, PageDown, PageUp, Space).",
		schema: `{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`,
	},
	{
		name: "browser_scroll", title: "Browser scroll",
		desc:   "Scroll the active page (up, down, left, right).",
		schema: `{"type":"object","properties":{"direction":{"type":"string","enum":["down","up","left","right"]},"amount":{"type":"integer"}}}`,
	},
	{
		name: "browser_wait", title: "Browser wait", readOnly: true,
		desc:   "Wait until text appears on the page or wait a short delay (max 15000 ms).",
		schema: `{"type":"object","properties":{"text":{"type":"string"},"ms":{"type":"integer"}}}`,
	},
	{
		name: "browser_screenshot", title: "Browser screenshot", readOnly: true,
		desc:   "Capture a JPEG screenshot of the active tab.",
		schema: `{"type":"object","properties":{}}`,
	},
	{
		name: "browser_tabs", title: "Browser tabs",
		desc:   "List, open (new), switch to, or close tabs in the isolated browser (max 10 tabs).",
		schema: `{"type":"object","properties":{"action":{"type":"string","enum":["list","new","switch","close"]},"targetId":{"type":"string"},"url":{"type":"string"}}}`,
	},
	{
		name: "browser_back", title: "Browser back",
		desc:   "Navigate back in the active tab's history.",
		schema: `{"type":"object","properties":{}}`,
	},
	{
		name: "browser_forward", title: "Browser forward",
		desc:   "Navigate forward in the active tab's history.",
		schema: `{"type":"object","properties":{}}`,
	},
	{
		name: "browser_request_human", title: "Request human help", readOnly: true,
		desc:   "Pause and ask the human to sign in, complete 2FA/CAPTCHA, or confirm a sensitive action in the Exorails live browser viewer.",
		schema: `{"type":"object","properties":{"reason":{"type":"string"}},"required":["reason"]}`,
	},
}

// addBrowser registers the isolated browser MCP tools when enabled on the gateway.
func (g *Gateway) addBrowser(srv *mcp.Server, es *envServer, ec *EnvContext) {
	if g.browser == nil || !g.browser.Enabled() || ec.Browser == nil || !ec.Browser.Enabled {
		return
	}
	for _, spec := range browserTools {
		if _, dup := es.tools[spec.name]; dup {
			continue
		}
		es.tools[spec.name] = exposedTool{}
		toolName := spec.name
		t := &mcp.Tool{
			Name:        spec.name,
			Title:       spec.title,
			Description: spec.desc,
			InputSchema: json.RawMessage(spec.schema),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: spec.readOnly},
		}
		srv.AddTool(t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return g.browserCall(ctx, req, caller(ctx, ec), toolName)
		})
	}
}

func (g *Gateway) browserCall(ctx context.Context, req *mcp.CallToolRequest, ec *EnvContext, toolName string) (*mcp.CallToolResult, error) {
	start := time.Now()
	argsRaw := req.Params.Arguments
	row := model.Call{
		TS:       start,
		OrgID:    ec.Org.ID,
		EnvID:    ec.Env.ID,
		KeyID:    &ec.Key.ID,
		ToolName: req.Params.Name,
		Agent:    agentName(req),
		InBytes:  len(argsRaw),
	}
	finish := func(status string, res *mcp.CallToolResult, errCode, errText string) {
		row.Status = status
		row.LatencyMs = int(time.Since(start).Milliseconds())
		if errCode != "" {
			row.ErrorCode = &errCode
		}
		if errText != "" {
			t := redact.Truncate(redact.String(errText), 500)
			row.ErrorText = &t
		}
		if res != nil {
			if b, err := json.Marshal(res); err == nil {
				row.OutBytes = len(b)
			}
		}
		g.calls.record(row)
		g.metrics.toolCalls.WithLabelValues(status).Inc()
		g.metrics.connectorCalls.WithLabelValues("browser", status).Inc()
	}

	// Re-check gateway membership on every call.
	if err := g.checkMembership(ctx, ec); err != nil {
		finish(model.CallAuth, nil, "forbidden", err.Error())
		return toolError(err.Error()), nil
	}

	n, err := g.usage.count(ctx, ec.Org.ID)
	if err == nil && !ec.Limits.Allows(n) {
		finish(model.CallQuota, nil, "quota", "monthly call limit reached")
		return toolError(g.quotaMessage(ec)), nil
	}

	args := map[string]any{}
	if len(argsRaw) > 0 {
		_ = json.Unmarshal(argsRaw, &args)
	}

	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	upStart := time.Now()
	res, err := g.browser.ExecTool(cctx, &ec.Org, &ec.Env, ec.Key.UserID, toolName, args)
	row.UpstreamMs = int(time.Since(upStart).Milliseconds())
	if err != nil {
		msg := redact.Truncate(redact.String(err.Error()), 400)
		finish(model.CallError, nil, "browser", msg)
		return toolError("Exorails browser: " + msg), nil
	}

	// Tool executed: count one billable call.
	total, _ := g.usage.incr(ctx, ec.Org.ID)
	if total > 0 && ec.Limits.CallCap > 0 && total >= ec.Limits.CallCap && g.usage.notifiedOnce(ctx, ec.Org.ID, "cap") {
		g.onCapReached(ec)
	}

	var content []mcp.Content
	switch {
	case res.Screenshot != nil:
		header := fmt.Sprintf("Screenshot of %s (%s)", res.Screenshot.URL, res.Screenshot.Title)
		content = append(content, &mcp.TextContent{Text: header})
		if raw, err := base64.StdEncoding.DecodeString(res.Screenshot.DataBase64); err == nil {
			content = append(content, &mcp.ImageContent{Data: raw, MIMEType: res.Screenshot.MimeType})
		}
	case res.Snapshot != nil:
		var sb strings.Builder
		fmt.Fprintf(&sb, "URL: %s\nTitle: %s\nRefs: %d", res.Snapshot.URL, res.Snapshot.Title, res.Snapshot.RefCount)
		if res.Snapshot.Truncated {
			sb.WriteString(" (truncated)")
		}
		sb.WriteString("\n\n")
		sb.WriteString(res.Snapshot.Tree)
		content = append(content, &mcp.TextContent{Text: sb.String()})
	case res.Tabs != nil:
		var sb strings.Builder
		for _, tb := range res.Tabs {
			mark := " "
			if tb.Active {
				mark = "*"
			}
			fmt.Fprintf(&sb, "%s [%s] %s — %s\n", mark, tb.ID, tb.Title, tb.URL)
		}
		content = append(content, &mcp.TextContent{Text: sb.String()})
	default:
		txt := res.Text
		if txt == "" {
			txt = "ok"
		}
		content = append(content, &mcp.TextContent{Text: txt})
	}
	out := &mcp.CallToolResult{Content: content}
	_, dlpBlocked, _ := g.applyDLP(ec, nil, req.Params.Name, out)
	if dlpBlocked {
		finish(model.CallForbidden, out, "dlp_blocked", firstText(out))
	} else {
		finish(model.CallOK, out, "", "")
	}
	return out, nil
}
