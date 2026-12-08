package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/redact"
	"github.com/Exorails/exorails/backend/internal/upstream"
)

// exposedTool maps an exposed tool name back to its upstream.
type exposedTool struct {
	server   *ServerCtx
	upstream string
}

// envServer is a built MCP server for one configuration version.
type envServer struct {
	server  *mcp.Server
	version string
	tools   map[string]exposedTool
	built   time.Time
}

// serverCache holds built servers by environment.
type serverCache struct {
	mu sync.Mutex
	m  map[string]*envServer
}

var toolNameRe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

const maxToolName = 64

// exposedName computes the name an agent sees for an upstream tool.
func exposedName(alias, tool string, prefix bool) string {
	clean := toolNameRe.ReplaceAllString(tool, "_")
	if !prefix {
		return bound(clean)
	}
	a := toolNameRe.ReplaceAllString(alias, "_")
	return bound(a + "__" + clean)
}

func bound(name string) string {
	if len(name) <= maxToolName {
		return name
	}
	h := fmt.Sprintf("%x", hash32(name))
	return name[:maxToolName-len(h)-1] + "_" + h
}

func hash32(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

// caller returns the context of the request being served. A built server is
// shared by every key of its environment, so what it captured at build time
// is the configuration, not who is calling: the key (and its person, whose
// own accounts a personal source reads) comes with each request. Without
// one, the call runs as no one.
func caller(ctx context.Context, built *EnvContext) *EnvContext {
	if ec, ok := ctx.Value(envCtxKey).(*EnvContext); ok && ec != nil && ec.Env.ID == built.Env.ID {
		return ec
	}
	anon := *built
	anon.Key.UserID = nil
	return &anon
}

// build assembles the MCP server of an environment from cached snapshots.
func (g *Gateway) build(ec *EnvContext) *envServer {
	g.servers.mu.Lock()
	if es, ok := g.servers.m[ec.Env.ID]; ok && es.version == ec.Version {
		g.servers.mu.Unlock()
		return es
	}
	g.servers.mu.Unlock()

	usePrefix := true
	switch ec.Env.ToolPrefixMode {
	case "never":
		usePrefix = false
	case "auto":
		usePrefix = len(ec.Servers) > 1
	}
	es := &envServer{version: ec.Version, tools: map[string]exposedTool{}, built: time.Now()}

	// Deterministic order: by alias then tool name (better prompt caching).
	servers := make([]*ServerCtx, 0, len(ec.Servers))
	for i := range ec.Servers {
		servers = append(servers, &ec.Servers[i])
	}
	sort.Slice(servers, func(i, j int) bool { return servers[i].Server.Alias < servers[j].Server.Alias })
	type entry struct {
		tool *mcp.Tool
		sc   *ServerCtx
		up   string
	}
	var entries []entry
	for _, sc := range servers {
		if sc.Server.Status == model.ToolStatusUnknown && len(sc.Server.ToolsSnapshot) <= 2 {
			continue // never probed successfully, nothing to expose
		}
		tools := sc.Server.Tools()
		filter := sc.Server.Filter()
		sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
		for _, t := range tools {
			if !allowed(filter, t.Name) {
				continue
			}
			name := exposedName(sc.Server.Alias, t.Name, usePrefix)
			if _, dup := es.tools[name]; dup {
				name = exposedName(sc.Server.Alias, t.Name, true)
			}
			es.tools[name] = exposedTool{server: sc, upstream: t.Name}
			tool := &mcp.Tool{Name: name, Title: t.Title, Description: describe(sc, t)}
			if len(t.InputSchema) > 0 {
				tool.InputSchema = json.RawMessage(t.InputSchema)
			} else {
				tool.InputSchema = json.RawMessage(`{"type":"object"}`)
			}
			if sc.Server.IsConnector() && sc.Server.Personal() {
				// Each person's own accounts: the call may name one.
				tool.InputSchema = withAccountArg(tool.InputSchema.(json.RawMessage))
			}
			if len(t.OutputSchema) > 0 {
				tool.OutputSchema = json.RawMessage(t.OutputSchema)
			}
			if len(t.Annotations) > 0 {
				var ann mcp.ToolAnnotations
				if json.Unmarshal(t.Annotations, &ann) == nil {
					tool.Annotations = &ann
				}
			}
			entries = append(entries, entry{tool: tool, sc: sc, up: t.Name})
		}
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "exorails", Title: "Exorails · " + ec.Env.Name, Version: g.version, WebsiteURL: "https://exorails.net"}, &mcp.ServerOptions{
		Instructions: instructions(ec, usePrefix),
		PageSize:     500,
		Capabilities: &mcp.ServerCapabilities{},
	})
	es.server = srv
	for _, e := range entries {
		sc, up := e.sc, e.up
		if sc.Server.IsConnector() {
			srv.AddTool(e.tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return g.connectorCall(ctx, req, caller(ctx, ec), sc, up)
			})
			continue
		}
		srv.AddTool(e.tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return g.proxyCall(ctx, req, caller(ctx, ec), sc, up)
		})
	}
	g.addGuides(srv, es, ec)
	g.addSkills(srv, es, ec)
	g.addBrowser(srv, es, ec)
	g.servers.mu.Lock()
	if len(g.servers.m) > 10000 {
		g.servers.m = map[string]*envServer{}
	}
	g.servers.m[ec.Env.ID] = es
	g.servers.mu.Unlock()
	return es
}

