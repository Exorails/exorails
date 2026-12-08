package browserd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	MaxSnapshotBytes = 32 * 1024
	MaxTabs          = 10
	MaxWaitDuration  = 15 * time.Second
)

// TabInfo is one open browser tab.
type TabInfo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// SnapshotResult is the structured accessibility view returned to an MCP agent.
type SnapshotResult struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Tree      string `json:"tree"`
	Truncated bool   `json:"truncated,omitempty"`
	RefCount  int    `json:"refCount"`
}

// ScreenshotResult is a bounded JPEG capture of the active tab.
type ScreenshotResult struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	MimeType   string `json:"mimeType"`
	DataBase64 string `json:"dataBase64"`
}

// Driver defines the closed set of semantic operations a browser session
// supports. Raw CDP commands and arbitrary JS evaluation are never exposed.
type Driver interface {
	Navigate(ctx context.Context, targetURL string, policy DomainPolicy) (SnapshotResult, error)
	Snapshot(ctx context.Context, maxBytes int) (SnapshotResult, error)
	Click(ctx context.Context, ref string) (string, error)
	Type(ctx context.Context, ref, text string, clearFirst, submit bool) (string, error)
	Select(ctx context.Context, ref, value string) (string, error)
	Press(ctx context.Context, key string) error
	Scroll(ctx context.Context, direction string, amount int) error
	Wait(ctx context.Context, text string, ms int) (string, error)
	Screenshot(ctx context.Context) (ScreenshotResult, error)
	Tabs(ctx context.Context, action, targetID, newURL string, policy DomainPolicy) ([]TabInfo, error)
	Back(ctx context.Context) error
	Forward(ctx context.Context) error
	CurrentURL(ctx context.Context) (string, string, error)
	CloseBrowser(ctx context.Context) error
	Close() error
}

// CDPDriver implements Driver over Chromium's private CDP endpoint on the
// isolated Docker bridge. Only safe semantic CDP methods are called.
type CDPDriver struct {
	baseHTTP string // e.g. http://172.30.0.2:9222
	client   *http.Client

	mu       sync.Mutex
	activeID string
	refs     map[string]int64 // "@e1" -> backendDOMNodeId (from latest snapshot)
}

// NewCDPDriver connects lazily to a container's private CDP endpoint.
func NewCDPDriver(hostPort string) *CDPDriver {
	return &CDPDriver{
		baseHTTP: "http://" + hostPort,
		client:   &http.Client{Timeout: 10 * time.Second},
		refs:     map[string]int64{},
	}
}

func (d *CDPDriver) Close() error { return nil }

