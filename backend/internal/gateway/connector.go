package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/redact"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// connPool keeps one connector session per (server, configuration, secret
// version). A session holds a live connection to the customer's system,
// like an upstream MCP session does; it is dropped after idle time, when
// the environment changes, or when a call finds it broken. The decrypted
// credential is only used to open the session.
type connPool struct {
	mu      sync.Mutex
	entries map[string]*connEntry
	byEnv   map[string]map[string]struct{}
	idle    time.Duration
}

type connEntry struct {
	mu       sync.Mutex
	sess     connectors.Session
	lastUsed time.Time
	envID    string
}

func newConnPool(idle time.Duration) *connPool {
	return &connPool{entries: map[string]*connEntry{}, byEnv: map[string]map[string]struct{}{}, idle: idle}
}

func connKey(ec *EnvContext, sc *ServerCtx) string {
	rot := ""
	if sc.Secret != nil && sc.Secret.RotatedAt != nil {
		rot = sc.Secret.RotatedAt.UTC().Format(time.RFC3339Nano)
	}
	return sc.Server.ID + "|" + ec.Version + "|" + rot + "|" + string(sc.Server.ConnectorConfig)
}

// get returns the live session for a key, opening it with open() when
// needed. Concurrent calls on the same server share one session.
func (p *connPool) get(ctx context.Context, key, envID string, open func(ctx context.Context) (connectors.Session, error)) (connectors.Session, error) {
	p.mu.Lock()
	e, ok := p.entries[key]
	if !ok {
		e = &connEntry{envID: envID}
		p.entries[key] = e
		if p.byEnv[envID] == nil {
			p.byEnv[envID] = map[string]struct{}{}
		}
		p.byEnv[envID][key] = struct{}{}
	}
	p.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sess == nil {
		s, err := open(ctx)
		if err != nil {
			return nil, err
		}
		e.sess = s
	}
	e.lastUsed = time.Now()
	return e.sess, nil
}

// drop closes and forgets one session.
func (p *connPool) drop(key string) {
	p.mu.Lock()
	e, ok := p.entries[key]
	if ok {
		delete(p.entries, key)
		if m := p.byEnv[e.envID]; m != nil {
			delete(m, key)
		}
	}
	p.mu.Unlock()
	if ok {
		e.mu.Lock()
		if e.sess != nil {
			_ = e.sess.Close()
			e.sess = nil
		}
		e.mu.Unlock()
	}
}

// size reports the number of open connector sessions.
func (p *connPool) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.entries {
		e.mu.Lock()
		if e.sess != nil {
			n++
		}
		e.mu.Unlock()
	}
	return n
}

// dropEnv closes every session of an environment (configuration change).
func (p *connPool) dropEnv(envID string) {
	p.mu.Lock()
	keys := make([]string, 0, len(p.byEnv[envID]))
	for k := range p.byEnv[envID] {
		keys = append(keys, k)
	}
	p.mu.Unlock()
	for _, k := range keys {
		p.drop(k)
	}
}

// reap closes idle sessions until ctx ends.
func (p *connPool) reap(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			p.mu.Lock()
			keys := make([]string, 0, len(p.entries))
			for k := range p.entries {
				keys = append(keys, k)
			}
			p.mu.Unlock()
			for _, k := range keys {
				p.drop(k)
			}
			return
		case <-t.C:
			cut := time.Now().Add(-p.idle)
			p.mu.Lock()
			var stale []string
			for k, e := range p.entries {
				if e.lastUsed.Before(cut) {
					stale = append(stale, k)
				}
			}
			p.mu.Unlock()
			for _, k := range stale {
				p.drop(k)
			}
		}
	}
}

// openError is an Open failure with the credential removed from its text.
// A provider's classified error keeps its type, so that a rate-limited
// provider is not mistaken for a broken credential or an unreachable
// server.
func openError(err error, secret []byte) error {
	values := []string{string(secret)}
	var pe *connectors.ProviderError
	if errors.As(err, &pe) {
		cp := *pe
		cp.Msg = redact.Values(pe.Msg, values)
		return &cp
	}
	return errors.New(redact.Values(err.Error(), values))
}