func allowed(f model.ToolFilter, name string) bool {
	switch f.Mode {
	case "allow":
		for _, n := range f.Names {
			if n == name {
				return true
			}
		}
		return false
	case "deny":
		for _, n := range f.Names {
			if n == name {
				return false
			}
		}
	}
	return true
}

// describe never leaks the upstream URL; it names the server alias only.
func describe(sc *ServerCtx, t model.ToolSnapshot) string {
	d := strings.TrimSpace(t.Description)
	label := sc.Server.Label
	if label == "" {
		label = sc.Server.Alias
	}
	if d == "" {
		return fmt.Sprintf("%s tool of the %s server.", t.Name, sc.Server.Alias)
	}
	// The server name the customer chose lets a prompt say "use billing-db"
	// even when tool names carry no prefix.
	if !strings.Contains(strings.ToLower(d), strings.ToLower(sc.Server.Alias)) {
		return fmt.Sprintf("%s [server: %s]", d, sc.Server.Alias)
	}
	return d
}

// instructions is the MCP server text an agent reads once per session: it
// names every server of the environment so prompts can refer to them.
func instructions(ec *EnvContext, usePrefix bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Tools of the %q environment, served by Exorails.", ec.Env.Name)
	if len(ec.Servers) > 0 {
		b.WriteString(" Servers: ")
		aliases := make([]string, 0, len(ec.Servers))
		for i := range ec.Servers {
			s := &ec.Servers[i].Server
			part := s.Alias
			if s.Label != "" && !strings.EqualFold(s.Label, s.Alias) {
				part += " (" + s.Label + ")"
			}
			aliases = append(aliases, part)
		}
		sort.Strings(aliases)
		b.WriteString(strings.Join(aliases, ", "))
		b.WriteString(".")
	}
	if usePrefix {
		b.WriteString(" Tool names are prefixed with the server name followed by two underscores.")
	}
	if n := enabledSkills(ec); n > 0 {
		fmt.Fprintf(&b, " The environment also provides %d procedure(s) as tools prefixed skill__: call one before starting a task it describes, and follow what it returns.", n)
	}
	return b.String()
}