// cdpTarget is one entry of GET /json/list.
type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// cdpVersion is GET /json/version.
type cdpVersion struct {
	Browser              string `json:"Browser"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (d *CDPDriver) httpGetJSON(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseHTTP+path, nil)
	if err != nil {
		return err
	}
	// Chromium checks the Host header on /json/* and requires loopback or IP.
	req.Host = "127.0.0.1:9222"
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("cdp %s HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

// rewriteWS rewrites Chromium's ws://127.0.0.1:9222/... URL to the container's bridge IP.
func (d *CDPDriver) rewriteWS(wsURL string) string {
	hostPort := strings.TrimPrefix(d.baseHTTP, "http://")
	for _, p := range []string{"ws://127.0.0.1:9222", "ws://localhost:9222", "ws://0.0.0.0:9222"} {
		if strings.HasPrefix(wsURL, p) {
			return "ws://" + hostPort + strings.TrimPrefix(wsURL, p)
		}
	}
	return wsURL
}

func (d *CDPDriver) pageTargets(ctx context.Context) ([]cdpTarget, error) {
	var all []cdpTarget
	if err := d.httpGetJSON(ctx, "/json/list", &all); err != nil {
		return nil, err
	}
	pages := make([]cdpTarget, 0, len(all))
	for _, t := range all {
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		if strings.HasPrefix(t.URL, "chrome://") || strings.HasPrefix(t.URL, "chrome-untrusted://") || strings.HasPrefix(t.URL, "devtools://") {
			continue
		}
		pages = append(pages, t)
	}
	return pages, nil
}

func (d *CDPDriver) activeTarget(ctx context.Context) (cdpTarget, error) {
	pages, err := d.pageTargets(ctx)
	if err != nil {
		return cdpTarget{}, err
	}
	if len(pages) == 0 {
		return cdpTarget{}, errors.New("no open browser tab")
	}
	d.mu.Lock()
	want := d.activeID
	d.mu.Unlock()
	if want != "" {
		for _, p := range pages {
			if p.ID == want {
				return p, nil
			}
		}
	}
	d.mu.Lock()
	d.activeID = pages[0].ID
	d.mu.Unlock()
	return pages[0], nil
}

// cdpConn is a single short-lived request/response WebSocket session to a target.
type cdpConn struct {
	ws   *websocket.Conn
	next atomic.Int64
}

func (d *CDPDriver) dialWS(ctx context.Context, wsURL string) (*cdpConn, error) {
	bridgeTarget := strings.TrimPrefix(d.baseHTTP, "http://")
	wsClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dctx, network, bridgeTarget)
			},
		},
	}
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: wsClient,
	})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(16 * 1024 * 1024) // 16 MiB for AX trees / screenshots
	return &cdpConn{ws: ws}, nil
}

func (c *cdpConn) close() { _ = c.ws.Close(websocket.StatusNormalClosure, "") }

func (c *cdpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.next.Add(1)
	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if err := c.ws.Write(ctx, websocket.MessageText, b); err != nil {
		return nil, err
	}
	for {
		_, msg, err := c.ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		var env struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(msg, &env); err != nil {
			continue
		}
		if env.ID != id {
			continue // ignore async CDP events
		}
		if env.Error != nil {
			return nil, fmt.Errorf("cdp %s: %s (%d)", method, env.Error.Message, env.Error.Code)
		}
		return env.Result, nil
	}
}

func (d *CDPDriver) withPage(ctx context.Context, fn func(c *cdpConn, target cdpTarget) error) error {
	t, err := d.activeTarget(ctx)
	if err != nil {
		return err
	}
	c, err := d.dialWS(ctx, t.WebSocketDebuggerURL)
	if err != nil {
		return err
	}
	defer c.close()
	return fn(c, t)
}

func (d *CDPDriver) withBrowser(ctx context.Context, fn func(c *cdpConn) error) error {
	var ver cdpVersion
	if err := d.httpGetJSON(ctx, "/json/version", &ver); err != nil {
		return err
	}
	c, err := d.dialWS(ctx, ver.WebSocketDebuggerURL)
	if err != nil {
		return err
	}
	defer c.close()
	return fn(c)
}

func (d *CDPDriver) CurrentURL(ctx context.Context) (string, string, error) {
	t, err := d.activeTarget(ctx)
	if err != nil {
		return "", "", err
	}
	return t.URL, t.Title, nil
}

func (d *CDPDriver) Navigate(ctx context.Context, targetURL string, policy DomainPolicy) (SnapshotResult, error) {
	u, err := policy.ValidateNavigation(targetURL)
	if err != nil {
		return SnapshotResult{}, err
	}
	err = d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		if _, err := c.call(ctx, "Page.enable", nil); err != nil {
			return err
		}
		raw, err := c.call(ctx, "Page.navigate", map[string]any{"url": u.String()})
		if err != nil {
			return err
		}
		var res struct {
			ErrorText string `json:"errorText"`
		}
		_ = json.Unmarshal(raw, &res)
		if res.ErrorText != "" {
			return fmt.Errorf("navigation failed: %s", res.ErrorText)
		}
		// Wait briefly for initial paint / network settle.
		waitReady(ctx, c, 8*time.Second)
		return nil
	})
	if err != nil {
		return SnapshotResult{}, err
	}
	return d.Snapshot(ctx, MaxSnapshotBytes)
}

func waitReady(ctx context.Context, c *cdpConn, max time.Duration) {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		raw, err := c.call(ctx, "Runtime.evaluate", map[string]any{
			"expression":    "document.readyState",
			"returnByValue": true,
		})
		if err == nil {
			var res struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			_ = json.Unmarshal(raw, &res)
			if res.Result.Value == "complete" || res.Result.Value == "interactive" {
				// Short settle for dynamic SPAs
				select {
				case <-time.After(250 * time.Millisecond):
				case <-ctx.Done():
				}
				return
			}
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}
}

type axValue struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

type axProperty struct {
	Name  string  `json:"name"`
	Value axValue `json:"value"`
}

type axNode struct {
	NodeID           string       `json:"nodeId"`
	Ignored          bool         `json:"ignored"`
	Role             axValue      `json:"role"`
	Name             axValue      `json:"name"`
	Value            axValue      `json:"value"`
	Description      axValue      `json:"description"`
	Properties       []axProperty `json:"properties"`
	ChildIDs         []string     `json:"childIds"`
	BackendDOMNodeID int64        `json:"backendDOMNodeId"`
}

var interactiveRoles = map[string]bool{
	"link": true, "button": true, "textbox": true, "searchbox": true,
	"combobox": true, "listbox": true, "option": true, "checkbox": true,
	"radio": true, "switch": true, "tab": true, "menuitem": true,
	"menuitemcheckbox": true, "menuitemradio": true, "slider": true,
	"spinbutton": true, "treeitem": true,
}

var structuralSkipRoles = map[string]bool{
	"generic": true, "none": true, "presentation": true, "InlineTextBox": true,
	"LineBreak": true, "LayoutTable": true, "LayoutTableRow": true, "LayoutTableCell": true,
}

func (d *CDPDriver) Snapshot(ctx context.Context, maxBytes int) (SnapshotResult, error) {
	if maxBytes <= 0 || maxBytes > MaxSnapshotBytes {
		maxBytes = MaxSnapshotBytes
	}
	var out SnapshotResult
	newRefs := map[string]int64{}

	err := d.withPage(ctx, func(c *cdpConn, t cdpTarget) error {
		out.URL = t.URL
		out.Title = t.Title
		_, _ = c.call(ctx, "Accessibility.enable", nil)
		raw, err := c.call(ctx, "Accessibility.getFullAXTree", nil)
		if err != nil {
			return err
		}
		var tree struct {
			Nodes []axNode `json:"nodes"`
		}
		if err := json.Unmarshal(raw, &tree); err != nil {
			return err
		}
		// Identify password DOM nodes so their values are strictly redacted.
		pwNodes := d.findPasswordBackendIDs(ctx, c)

		byID := make(map[string]axNode, len(tree.Nodes))
		for _, n := range tree.Nodes {
			byID[n.NodeID] = n
		}
		if len(tree.Nodes) == 0 {
			return nil
		}

		var sb strings.Builder
		refSeq := 0
		var walk func(id string, depth int)
		walk = func(id string, depth int) {
			if sb.Len() >= maxBytes {
				out.Truncated = true
				return
			}
			n, ok := byID[id]
			if !ok {
				return
			}
			role := fmtVal(n.Role.Value)
			name := strings.TrimSpace(fmtVal(n.Name.Value))
			val := fmtVal(n.Value.Value)

			isPassword := pwNodes[n.BackendDOMNodeID] || isAXPassword(n)
			if isPassword {
				if val != "" {
					val = "[redacted]"
				}
			}

			emit := !n.Ignored && !structuralSkipRoles[role]
			if role == "StaticText" && name == "" {
				emit = false
			}
			if role == "RootWebArea" {
				if name != "" {
					out.Title = name
				}
				for _, cid := range n.ChildIDs {
					walk(cid, 0)
				}
				return
			}

			nextDepth := depth
			if emit {
				refTag := ""
				if interactiveRoles[role] && n.BackendDOMNodeID > 0 {
					refSeq++
					ref := fmt.Sprintf("@e%d", refSeq)
					newRefs[ref] = n.BackendDOMNodeID
					refTag = " [" + ref + "]"
				}
				if refTag != "" || name != "" || val != "" || role == "heading" || role == "img" {
					indent := strings.Repeat("  ", min(depth, 10))
					line := indent + role + refTag
					if isPassword {
						line += " (password)"
					}
					if name != "" {
						line += " " + fmt.Sprintf("%q", clipText(name, 200))
					}
					if val != "" {
						line += " value=" + fmt.Sprintf("%q", clipText(val, 200))
					}
					if props := summarizeProps(n.Properties); props != "" {
						line += " " + props
					}
					line += "\n"
					if sb.Len()+len(line) > maxBytes {
						out.Truncated = true
						return
					}
					sb.WriteString(line)
					nextDepth = depth + 1
				}
			}
			for _, cid := range n.ChildIDs {
				walk(cid, nextDepth)
			}
		}
		walk(tree.Nodes[0].NodeID, 0)
		out.Tree = sb.String()
		out.RefCount = refSeq
		return nil
	})
	if err != nil {
		return SnapshotResult{}, err
	}
	d.mu.Lock()
	d.refs = newRefs
	d.mu.Unlock()
	return out, nil
}

// findPasswordBackendIDs locates all password/sensitive inputs using DOM APIs
// (never user JS) so Snapshot redacts their values even if Chromium AX exposes them.
func (d *CDPDriver) findPasswordBackendIDs(ctx context.Context, c *cdpConn) map[int64]bool {
	out := map[int64]bool{}
	docRaw, err := c.call(ctx, "DOM.getDocument", map[string]any{"depth": 0})
	if err != nil {
		return out
	}
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := json.Unmarshal(docRaw, &doc); err != nil || doc.Root.NodeID == 0 {
		return out
	}
	qRaw, err := c.call(ctx, "DOM.querySelectorAll", map[string]any{
		"nodeId":   doc.Root.NodeID,
		"selector": `input[type="password"], input[autocomplete*="password"], input[autocomplete="one-time-code"], input[autocomplete^="cc-"]`,
	})
	if err != nil {
		return out
	}
	var q struct {
		NodeIDs []int64 `json:"nodeIds"`
	}
	_ = json.Unmarshal(qRaw, &q)
	for _, nid := range q.NodeIDs {
		descRaw, err := c.call(ctx, "DOM.describeNode", map[string]any{"nodeId": nid})
		if err != nil {
			continue
		}
		var desc struct {
			Node struct {
				BackendNodeID int64 `json:"backendNodeId"`
			} `json:"node"`
		}
		if json.Unmarshal(descRaw, &desc) == nil && desc.Node.BackendNodeID > 0 {
			out[desc.Node.BackendNodeID] = true
		}
	}
	return out
}

func isAXPassword(n axNode) bool {
	for _, p := range n.Properties {
		if (p.Name == "protected" && fmtVal(p.Value.Value) == "true") ||
			(p.Name == "inputType" && strings.EqualFold(fmtVal(p.Value.Value), "password")) {
			return true
		}
	}
	return false
}

func summarizeProps(props []axProperty) string {
	var parts []string
	for _, p := range props {
		v := fmtVal(p.Value.Value)
		switch p.Name {
		case "disabled":
			if v == "true" {
				parts = append(parts, "disabled")
			}
		case "checked":
			if v == "true" || v == "mixed" {
				parts = append(parts, "checked="+v)
			}
		case "selected":
			if v == "true" {
				parts = append(parts, "selected")
			}
		case "expanded":
			if v == "true" || v == "false" {
				parts = append(parts, "expanded="+v)
			}
		case "focused":
			if v == "true" {
				parts = append(parts, "focused")
			}
		case "level":
			if v != "" {
				parts = append(parts, "level="+v)
			}
		}
	}
	return strings.Join(parts, " ")
}

func fmtVal(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprintf("%g", x)
	default:
		return fmt.Sprint(x)
	}
}

func clipText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	return s[:max-1] + "…"
}

func (d *CDPDriver) lookupRef(ref string) (int64, error) {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "@") {
		ref = "@" + ref
	}
	d.mu.Lock()
	id, ok := d.refs[ref]
	d.mu.Unlock()
	if !ok || id == 0 {
		return 0, fmt.Errorf("unknown ref %q: call browser_snapshot first", ref)
	}
	return id, nil
}

func (d *CDPDriver) elementCenter(ctx context.Context, c *cdpConn, backendID int64) (float64, float64, error) {
	_, _ = c.call(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": backendID})
	raw, err := c.call(ctx, "DOM.getContentQuads", map[string]any{"backendNodeId": backendID})
	if err != nil {
		// Fallback to getBoxModel
		raw, err = c.call(ctx, "DOM.getBoxModel", map[string]any{"backendNodeId": backendID})
		if err != nil {
			return 0, 0, fmt.Errorf("element not visible or detached: %w", err)
		}
		var box struct {
			Model struct {
				Content []float64 `json:"content"`
			} `json:"model"`
		}
		if err := json.Unmarshal(raw, &box); err != nil || len(box.Model.Content) < 8 {
			return 0, 0, errors.New("element has no bounding box")
		}
		return quadCenter(box.Model.Content), quadCenterY(box.Model.Content), nil
	}
	var quads struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := json.Unmarshal(raw, &quads); err != nil || len(quads.Quads) == 0 || len(quads.Quads[0]) < 8 {
		return 0, 0, errors.New("element has no clickable geometry")
	}
	return quadCenter(quads.Quads[0]), quadCenterY(quads.Quads[0]), nil
}

func quadCenter(q []float64) float64  { return (q[0] + q[2] + q[4] + q[6]) / 4 }
func quadCenterY(q []float64) float64 { return (q[1] + q[3] + q[5] + q[7]) / 4 }

func (d *CDPDriver) Click(ctx context.Context, ref string) (string, error) {
	backendID, err := d.lookupRef(ref)
	if err != nil {
		return "", err
	}
	var result string
	err = d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		x, y, err := d.elementCenter(ctx, c, backendID)
		if err != nil {
			return err
		}
		for _, step := range []map[string]any{
			{"type": "mouseMoved", "x": x, "y": y},
			{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1},
			{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1},
		} {
			if _, err := c.call(ctx, "Input.dispatchMouseEvent", step); err != nil {
				return err
			}
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
		}
		result = fmt.Sprintf("clicked %s at (%.0f, %.0f)", ref, x, y)
		return nil
	})
	return result, err
}

func (d *CDPDriver) Type(ctx context.Context, ref, text string, clearFirst, submit bool) (string, error) {
	backendID, err := d.lookupRef(ref)
	if err != nil {
		return "", err
	}
	err = d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		if x, y, err := d.elementCenter(ctx, c, backendID); err == nil {
			_, _ = c.call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1})
			_, _ = c.call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1})
		}
		if _, err := c.call(ctx, "DOM.focus", map[string]any{"backendNodeId": backendID}); err != nil {
			return err
		}
		if clearFirst {
			// Ctrl+A then Backspace
			_, _ = c.call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "modifiers": 2, "key": "a", "code": "KeyA", "windowsVirtualKeyCode": 65})
			_, _ = c.call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "modifiers": 2, "key": "a", "code": "KeyA", "windowsVirtualKeyCode": 65})
			_, _ = c.call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8})
			_, _ = c.call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8})
		}
		if text != "" {
			if _, err := c.call(ctx, "Input.insertText", map[string]any{"text": text}); err != nil {
				return err
			}
		}
		if submit {
			if err := dispatchNamedKey(ctx, c, "Enter"); err != nil {
				return err
			}
			select {
			case <-time.After(300 * time.Millisecond):
			case <-ctx.Done():
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("typed %d chars into %s", len(text), ref), nil
}

func (d *CDPDriver) Select(ctx context.Context, ref, value string) (string, error) {
	backendID, err := d.lookupRef(ref)
	if err != nil {
		return "", err
	}
	var chosen string
	err = d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		raw, err := c.call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": backendID})
		if err != nil {
			return err
		}
		var obj struct {
			Object struct {
				ObjectID string `json:"objectId"`
			} `json:"object"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil || obj.Object.ObjectID == "" {
			return errors.New("could not resolve select element")
		}
		// Static, hardcoded function (never arbitrary user JS).
		const fn = `function(want) {
			if (!this || this.tagName !== "SELECT") return {error: "element is not a <select>"};
			for (const opt of this.options) {
				if (opt.value === want || opt.text.trim() === want) {
					this.value = opt.value;
					this.dispatchEvent(new Event("input", {bubbles: true}));
					this.dispatchEvent(new Event("change", {bubbles: true}));
					return {selected: opt.text.trim(), value: opt.value};
				}
			}
			return {error: "option not found"};
		}`
		callRaw, err := c.call(ctx, "Runtime.callFunctionOn", map[string]any{
			"objectId":            obj.Object.ObjectID,
			"functionDeclaration": fn,
			"arguments":           []map[string]any{{"value": value}},
			"returnByValue":       true,
		})
		if err != nil {
			return err
		}
		var out struct {
			Result struct {
				Value struct {
					Selected string `json:"selected"`
					Value    string `json:"value"`
					Error    string `json:"error"`
				} `json:"value"`
			} `json:"result"`
		}
		_ = json.Unmarshal(callRaw, &out)
		if out.Result.Value.Error != "" {
			return errors.New(out.Result.Value.Error)
		}
		chosen = out.Result.Value.Selected
		return nil
	})
	return chosen, err
}

