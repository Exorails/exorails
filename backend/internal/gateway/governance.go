package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/redact"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

// ApprovalDecisionChannel returns the Redis Pub/Sub channel notified when an
// admin approves or denies a pending tool approval.
func ApprovalDecisionChannel(id string) string {
	return "approval:decided:" + id
}

// applyDLP scrubs or blocks sensitive data in MCP tool outputs according to the
// environment's DLP settings. Returns (redactions, blocked, categories).
func (g *Gateway) applyDLP(ec *EnvContext, sc *ServerCtx, exposedTool string, res *mcp.CallToolResult) (int, bool, []string) {
	if !ec.Env.DLPEnabled || res == nil || len(res.Content) == 0 {
		return 0, false, nil
	}
	pol := decodeDLPPolicy(ec.Env.DLPConfig)
	total := 0
	var cats []string
	addCats := func(more []string) {
		for _, c := range more {
			seen := false
			for _, x := range cats {
				if x == c {
					seen = true
					break
				}
			}
			if !seen {
				cats = append(cats, c)
			}
		}
	}

	for i, content := range res.Content {
		tc, ok := content.(*mcp.TextContent)
		if !ok || tc == nil || tc.Text == "" {
			continue
		}
		out := redact.ApplyDLP(tc.Text, pol)
		if out.Redactions == 0 {
			continue
		}
		total += out.Redactions
		addCats(out.Categories)
		if out.Blocked {
			msg := fmt.Sprintf("Exorails DLP blocked the output of %s because it matched sensitive data rules (%s).", exposedTool, strings.Join(cats, ", "))
			res.IsError = true
			res.Content = []mcp.Content{&mcp.TextContent{Text: msg}}
			g.dispatchDLPAlert(ec, sc, exposedTool, total, true, cats)
			return total, true, cats
		}
		res.Content[i] = &mcp.TextContent{Text: out.Text}
	}
	if total > 0 {
		g.dispatchDLPAlert(ec, sc, exposedTool, total, false, cats)
	}
	return total, false, cats
}

func decodeDLPPolicy(raw json.RawMessage) redact.DLPPolicy {
	pol := redact.DefaultDLPPolicy()
	if len(raw) > 2 {
		_ = json.Unmarshal(raw, &pol)
	}
	if pol.Mode == "" {
		pol.Mode = redact.DLPModeRedact
	}
	return pol
}

func (g *Gateway) dispatchDLPAlert(ec *EnvContext, sc *ServerCtx, toolName string, count int, blocked bool, cats []string) {
	if g.webhooks == nil {
		return
	}
	action := "redacted"
	sev := "warn"
	if blocked {
		action = "blocked"
		sev = "bad"
	}
	alias := ""
	if sc != nil {
		alias = sc.Server.Alias
	}
	g.webhooks.DispatchAsync(webhooks.Event{
		Type:     webhooks.EventDLPRedacted,
		OrgID:    ec.Org.ID,
		EnvID:    ec.Env.ID,
		EnvName:  ec.Env.Name,
		Title:    fmt.Sprintf("DLP %s sensitive output", action),
		Summary:  fmt.Sprintf("Gateway %q %s %d match(es) (%s) from tool %s.", ec.Env.Name, action, count, strings.Join(cats, ", "), toolName),
		Severity: sev,
		URL:      g.appURL + "/gateways/" + ec.Env.Slug + "/activity",
		Data: map[string]any{
			"tool":        toolName,
			"serverAlias": alias,
			"action":      action,
			"redactions":  count,
			"categories":  cats,
		},
	})
}

func (g *Gateway) dispatchToolError(ec *EnvContext, sc *ServerCtx, toolName, code, detail string) {
	if g.webhooks == nil {
		return
	}
	alias := ""
	if sc != nil {
		alias = sc.Server.Alias
	}
	g.webhooks.DispatchAsync(webhooks.Event{
		Type:     webhooks.EventToolError,
		OrgID:    ec.Org.ID,
		EnvID:    ec.Env.ID,
		EnvName:  ec.Env.Name,
		Title:    fmt.Sprintf("Tool error on %s", toolName),
		Summary:  redact.Truncate(redact.String(detail), 300),
		Severity: "bad",
		URL:      g.appURL + "/gateways/" + ec.Env.Slug + "/activity",
		Data: map[string]any{
			"tool":        toolName,
			"serverAlias": alias,
			"errorCode":   code,
		},
	})
}

