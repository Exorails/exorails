// Package upstream talks MCP to the servers customers register: Streamable
// HTTP (any revision) and legacy SSE. Credentials are never stored in the
// connection: a HeaderFunc resolves them for each HTTP request and the
// values are discarded right after.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
)

// HeaderFunc returns the headers to add to one upstream HTTP request. The
// caller must treat the values as ephemeral.
type HeaderFunc func(ctx context.Context) (map[string]string, error)

// Net is the network path an upstream is reached through: the SSRF guard
// for public servers, an Exorails Connect relay dialer for servers on a
// customer's private network.
type Net interface {
	Transport() *http.Transport
	CheckRedirect(req *http.Request, via []*http.Request) error
	ValidateURL(raw string) (*url.URL, error)
}

// Spec describes how to reach one upstream server.
type Spec struct {
	URL       string
	Transport string // "http" (streamable) or "sse"
	Headers   HeaderFunc
	Timeout   time.Duration
	Net       Net // nil = the dialer's guard and shared transport
}

// Conn is an open MCP session with an upstream server.
type Conn struct {
	Session *mcp.ClientSession
	spec    Spec
}

// Status classes of an upstream failure.
const (
	FailUnreachable = "unreachable"
	FailNeedsAuth   = "needs_auth"
)

// Error carries a classified upstream failure.
type Error struct {
	Class string
	Err   error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Dialer opens upstream sessions through the SSRF guard.
type Dialer struct {
	Guard     *netguard.Guard
	Version   string
	transport *http.Transport
}

// NewDialer builds a dialer sharing one pinned HTTP transport.
func NewDialer(g *netguard.Guard, version string) *Dialer {
	return &Dialer{Guard: g, Version: version, transport: g.Transport()}
}

// httpClient builds a client that injects headers on every request.
func (d *Dialer) httpClient(spec Spec) *http.Client {
	base, redirect := d.transport, d.Guard.CheckRedirect
	if spec.Net != nil {
		base, redirect = spec.Net.Transport(), spec.Net.CheckRedirect
	}
	return &http.Client{
		Transport:     &injector{base: base, headers: spec.Headers, version: d.Version},
		CheckRedirect: redirect,
		Timeout:       0, // per-call contexts bound the time
	}
}

// validate checks the URL against the spec's network path.
func (d *Dialer) validate(spec Spec) error {
	if spec.Net != nil {
		_, err := spec.Net.ValidateURL(spec.URL)
		return err
	}
	_, err := d.Guard.ValidateURL(spec.URL)
	return err
}

// Dial validates the URL and opens a session.
func (d *Dialer) Dial(ctx context.Context, spec Spec) (*Conn, error) {
	if err := d.validate(spec); err != nil {
		return nil, &Error{Class: FailUnreachable, Err: err}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "exorails-gateway", Version: d.Version, WebsiteURL: "https://exorails.net"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{},
	})
	hc := d.httpClient(spec)
	var t mcp.Transport
	if spec.Transport == "sse" {
		t = &mcp.SSEClientTransport{Endpoint: spec.URL, HTTPClient: hc}
	} else {
		t = &mcp.StreamableClientTransport{Endpoint: spec.URL, HTTPClient: hc, MaxRetries: 1, DisableStandaloneSSE: true}
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sess, err := client.Connect(cctx, t, nil)
	if err != nil {
		return nil, classify(err)
	}
	return &Conn{Session: sess, spec: spec}, nil
}

// Close ends the session.
func (c *Conn) Close() error {
	if c == nil || c.Session == nil {
		return nil
	}
	return c.Session.Close()
}

// ListAllTools pages through tools/list.
func (c *Conn) ListAllTools(ctx context.Context) ([]*mcp.Tool, error) {
	var out []*mcp.Tool
	cursor := ""
	for i := 0; i < 50; i++ {
		res, err := c.Session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, classify(err)
		}
		out = append(out, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

// CallTool forwards a call with raw JSON arguments.
func (c *Conn) CallTool(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
	var a any
	if len(args) > 0 {
		a = args
	}
	res, err := c.Session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: a})
	if err != nil {
		return nil, classify(err)
	}
	return res, nil
}

// Snapshot converts SDK tools to the stored snapshot form.
func Snapshot(tools []*mcp.Tool) []model.ToolSnapshot {
	out := make([]model.ToolSnapshot, 0, len(tools))
	for _, t := range tools {
		s := model.ToolSnapshot{Name: t.Name, Title: t.Title, Description: t.Description}
		if t.InputSchema != nil {
			if b, err := json.Marshal(t.InputSchema); err == nil {
				s.InputSchema = b
			}
		}
		if t.OutputSchema != nil {
			if b, err := json.Marshal(t.OutputSchema); err == nil {
				s.OutputSchema = b
			}
		}
		if t.Annotations != nil {
			if b, err := json.Marshal(t.Annotations); err == nil {
				s.Annotations = b
			}
		}
		out = append(out, s)
	}
	return out
}

// Probe connects, lists tools and closes. It returns the snapshot and a
// status class ("ok", "needs_auth", "unreachable") with a short reason.
func (d *Dialer) Probe(ctx context.Context, spec Spec) (tools []model.ToolSnapshot, status, reason string) {
	conn, err := d.Dial(ctx, spec)
	if err != nil {
		return nil, failClass(err), shortErr(err)
	}
	defer conn.Close()
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, err := conn.ListAllTools(lctx)
	if err != nil {
		return nil, failClass(err), shortErr(err)
	}
	return Snapshot(list), model.ToolStatusOK, ""
}

// ---- helpers ----

type injector struct {
	base    http.RoundTripper
	headers HeaderFunc
	version string
}

func (i *injector) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("User-Agent", "Exorails-Gateway/"+i.version+" (+https://exorails.net)")
	if i.headers != nil {
		h, err := i.headers(req.Context())
		if err != nil {
			return nil, err
		}
		for k, v := range h {
			r.Header.Set(k, v)
		}
	}
	res, err := i.base.RoundTrip(r)
	if err != nil || res == nil || res.Body == nil {
		return res, err
	}
	// An upstream is a system the customer registered, not one we control,
	// and the MCP client reads a response whole. Without a ceiling a hostile
	// or broken server could hand a replica a body large enough to take it
	// down, for every environment it serves. The cap is generous: a tool
	// result is text an agent has to read.
	res.Body = &boundedBody{ReadCloser: res.Body, left: MaxUpstreamResponse}
	return res, nil
}