// callAs is the account a personal source's call runs under, or why it
// does not run.
type callAs struct {
	grant  *model.OAuthGrant
	refuse string // what the agent reads instead of a result
	code   string // the call log's error code of a refusal; "": auth
	log    string // the call log's error text of a refusal
}

// connectorCall runs a connector tool. On a personal source it runs under
// the calling person's own accounts: the one the call names (account),
// else every account they connected for a tool that only reads (each
// answer under its account's address), else their only one; a tool that
// acts needs the account named when they connected several.
func (g *Gateway) connectorCall(ctx context.Context, req *mcp.CallToolRequest, ec *EnvContext, sc *ServerCtx, toolName string) (*mcp.CallToolResult, error) {
	args := json.RawMessage(req.Params.Arguments)
	// Evaluate human approval once per MCP tool call (before personal multi-account fan-out).
	if sc.Server.NeedsApproval(toolName) {
		start := time.Now()
		n, err := g.usage.count(ctx, ec.Org.ID)
		if err == nil && !ec.Limits.Allows(n) {
			g.calls.record(model.Call{TS: start, OrgID: ec.Org.ID, EnvID: ec.Env.ID, KeyID: &ec.Key.ID, ToolServerID: &sc.Server.ID, ToolName: req.Params.Name, Agent: agentName(req), InBytes: len(args), Status: model.CallQuota, LatencyMs: int(time.Since(start).Milliseconds())})
			return toolError(g.quotaMessage(ec)), nil
		}
		if denied, code, reason := g.requireApproval(ctx, req, ec, sc, toolName, args); denied != nil {
			t := redact.Truncate(redact.String(reason), 500)
			g.calls.record(model.Call{TS: start, OrgID: ec.Org.ID, EnvID: ec.Env.ID, KeyID: &ec.Key.ID, ToolServerID: &sc.Server.ID, ToolName: req.Params.Name, Agent: agentName(req), InBytes: len(args), Status: model.CallForbidden, LatencyMs: int(time.Since(start).Milliseconds()), ErrorCode: &code, ErrorText: &t})
			g.metrics.toolCalls.WithLabelValues(model.CallForbidden).Inc()
			g.metrics.connectorCalls.WithLabelValues(deref(sc.Server.Connector), model.CallForbidden).Inc()
			return denied, nil
		}
	}
	if sc.Server.AuthMode != model.AuthOAuth || !sc.Server.Personal() {
		return g.connectorCallAs(ctx, req, ec, sc, toolName, nil, args)
	}
	grants, denied := g.grantsFor(ctx, ec, sc)
	if denied != "" {
		return g.connectorCallAs(ctx, req, ec, sc, toolName, &callAs{refuse: denied, log: "personal account not connected"}, args)
	}
	args, named := takeAccount(args)
	targets, refuse := pickAccounts(grants, named, g.readOnly(sc, toolName), serverName(sc))
	switch {
	case refuse != "":
		return g.connectorCallAs(ctx, req, ec, sc, toolName, &callAs{refuse: refuse, code: "account", log: "account not named"}, args)
	case len(targets) == 1:
		return g.connectorCallAs(ctx, req, ec, sc, toolName, &callAs{grant: targets[0]}, args)
	}
	results := make([]*mcp.CallToolResult, len(targets))
	var wg sync.WaitGroup
	for i := range targets {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := g.connectorCallAs(ctx, req, ec, sc, toolName, &callAs{grant: targets[i]}, args)
			if err != nil || res == nil {
				res = toolError(fmt.Sprintf("Exorails: %s failed.", sc.Server.Alias))
			}
			results[i] = res
		}(i)
	}
	wg.Wait()
	return mergeAccounts(targets, results), nil
}