// requireApproval pauses an MCP tool call until an org admin approves or denies
// it (or until the configured timeout expires). Returns (nil, "", "") when
// approved or not required; otherwise returns the MCP error result + call log
// error code & text.
func (g *Gateway) requireApproval(ctx context.Context, req *mcp.CallToolRequest, ec *EnvContext, sc *ServerCtx, upstreamTool string, rawArgs json.RawMessage) (*mcp.CallToolResult, string, string) {
	if sc == nil || !sc.Server.NeedsApproval(upstreamTool) {
		return nil, "", ""
	}
	timeoutSec := sc.Server.ApprovalTimeoutSeconds
	if timeoutSec < 30 {
		timeoutSec = 300
	}
	if timeoutSec > 1800 {
		timeoutSec = 1800
	}
	timeout := time.Duration(timeoutSec) * time.Second

	requesterLabel := ec.Key.Label
	if ec.Key.UserID != nil {
		if u, err := g.st.UserByID(ctx, *ec.Key.UserID); err == nil {
			if u.Name != "" {
				requesterLabel = u.Name + " <" + u.Email + ">"
			} else {
				requesterLabel = u.Email
			}
		}
	}
	if requesterLabel == "" {
		requesterLabel = "Gateway token " + ec.Key.TokenPrefix
	}

	redactedArgs, argsText := redactArgsPreview(rawArgs)
	agent := agentName(req)
	exposed := req.Params.Name
	if exposed == "" {
		exposed = upstreamTool
	}

	appr, err := g.st.CreateToolApproval(ctx, store.NewApproval{
		OrgID:             ec.Org.ID,
		EnvID:             ec.Env.ID,
		ToolServerID:      sc.Server.ID,
		ToolName:          upstreamTool,
		ExposedName:       exposed,
		ServerAlias:       sc.Server.Alias,
		ArgumentsRedacted: redactedArgs,
		RequestedBy:       ec.Key.UserID,
		RequestedByLabel:  requesterLabel,
		Agent:             agent,
		ExpiresAt:         time.Now().Add(timeout),
	})
	if err != nil {
		slog.Error("gateway: create tool approval", "env", ec.Env.ID, "tool", upstreamTool, "err", err)
		return toolError("Exorails: could not initiate human approval for this call."), "approval_error", err.Error()
	}

	// Subscribe to decision wake-ups BEFORE dispatching webhooks/emails so an
	// instant approval cannot race ahead of our listener.
	var pubsubMsg <-chan string
	var cleanupSub func()
	if g.rdb != nil {
		ps := g.rdb.Subscribe(ctx, ApprovalDecisionChannel(appr.ID))
		ch := make(chan string, 1)
		go func() {
			defer close(ch)
			for msg := range ps.Channel() {
				select {
				case ch <- msg.Payload:
				default:
				}
			}
		}()
		pubsubMsg = ch
		cleanupSub = func() { _ = ps.Close() }
	} else {
		cleanupSub = func() {}
	}
	defer cleanupSub()

	approvalURL := strings.TrimRight(g.appURL, "/") + "/approvals"

	// Notify via organization webhooks.
	if g.webhooks != nil {
		g.webhooks.DispatchAsync(webhooks.Event{
			Type:     webhooks.EventApprovalRequested,
			OrgID:    ec.Org.ID,
			EnvID:    ec.Env.ID,
			EnvName:  ec.Env.Name,
			Title:    fmt.Sprintf("Approval required: %s", exposed),
			Summary:  fmt.Sprintf("%s requested tool %s on gateway %q. Waiting up to %ds for admin approval.", requesterLabel, exposed, ec.Env.Name, timeoutSec),
			Severity: "warn",
			URL:      approvalURL,
			Data: map[string]any{
				"approvalId":  appr.ID,
				"tool":        exposed,
				"upstream":    upstreamTool,
				"serverAlias": sc.Server.Alias,
				"requestedBy": requesterLabel,
				"agent":       agent,
				"arguments":   argsText,
				"expiresAt":   appr.ExpiresAt.UTC().Format(time.RFC3339),
			},
		})
	}

	// Notify org owners & admins by email in the background.
	if g.mailer != nil {
		go g.emailApprovalRequest(ec, sc.Server.Alias, exposed, requesterLabel, argsText, approvalURL)
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	poll := time.NewTicker(1500 * time.Millisecond)
	defer poll.Stop()

	check := func() (*model.ToolApproval, error) {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return g.st.ToolApprovalByID(cctx, appr.ID)
	}

	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = g.st.FinalizePendingApproval(fctx, appr.ID, model.ApprovalCanceled)
			cancel()
			return toolError("Exorails: call cancelled while waiting for approval."), "approval_canceled", "caller disconnected while awaiting approval"

		case <-deadline.C:
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = g.st.FinalizePendingApproval(fctx, appr.ID, model.ApprovalExpired)
			cancel()
			g.dispatchDeniedWebhook(ec, sc, exposed, requesterLabel, "approval request timed out")
			return toolError(fmt.Sprintf("Exorails: approval timed out after %d seconds for %s. Ask an administrator to approve future calls at %s.", timeoutSec, exposed, approvalURL)), "approval_timeout", "approval timed out"

		case _, ok := <-pubsubMsg:
			if !ok {
				pubsubMsg = nil
				continue
			}
			cur, err := check()
			if err != nil || cur.Status == model.ApprovalPending {
				continue
			}
			return g.handleApprovalVerdict(ec, sc, exposed, requesterLabel, cur)

		case <-poll.C:
			cur, err := check()
			if err != nil || cur.Status == model.ApprovalPending {
				continue
			}
			return g.handleApprovalVerdict(ec, sc, exposed, requesterLabel, cur)
		}
	}
}