// MaxUpstreamResponse is the most an upstream may return for one call.
const MaxUpstreamResponse = 32 << 20

// ErrResponseTooLarge ends a read that went past the ceiling. The session
// fails rather than the process.
var ErrResponseTooLarge = errors.New("the server returned more than Exorails accepts for one call (32 MB)")

type boundedBody struct {
	io.ReadCloser
	left int64
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, ErrResponseTooLarge
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	if b.left <= 0 && err == nil {
		err = ErrResponseTooLarge
	}
	return n, err
}

// classify maps SDK/transport errors to a failure class.
func classify(err error) error {
	if err == nil {
		return nil
	}
	var ue *Error
	if errors.As(err, &ue) {
		return err
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "401"), strings.Contains(msg, "403"), strings.Contains(msg, "unauthorized"), strings.Contains(msg, "forbidden"), strings.Contains(msg, "invalid_token"):
		return &Error{Class: FailNeedsAuth, Err: err}
	}
	return &Error{Class: FailUnreachable, Err: err}
}

func failClass(err error) string {
	var ue *Error
	if errors.As(err, &ue) {
		return ue.Class
	}
	return FailUnreachable
}

// shortErr returns a customer-safe reason: no URLs, bounded length.
func shortErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// Drop anything that looks like a URL or header value.
	fields := strings.Fields(msg)
	for i, f := range fields {
		if strings.Contains(f, "://") {
			fields[i] = "<url>"
		}
	}
	msg = strings.Join(fields, " ")
	// Resolver addresses ("lookup host on 127.0.0.11:53") are ours, not theirs.
	msg = resolverRe.ReplaceAllString(msg, "")
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return strings.TrimSpace(msg)
}

var resolverRe = regexp.MustCompile(`\s+on\s+\d{1,3}(?:\.\d{1,3}){3}:\d+`)

// IsNeedsAuth reports whether err is an authentication failure.
func IsNeedsAuth(err error) bool { return failClass(err) == FailNeedsAuth }

// Describe returns a human status line for an error.
func Describe(err error) string { return fmt.Sprintf("%s: %s", failClass(err), shortErr(err)) }