func (d *CDPDriver) Press(ctx context.Context, key string) error {
	return d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		return dispatchNamedKey(ctx, c, key)
	})
}

func dispatchNamedKey(ctx context.Context, c *cdpConn, key string) error {
	vk := 0
	code := key
	txt := ""
	switch key {
	case "Enter":
		vk, code, txt = 13, "Enter", "\r"
	case "Tab":
		vk, code = 9, "Tab"
	case "Escape":
		vk, code = 27, "Escape"
	case "Backspace":
		vk, code = 8, "Backspace"
	case "ArrowDown":
		vk, code = 40, "ArrowDown"
	case "ArrowUp":
		vk, code = 38, "ArrowUp"
	case "ArrowLeft":
		vk, code = 37, "ArrowLeft"
	case "ArrowRight":
		vk, code = 39, "ArrowRight"
	case "PageDown":
		vk, code = 34, "PageDown"
	case "PageUp":
		vk, code = 33, "PageUp"
	case "Space", " ":
		key, vk, code, txt = " ", 32, "Space", " "
	default:
		if len(key) == 1 {
			txt = key
		}
	}
	down := map[string]any{"type": "keyDown", "key": key, "code": code}
	up := map[string]any{"type": "keyUp", "key": key, "code": code}
	if vk != 0 {
		down["windowsVirtualKeyCode"] = vk
		up["windowsVirtualKeyCode"] = vk
	}
	if txt != "" {
		down["text"] = txt
	}
	if _, err := c.call(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := c.call(ctx, "Input.dispatchKeyEvent", up)
	return err
}

func (d *CDPDriver) Scroll(ctx context.Context, direction string, amount int) error {
	if amount <= 0 {
		amount = 500
	}
	if amount > 4000 {
		amount = 4000
	}
	var dx, dy float64
	switch strings.ToLower(direction) {
	case "down", "":
		dy = float64(amount)
	case "up":
		dy = -float64(amount)
	case "right":
		dx = float64(amount)
	case "left":
		dx = -float64(amount)
	default:
		return fmt.Errorf("unknown scroll direction %q", direction)
	}
	return d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		_, err := c.call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type":   "mouseWheel",
			"x":      640,
			"y":      400,
			"deltaX": dx,
			"deltaY": dy,
		})
		return err
	})
}