// connectorCallAs runs a connector tool once: under as's account on a
// personal source (or as's refusal), under the shared grant otherwise.
func (g *Gateway) connectorCallAs(ctx context.Context, req *mcp.CallToolRequest, ec *EnvContext, sc *ServerCtx, toolName string, as *callAs, args json.RawMessage) (*mcp.CallToolResult, error) {
	start := time.Now()
	agent := agentName(req)
	connector := deref(sc.Server.Connector)
	row := model.Call{TS: start, OrgID: ec.Org.ID, EnvID: ec.Env.ID, KeyID: &ec.Key.ID, ToolServerID: &sc.Server.ID, ToolName: req.Params.Name, Agent: agent, InBytes: len(args)}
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
		g.metrics.connectorCalls.WithLabelValues(connector, status).Inc()
	}

	n, err := g.usage.count(ctx, ec.Org.ID)
	if err == nil && !ec.Limits.Allows(n) {
		finish(model.CallQuota, nil, "quota", "monthly call limit reached")
		return toolError(g.quotaMessage(ec)), nil
	}
	c, ok := connectors.Get(deref(sc.Server.Connector))
	if !ok {
		finish(model.CallUpstream, nil, "connector", "unknown connector")
		return toolError(fmt.Sprintf("Exorails: %s uses a connector this gateway does not know.", sc.Server.Alias)), nil
	}
	cfg := connectors.Config(sc.Server.ConnectorOptions())
	// "scoped" limited a document source to the folders of a knowledge
	// index that no longer exists: no option of a stored row may bring it
	// back.
	delete(cfg, "scoped")
	key := connKey(ec, sc)
	var token string
	if sc.Server.AuthMode == model.AuthOAuth {
		// A SaaS connector: the session carries the grant's access token. A
		// refreshed token changes the key, so the next call opens a fresh
		// session and the one holding the old token idles out. On a personal
		// source the grant is the calling person's own.
		grant := sc.Grant
		if as != nil {
			if as.refuse != "" {
				status, code := model.CallAuth, "auth"
				if as.code != "" {
					status, code = model.CallError, as.code
				}
				finish(status, nil, code, as.log)
				return toolError(as.refuse), nil
			}
			grant = as.grant
		}
		tok, err := g.creds.AccessToken(ctx, &ec.Env, &creds.Material{Server: sc.Server, Grant: grant})
		switch {
		case err == nil:
		case errors.Is(err, creds.ErrNotAuthorized), errors.Is(err, creds.ErrGrantExpired):
			msg := redact.String(err.Error())
			finish(model.CallUpstream, nil, "auth", msg)
			if sc.Server.Personal() {
				which := sc.Server.Alias
				if grant != nil && grant.Account() != "" {
					which += " (" + grant.Account() + ")"
				}
				return toolError(fmt.Sprintf("Exorails: your %s connection could not be used (%s). Reconnect it at %s, then try again.", which, msg, g.connectLink(ec, sc))), nil
			}
			g.markStatus(sc.Server.ID, model.ToolStatusNeedsAuth, redact.Truncate(msg, 200))
			return toolError(fmt.Sprintf("Exorails: %s is not authorized (%s). Authorize it again from the gateway's tools in the console.", sc.Server.Alias, msg)), nil
		default:
			// The authorization is intact; the token could not be refreshed
			// right now (the provider is down or throttling, the request was
			// cancelled) or this side could not read it. Sending an admin to
			// reconnect would have them fix something that is not broken.
			finish(model.CallError, nil, "credential", redact.String(err.Error()))
			return toolError(fmt.Sprintf("Exorails: %s could not use its authorization right now; try again in a moment.", sc.Server.Alias)), nil
		}
		token = tok
		key += "|" + ids.Hash(tok)[:16]
	}
	sess, err := g.conns.get(ctx, key, ec.Env.ID, func(octx context.Context) (connectors.Session, error) {
		openStart := time.Now()
		var v []byte
		switch {
		case token != "":
			v = []byte(token)
			defer vault.Zero(v)
		case sc.Secret != nil:
			var err error
			v, err = g.creds.SecretValue(&ec.Env, sc.Secret)
			if err != nil {
				return nil, err
			}
			defer vault.Zero(v)
		}
		octx, cancel := context.WithTimeout(octx, 20*time.Second)
		defer cancel()
		d, err := g.netFor(ec, sc)
		if err != nil {
			return nil, err
		}
		s, err := c.Open(octx, d, cfg, v)
		if err != nil {
			// The credential is in hand here and nowhere else: a driver that
			// echoes its connection string would otherwise reach the agent
			// with only the pattern matcher between them. It is stripped
			// exactly, while the value is still in scope and before it is
			// zeroed.
			return nil, openError(err, v)
		}
		g.metrics.connectorOpen.WithLabelValues(connector).Observe(time.Since(openStart).Seconds())
		return s, nil
	})
	if err != nil {
		msg := redact.String(err.Error())
		if connectors.IsRateLimited(err) {
			// The provider asks to slow down: the server is fine.
			finish(model.CallUpstream, nil, "rate_limited", msg)
			return toolError(fmt.Sprintf("Exorails: %s is rate limited by its provider right now; try again in a minute.", sc.Server.Alias)), nil
		}
		status := model.ToolStatusUnreachable
		var pe *connectors.ProviderError
		if connectors.IsKind(err, connectors.ErrKindAuth) || (!errors.As(err, &pe) && strings.Contains(strings.ToLower(msg), "authentication")) {
			status = model.ToolStatusNeedsAuth
		}
		finish(model.CallUpstream, nil, "connect", msg)
		if !(sc.Server.Personal() && status == model.ToolStatusNeedsAuth) {
			g.markStatus(sc.Server.ID, status, redact.Truncate(msg, 200))
		}
		return toolError(fmt.Sprintf("Exorails: %s could not connect (%s).", sc.Server.Alias, msg)), nil
	}

	timeout := time.Duration(ec.Env.CallTimeoutMs) * time.Millisecond
	if sc.Server.TimeoutMs != nil && *sc.Server.TimeoutMs > 0 {
		timeout = time.Duration(*sc.Server.TimeoutMs) * time.Millisecond
	}
	if timeout <= 0 || timeout > g.maxTimeout {
		timeout = g.maxTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	upStart := time.Now()
	res, err := sess.Call(cctx, toolName, args)
	row.UpstreamMs = int(time.Since(upStart).Milliseconds())
	if err != nil {
		if errors.Is(err, connectors.ErrUnknownTool) {
			finish(model.CallError, nil, "tool", "unknown tool")
			return toolError(fmt.Sprintf("Exorails: %s has no tool named %s.", sc.Server.Alias, toolName)), nil
		}
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			finish(model.CallTimeout, nil, "timeout", "connector timeout")
			return toolError(fmt.Sprintf("Exorails: %s did not answer within %s.", sc.Server.Alias, timeout)), nil
		}
		// A transport failure: drop the session so the next call reconnects.
		g.conns.drop(key)
		msg := redact.String(err.Error())
		finish(model.CallUpstream, nil, "connector", msg)
		g.dispatchToolError(ec, sc, req.Params.Name, "connector", msg)
		g.markStatus(sc.Server.ID, model.ToolStatusUnreachable, redact.Truncate(msg, 200))
		return toolError(fmt.Sprintf("Exorails: %s failed: %s", sc.Server.Alias, redact.Truncate(msg, 300))), nil
	}
	// The tool ran: billable once.
	total, _ := g.usage.incr(ctx, ec.Org.ID)
	if total > 0 && ec.Limits.CallCap > 0 && total >= ec.Limits.CallCap && g.usage.notifiedOnce(ctx, ec.Org.ID, "cap") {
		g.onCapReached(ec)
	}
	out := &mcp.CallToolResult{IsError: res.IsError, Content: []mcp.Content{&mcp.TextContent{Text: res.Text}}}
	_, dlpBlocked, _ := g.applyDLP(ec, sc, req.Params.Name, out)
	if dlpBlocked {
		finish(model.CallForbidden, out, "dlp_blocked", firstText(out))
	} else if out.IsError {
		finish(model.CallError, out, "tool", firstText(out))
		g.dispatchToolError(ec, sc, req.Params.Name, "tool", firstText(out))
	} else {
		finish(model.CallOK, out, "", "")
	}
	// A call that ran proves the server works.
	if sc.Server.Status != model.ToolStatusOK {
		g.markStatus(sc.Server.ID, model.ToolStatusOK, "")
	}
	return out, nil
}