// proxyCall forwards one tool call to its upstream with credentials injected.
func (g *Gateway) proxyCall(ctx context.Context, req *mcp.CallToolRequest, ec *EnvContext, sc *ServerCtx, upstreamTool string) (*mcp.CallToolResult, error) {
	start := time.Now()
	agent := agentName(req)
	row := model.Call{TS: start, OrgID: ec.Org.ID, EnvID: ec.Env.ID, KeyID: &ec.Key.ID, ToolServerID: &sc.Server.ID, ToolName: req.Params.Name, Agent: agent, InBytes: len(req.Params.Arguments)}
	// The credential values injected on this call. Errors are stripped of
	// them exactly, whatever shape they have, before reaching the agent or
	// the log; the pattern matcher is only the second line.
	var injected []string
	finish := func(status string, res *mcp.CallToolResult, errCode, errText string) {
		row.Status = status
		row.LatencyMs = int(time.Since(start).Milliseconds())
		if errCode != "" {
			row.ErrorCode = &errCode
		}
		if errText != "" {
			t := redact.Truncate(redact.Values(errText, injected), 500)
			row.ErrorText = &t
		}
		if res != nil {
			if b, err := json.Marshal(res); err == nil {
				row.OutBytes = len(b)
			}
		}
		g.calls.record(row)
		g.metrics.toolCalls.WithLabelValues(status).Inc()
	}

	// Plan cap: enforced here too (tools/call may arrive without the header
	// pre-check on some clients).
	n, err := g.usage.count(ctx, ec.Org.ID)
	if err == nil && !ec.Limits.Allows(n) {
		finish(model.CallQuota, nil, "quota", "monthly call limit reached")
		return toolError(g.quotaMessage(ec)), nil
	}

	if denied, code, reason := g.requireApproval(ctx, req, ec, sc, upstreamTool, json.RawMessage(req.Params.Arguments)); denied != nil {
		finish(model.CallForbidden, denied, code, reason)
		return denied, nil
	}

	// On a personal server the call runs under the calling person's grant.
	var grant *model.OAuthGrant
	if sc.Server.AuthMode == model.AuthOAuth {
		var denied string
		grant, denied = g.grantFor(ctx, ec, sc)
		if denied != "" {
			finish(model.CallAuth, nil, "auth", "personal account not connected")
			return toolError(denied), nil
		}
	}

	// Secrets are resolved for this call only; values are zeroed after.
	headerFn := func(hctx context.Context) (map[string]string, error) {
		h, values, err := g.resolvedHeaders(hctx, &ec.Env, sc, grant)
		if err != nil {
			return nil, err
		}
		injected = values
		return h, nil
	}
	timeout := time.Duration(ec.Env.CallTimeoutMs) * time.Millisecond
	if sc.Server.TimeoutMs != nil && *sc.Server.TimeoutMs > 0 {
		timeout = time.Duration(*sc.Server.TimeoutMs) * time.Millisecond
	}
	if timeout <= 0 || timeout > g.maxTimeout {
		timeout = g.maxTimeout
	}
	spec := upstream.Spec{URL: sc.Server.URL, Transport: sc.Server.Transport, Headers: headerFn, Timeout: 30 * time.Second}
	if sc.Server.IsViaMachine() {
		d, err := g.netFor(ec, sc)
		if err != nil {
			finish(model.CallUpstream, nil, "dial", err.Error())
			g.markStatus(sc.Server.ID, model.ToolStatusUnreachable, redact.Truncate(err.Error(), 200))
			return toolError(fmt.Sprintf("Exorails: %s could not connect (%s).", sc.Server.Alias, err.Error())), nil
		}
		spec.Net = d
	}

	// The credential resolution errors are surfaced before dialing so an
	// unauthorized OAuth grant shows as "needs authorization".
	if sc.Server.AuthMode != model.AuthNone {
		// The values are kept for the error redaction below: headerFn only
		// runs when a connection is dialed, so on a pooled one nothing else
		// would know what to strip and the exact-value backstop would be
		// inert exactly when the upstream is warm.
		_, values, err := g.resolvedHeaders(ctx, &ec.Env, sc, grant)
		switch {
		case err == nil:
			injected = values
		case errors.Is(err, creds.ErrNotAuthorized), errors.Is(err, creds.ErrGrantExpired):
			finish(model.CallAuth, nil, "auth", err.Error())
			if sc.Server.Personal() {
				return toolError(fmt.Sprintf("Exorails: your %s connection expired. Reconnect it at %s, then ask again.", sc.Server.Alias, g.connectLink(ec, sc))), nil
			}
			g.markStatus(sc.Server.ID, model.ToolStatusNeedsAuth, "credential unavailable: "+redact.String(err.Error()))
			return toolError(fmt.Sprintf("Exorails: %s needs authorization. Open the gateway in the console at %s to reconnect it.", sc.Server.Alias, g.appURL)), nil
		default:
			// The customer's authorization is intact; this side could not read
			// the credential. Sending them to reconnect would have them fix
			// something that is not broken, and marking the server needs_auth
			// would keep saying so long after the cause is gone.
			msg := redact.String(err.Error())
			finish(model.CallError, nil, "credential", msg)
			return toolError(fmt.Sprintf("Exorails: %s could not read its credential (%s). This is on Exorails, not on your authorization.", sc.Server.Alias, redact.Truncate(msg, 200))), nil
		}
	}

	conn, release, err := g.pool.acquire(ctx, poolKey(&sc.Server, grant), spec)
	if err != nil {
		finish(model.CallUpstream, nil, "dial", err.Error())
		status := model.ToolStatusUnreachable
		if upstream.IsNeedsAuth(err) {
			status = model.ToolStatusNeedsAuth
		}
		if !(sc.Server.Personal() && status == model.ToolStatusNeedsAuth) {
			g.markStatus(sc.Server.ID, status, upstream.Describe(err))
		}
		return toolError(fmt.Sprintf("Exorails: the %s server could not be reached (%s).", sc.Server.Alias, statusWord(status))), nil
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	upStart := time.Now()
	res, err := conn.CallTool(cctx, upstreamTool, req.Params.Arguments)
	row.UpstreamMs = int(time.Since(upStart).Milliseconds())
	if err != nil {
		failed := !isToolLevel(err)
		release(failed)
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			finish(model.CallTimeout, nil, "timeout", "upstream timeout")
			return toolError(fmt.Sprintf("Exorails: %s did not answer within %s.", sc.Server.Alias, timeout)), nil
		}
		msg := redact.Values(err.Error(), injected)
		if upstream.IsNeedsAuth(err) {
			finish(model.CallAuth, nil, "auth", msg)
			if sc.Server.Personal() {
				return toolError(fmt.Sprintf("Exorails: %s refused your connection. Reconnect it at %s, then ask again.", sc.Server.Alias, g.connectLink(ec, sc))), nil
			}
			g.markStatus(sc.Server.ID, model.ToolStatusNeedsAuth, "upstream rejected the credential")
			return toolError(fmt.Sprintf("Exorails: %s rejected the credential (needs authorization). Reconnect it in the dashboard.", sc.Server.Alias)), nil
		}
		finish(model.CallUpstream, nil, "upstream", msg)
		g.dispatchToolError(ec, sc, req.Params.Name, "upstream", msg)
		if failed {
			g.markStatus(sc.Server.ID, model.ToolStatusUnreachable, redact.Truncate(msg, 200))
		}
		// JSON-RPC errors from the upstream tool are relayed as tool errors
		// so the agent can read them.
		return toolError(fmt.Sprintf("Exorails: %s returned an error: %s", sc.Server.Alias, sanitizeUpstreamMessage(msg))), nil
	}
	release(false)
	// Count a billable call: the tool ran.
	total, _ := g.usage.incr(ctx, ec.Org.ID)
	if total > 0 && ec.Limits.CallCap > 0 && total >= ec.Limits.CallCap && g.usage.notifiedOnce(ctx, ec.Org.ID, "cap") {
		g.onCapReached(ec)
	}
	_, dlpBlocked, _ := g.applyDLP(ec, sc, req.Params.Name, res)
	if dlpBlocked {
		finish(model.CallForbidden, res, "dlp_blocked", firstText(res))
	} else if res.IsError {
		finish(model.CallError, res, "tool", firstText(res))
		g.dispatchToolError(ec, sc, req.Params.Name, "tool", firstText(res))
	} else {
		finish(model.CallOK, res, "", "")
	}
	if sc.Server.Status != model.ToolStatusOK {
		g.markStatus(sc.Server.ID, model.ToolStatusOK, "")
	}
	// Strip upstream _meta that could carry server identity; keep content.
	res.Meta = nil
	return res, nil
}