func (d *CDPDriver) Wait(ctx context.Context, text string, ms int) (string, error) {
	dur := time.Duration(ms) * time.Millisecond
	if dur <= 0 {
		if text != "" {
			dur = 5 * time.Second
		} else {
			dur = time.Second
		}
	}
	if dur > MaxWaitDuration {
		dur = MaxWaitDuration
	}
	if text == "" {
		select {
		case <-time.After(dur):
			return fmt.Sprintf("waited %s", dur), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	deadline := time.Now().Add(dur)
	for time.Now().Before(deadline) {
		snap, err := d.Snapshot(ctx, MaxSnapshotBytes)
		if err == nil && strings.Contains(strings.ToLower(snap.Tree), strings.ToLower(text)) {
			return fmt.Sprintf("found %q", text), nil
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", fmt.Errorf("timed out waiting for %q", text)
}

func (d *CDPDriver) Screenshot(ctx context.Context) (ScreenshotResult, error) {
	var out ScreenshotResult
	err := d.withPage(ctx, func(c *cdpConn, t cdpTarget) error {
		out.URL = t.URL
		out.Title = t.Title
		out.MimeType = "image/jpeg"
		raw, err := c.call(ctx, "Page.captureScreenshot", map[string]any{
			"format":  "jpeg",
			"quality": 75,
		})
		if err != nil {
			return err
		}
		var res struct {
			Data string `json:"data"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return err
		}
		// Validate base64
		if _, err := base64.StdEncoding.DecodeString(res.Data); err != nil {
			return errors.New("invalid screenshot payload")
		}
		out.DataBase64 = res.Data
		return nil
	})
	return out, err
}

func (d *CDPDriver) Tabs(ctx context.Context, action, targetID, newURL string, policy DomainPolicy) ([]TabInfo, error) {
	switch strings.ToLower(action) {
	case "", "list":
	case "new":
		pages, err := d.pageTargets(ctx)
		if err != nil {
			return nil, err
		}
		if len(pages) >= MaxTabs {
			return nil, fmt.Errorf("tab limit reached (%d)", MaxTabs)
		}
		u := "about:blank"
		if strings.TrimSpace(newURL) != "" {
			parsed, err := policy.ValidateNavigation(newURL)
			if err != nil {
				return nil, err
			}
			u = parsed.String()
		}
		err = d.withBrowser(ctx, func(c *cdpConn) error {
			raw, err := c.call(ctx, "Target.createTarget", map[string]any{"url": u})
			if err != nil {
				return err
			}
			var res struct {
				TargetID string `json:"targetId"`
			}
			if json.Unmarshal(raw, &res) == nil && res.TargetID != "" {
				d.mu.Lock()
				d.activeID = res.TargetID
				d.mu.Unlock()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	case "switch":
		if targetID == "" {
			return nil, errors.New("targetId is required")
		}
		err := d.withBrowser(ctx, func(c *cdpConn) error {
			_, err := c.call(ctx, "Target.activateTarget", map[string]any{"targetId": targetID})
			return err
		})
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		d.activeID = targetID
		d.refs = map[string]int64{}
		d.mu.Unlock()
	case "close":
		if targetID == "" {
			t, err := d.activeTarget(ctx)
			if err != nil {
				return nil, err
			}
			targetID = t.ID
		}
		err := d.withBrowser(ctx, func(c *cdpConn) error {
			_, err := c.call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID})
			return err
		})
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		if d.activeID == targetID {
			d.activeID = ""
		}
		d.refs = map[string]int64{}
		d.mu.Unlock()
	default:
		return nil, fmt.Errorf("unknown tabs action %q", action)
	}

	pages, err := d.pageTargets(ctx)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	active := d.activeID
	if active == "" && len(pages) > 0 {
		active = pages[0].ID
		d.activeID = active
	}
	d.mu.Unlock()
	out := make([]TabInfo, 0, len(pages))
	for _, p := range pages {
		out = append(out, TabInfo{ID: p.ID, Title: p.Title, URL: p.URL, Active: p.ID == active})
	}
	return out, nil
}

func (d *CDPDriver) Back(ctx context.Context) error {
	return d.stepHistory(ctx, -1)
}

func (d *CDPDriver) Forward(ctx context.Context) error {
	return d.stepHistory(ctx, +1)
}

func (d *CDPDriver) stepHistory(ctx context.Context, delta int) error {
	return d.withPage(ctx, func(c *cdpConn, _ cdpTarget) error {
		raw, err := c.call(ctx, "Page.getNavigationHistory", nil)
		if err != nil {
			return err
		}
		var hist struct {
			CurrentIndex int `json:"currentIndex"`
			Entries      []struct {
				ID int `json:"id"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(raw, &hist); err != nil {
			return err
		}
		next := hist.CurrentIndex + delta
		if next < 0 || next >= len(hist.Entries) {
			return nil
		}
		_, err = c.call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": hist.Entries[next].ID})
		return err
	})
}

// CloseBrowser sends Browser.close over CDP so Chromium flushes Cookies and
// Sessions/Tabs cleanly before container stop and hibernation.
func (d *CDPDriver) CloseBrowser(ctx context.Context) error {
	return d.withBrowser(ctx, func(c *cdpConn) error {
		_, err := c.call(ctx, "Browser.close", nil)
		return err
	})
}