func (g *Gateway) handleApprovalVerdict(ec *EnvContext, sc *ServerCtx, exposed, requesterLabel string, cur *model.ToolApproval) (*mcp.CallToolResult, string, string) {
	switch cur.Status {
	case model.ApprovalApproved:
		return nil, "", ""
	case model.ApprovalDenied:
		reason := "denied by an administrator"
		msg := fmt.Sprintf("Exorails: an administrator denied this call to %s.", exposed)
		if note := strings.TrimSpace(cur.DecisionNote); note != "" {
			reason = "denied: " + note
			msg = fmt.Sprintf("Exorails: an administrator denied this call to %s (%s).", exposed, redact.Truncate(redact.String(note), 200))
		}
		g.dispatchDeniedWebhook(ec, sc, exposed, requesterLabel, reason)
		return toolError(msg), "approval_denied", reason
	default:
		g.dispatchDeniedWebhook(ec, sc, exposed, requesterLabel, "approval "+cur.Status)
		return toolError(fmt.Sprintf("Exorails: approval for %s ended with status %s.", exposed, cur.Status)), "approval_" + cur.Status, "approval " + cur.Status
	}
}

func (g *Gateway) dispatchDeniedWebhook(ec *EnvContext, sc *ServerCtx, toolName, requester, reason string) {
	if g.webhooks == nil {
		return
	}
	alias := ""
	if sc != nil {
		alias = sc.Server.Alias
	}
	g.webhooks.DispatchAsync(webhooks.Event{
		Type:     webhooks.EventToolDenied,
		OrgID:    ec.Org.ID,
		EnvID:    ec.Env.ID,
		EnvName:  ec.Env.Name,
		Title:    fmt.Sprintf("Tool call denied: %s", toolName),
		Summary:  fmt.Sprintf("Call to %s on gateway %q by %s was denied (%s).", toolName, ec.Env.Name, requester, reason),
		Severity: "warn",
		URL:      g.appURL + "/approvals",
		Data: map[string]any{
			"tool":        toolName,
			"serverAlias": alias,
			"requestedBy": requester,
			"reason":      reason,
		},
	})
}

func (g *Gateway) emailApprovalRequest(ec *EnvContext, alias, toolName, requester, argsPreview, link string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	members, err := g.st.Members(ctx, ec.Org.ID)
	if err != nil {
		return
	}
	for _, m := range members {
		if m.Role != model.RoleOwner && m.Role != model.RoleAdmin {
			continue
		}
		msg := mailer.ToolApprovalRequested(m.Email, ec.Env.Name, alias, toolName, requester, redact.Truncate(argsPreview, 400), link)
		if err := g.mailer.Send(ctx, msg); err != nil {
			slog.Warn("gateway: approval email", "err", err)
		}
	}
}

// redactArgsPreview scrubs secrets from tool call arguments and bounds the
// stored JSON preview to 4 KiB.
func redactArgsPreview(raw json.RawMessage) (json.RawMessage, string) {
	if len(raw) == 0 {
		return json.RawMessage("{}"), "{}"
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		s := redact.Truncate(redact.String(string(raw)), 2048)
		b, _ := json.Marshal(map[string]any{"raw": s})
		return b, string(b)
	}
	cleaned := redactAny(parsed)
	b, err := json.Marshal(cleaned)
	if err != nil {
		return json.RawMessage("{}"), "{}"
	}
	if len(b) > 4096 {
		s := redact.Truncate(string(b), 3800)
		b, _ = json.Marshal(map[string]any{"truncated": s})
	}
	return b, string(b)
}

func redactAny(v any) any {
	switch x := v.(type) {
	case string:
		return redact.Truncate(redact.String(x), 1024)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "apikey") || strings.Contains(lk, "api_key") || strings.Contains(lk, "private_key") || strings.Contains(lk, "passphrase") {
				out[k] = "[redacted]"
				continue
			}
			out[k] = redactAny(val)
		}
		return out
	case []any:
		out := make([]any, 0, min(len(x), 50))
		for i, item := range x {
			if i >= 50 {
				break
			}
			out = append(out, redactAny(item))
		}
		return out
	default:
		return v
	}
}