// toolError builds an isError result the agent can read.
func toolError(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}

func firstText(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}

// isToolLevel reports whether an error came from the tool (JSON-RPC error
// response) rather than the connection.
func isToolLevel(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "jsonrpc") || strings.Contains(msg, "invalid params") || strings.Contains(msg, "-32602") || strings.Contains(msg, "-32601")
}

func sanitizeUpstreamMessage(msg string) string {
	fields := strings.Fields(msg)
	for i, f := range fields {
		if strings.Contains(f, "://") {
			fields[i] = "<url>"
		}
	}
	return redact.Truncate(strings.Join(fields, " "), 400)
}

func statusWord(s string) string {
	switch s {
	case model.ToolStatusNeedsAuth:
		return "needs authorization"
	case model.ToolStatusUnreachable:
		return "unreachable"
	}
	return s
}

// agentName identifies the calling client for the call log.
func agentName(req *mcp.CallToolRequest) string {
	if ci := req.ClientInfo(); ci != nil && ci.Name != "" {
		return prettyAgent(ci.Name)
	}
	if req.Extra != nil {
		if ua := req.Extra.Header.Get("User-Agent"); ua != "" {
			return prettyAgent(ua)
		}
	}
	return "MCP client"
}

func prettyAgent(s string) string {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "claude"):
		return "Claude Code"
	case strings.Contains(l, "cursor"):
		return "Cursor"
	case strings.Contains(l, "codex"):
		return "Codex"
	case strings.Contains(l, "windsurf"):
		return "Windsurf"
	case strings.Contains(l, "vscode"), strings.Contains(l, "copilot"):
		return "VS Code"
	case strings.Contains(l, "gemini"):
		return "Gemini CLI"
	case strings.Contains(l, "inspector"):
		return "MCP Inspector"
	}
	if i := strings.IndexAny(s, " /("); i > 0 {
		s = s[:i]
	}
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func (g *Gateway) quotaMessage(ec *EnvContext) string {
	if ec.Limits.SpendCapCents != nil && ec.Limits.Features.Overage {
		return fmt.Sprintf("Exorails: the monthly spend cap of this organization was reached. Calls resume when the month resets or when an owner raises the cap at %s/billing.", g.appURL)
	}
	return fmt.Sprintf("Exorails: the monthly call allowance of the %s plan is used up. Calls resume when the month resets; upgrade at %s/billing to continue now.", ec.Limits.PlanName, g.appURL)
}
