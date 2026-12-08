// Package connectors implements MCP tools that the gateway runs itself
// against a customer's own systems (PostgreSQL, Redis, SSH…). A connector
// replaces the MCP server a developer would otherwise have to install and
// host: the credential lives in the environment vault, the gateway speaks
// the wire protocol directly, and every tool carries guard rails (read-only
// by default, timeouts, bounded output, allow-lists).
package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
)

// Dialer is how a connector reaches the customer's system. The default is
// the SSRF guard (public hosts only, dialed from the gateway's egress IPs);
// Exorails Connect substitutes a dialer that rides a machine's tunnel so
// private hosts are reachable without exposing them. Every network access
// a connector makes must go through the dialer: raw TCP via DialContext,
// HTTP via Transport (with CheckRedirect on the client), and URL checks via
// ValidateURL before dialing.
type Dialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	Transport() *http.Transport
	CheckRedirect(req *http.Request, via []*http.Request) error
	ValidateURL(raw string) (*url.URL, error)
}

// The guard is the default dialer.
var _ Dialer = (*netguard.Guard)(nil)

// Config holds the non-secret options of a connector instance
// (tool_servers.connector_config).
type Config map[string]any

// Field describes one option of the setup form.
type Field struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"` // text | number | boolean | select | textarea
	Placeholder string   `json:"placeholder,omitempty"`
	Hint        string   `json:"hint,omitempty"`
	Default     any      `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
	Required    bool     `json:"required,omitempty"`
}

// Spec is what the dashboard needs to render a connector's setup form.
type Spec struct {
	Type           string `json:"type"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	SecretLabel    string `json:"secretLabel"`
	SecretHint     string `json:"secretHint"`
	SecretKind     string `json:"secretKind"`     // dsn | url | credentials
	SecretOptional bool   `json:"secretOptional"` // e.g. a public HTTP API
	// SecretParts, when set, means the credential is several values rather
	// than one string: the form collects them separately and sends a JSON
	// object keyed by Field.Key. A private key belongs in a textarea, and a
	// passphrase belongs in the vault next to it, not in the options.
	SecretParts []Field `json:"secretParts,omitempty"`
	Fields      []Field `json:"fields"`
	Docs        string  `json:"docs"`
	// Personal: each person authorizes the source with their own account
	// by default (a mailbox, a calendar); set by the catalogue, not the
	// connector.
	Personal bool `json:"personal,omitempty"`
}

// Result is a tool result as plain text (markdown or JSON).
type Result struct {
	Text    string
	IsError bool
}

// Session is an open connection to the customer's system. The gateway keeps
// sessions in a small pool with idle expiry; the secret itself is never
// cached beyond what the session needs to stay connected.
type Session interface {
	Call(ctx context.Context, tool string, args json.RawMessage) (*Result, error)
	Ping(ctx context.Context) error
	// Facts are details learned at connection time worth persisting in the
	// config (an SSH host key fingerprint, a server version). May be nil.
	Facts() map[string]any
	Close() error
}

// Connector is one supported system.
type Connector interface {
	Spec() Spec
	// Validate normalizes the config and reports the first problem.
	Validate(cfg Config) (Config, error)
	// Tools lists the tools exposed for a config (write tools are hidden in
	// read-only mode).
	Tools(cfg Config) []model.ToolSnapshot
	// Open connects with the secret through the dialer, which decides which
	// hosts may be reached and how (public internet or a Connect tunnel).
	Open(ctx context.Context, d Dialer, cfg Config, secret []byte) (Session, error)
}

// SecretKindOAuth marks a spec whose credential is an OAuth grant on a SaaS
// account rather than a pasted value: the setup form shows an "Authorize
// with…" button instead of a secret field.
const SecretKindOAuth = "oauth"

// OAuthProvider is how an OAuth connector obtains its credential: the
// authorization server (its OpenID metadata is discovered from the issuer),
// the scopes the tools need for a configuration, and extra parameters of
// the authorization request. The grant is kept like an MCP server's, in the
// environment's vault; the gateway hands the live access token to Open as
// the secret.
type OAuthProvider struct {
	Issuer string
	// AppIssuer, when set, is where the pre-registered app is looked up
	// instead of Issuer: Salesforce authorizes at each org's My Domain but
	// one connected app serves them all.
	AppIssuer string
	Scopes    []string
	Params    map[string]string
}

// OAuthConnector is a connector on a SaaS account (Gmail, Drive, Outlook…)
// whose credential is an OAuth grant. Its Spec has SecretKind oauth.
type OAuthConnector interface {
	Connector
	// OAuth describes the grant a configuration needs: turning read-only
	// off asks for the write scopes, and a change asks for a new grant.
	OAuth(cfg Config) OAuthProvider
}

// ScopesCover reports whether a granted scope list (space-separated)
// includes every scope a configuration needs.
func ScopesCover(granted string, needed []string) bool {
	have := map[string]bool{}
	for _, s := range strings.Fields(granted) {
		have[s] = true
	}
	for _, s := range needed {
		if !have[s] {
			return false
		}
	}
	return true
}

var (
	registryMu sync.RWMutex
	registry   = map[string]Connector{}
)

func register(c Connector) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[c.Spec().Type] = c
}

// RegisterForTest registers c under its type for the length of a test and
// returns what puts the registry back as it was. Tests only: production
// connectors register themselves at init.
func RegisterForTest(c Connector) (restore func()) {
	typ := c.Spec().Type
	registryMu.Lock()
	prev, had := registry[typ]
	registry[typ] = c
	registryMu.Unlock()
	return func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		if had {
			registry[typ] = prev
		} else {
			delete(registry, typ)
		}
	}
}

// GetOAuth returns an OAuth connector by type.
func GetOAuth(typ string) (OAuthConnector, bool) {
	c, ok := Get(typ)
	if !ok {
		return nil, false
	}
	oc, ok := c.(OAuthConnector)
	return oc, ok
}

// Get returns a connector by type.
func Get(typ string) (Connector, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	c, ok := registry[strings.ToLower(strings.TrimSpace(typ))]
	return c, ok
}

// All lists the connectors, sorted by name.
func All() []Connector {
	registryMu.RLock()
	out := make([]Connector, 0, len(registry))
	for _, c := range registry {
		out = append(out, c)
	}
	registryMu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Spec().Name < out[j].Spec().Name })
	return out
}

// ErrUnknownTool is returned for a tool the connector does not expose.
var ErrUnknownTool = errors.New("unknown tool")

// ErrReadOnly is returned when a write tool is called on a read-only setup.
var ErrReadOnly = errors.New("this connector is read-only")

// ---- config helpers ----

func (c Config) str(key, def string) string {
	if v, ok := c[key]; ok && v != nil {
		if s, ok := v.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	return def
}

func (c Config) boolean(key string, def bool) bool {
	if v, ok := c[key]; ok && v != nil {
		switch b := v.(type) {
		case bool:
			return b
		case string:
			return b == "true" || b == "1" || b == "on"
		}
	}
	return def
}

func (c Config) integer(key string, def, min, max int) int {
	if v, ok := c[key]; ok && v != nil {
		var n int
		switch x := v.(type) {
		case float64:
			n = int(x)
		case int:
			n = x
		case string:
			_, _ = fmt.Sscanf(strings.TrimSpace(x), "%d", &n)
		}
		if n != 0 || v == 0 {
			if n < min {
				return min
			}
			if n > max {
				return max
			}
			return n
		}
	}
	return def
}

func (c Config) list(key string) []string {
	var out []string
	switch v := c[key].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, s := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' }) {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// ReadOnly reports the read-only flag (default true).
func (c Config) ReadOnly() bool { return c.boolean("readOnly", true) }

// argument helpers

type args map[string]json.RawMessage

func parseArgs(raw json.RawMessage) (args, error) {
	a := args{}
	if len(raw) == 0 || string(raw) == "null" {
		return a, nil
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	return a, nil
}

func (a args) str(key string) string {
	var s string
	if v, ok := a[key]; ok {
		if json.Unmarshal(v, &s) == nil {
			return s
		}
		// Non-string scalars are accepted as their JSON text.
		return strings.Trim(string(v), `"`)
	}
	return ""
}

func (a args) integer(key string, def, min, max int) int {
	if v, ok := a[key]; ok {
		var f float64
		if json.Unmarshal(v, &f) == nil {
			n := int(f)
			if n < min {
				return min
			}
			if n > max {
				return max
			}
			return n
		}
	}
	return def
}

func (a args) boolean(key string) bool {
	if v, ok := a[key]; ok {
		var b bool
		if json.Unmarshal(v, &b) == nil {
			return b
		}
	}
	return false
}

func (a args) strings(key string) []string {
	if v, ok := a[key]; ok {
		var out []string
		if json.Unmarshal(v, &out) == nil {
			return out
		}
		var s string
		if json.Unmarshal(v, &s) == nil && s != "" {
			return []string{s}
		}
	}
	return nil
}

func (a args) anyList(key string) []any {
	if v, ok := a[key]; ok {
		var out []any
		if json.Unmarshal(v, &out) == nil {
			return out
		}
	}
	return nil
}

// tool builds a snapshot with annotations.
func tool(name, title, desc, schema string, readOnly, destructive bool) model.ToolSnapshot {
	ann, _ := json.Marshal(map[string]any{"readOnlyHint": readOnly, "destructiveHint": destructive, "openWorldHint": true})
	return model.ToolSnapshot{Name: name, Title: title, Description: desc, InputSchema: json.RawMessage(schema), Annotations: ann}
}

func errResult(format string, a ...any) *Result {
	return &Result{Text: fmt.Sprintf(format, a...), IsError: true}
}

// hasHTTPScheme reports whether s starts with an http(s) scheme. The guard
// (which knows whether private/http is allowed) enforces https in
// production; connectors accept http so local development and tests work.
func hasHTTPScheme(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

// MaxOutput bounds a tool result.
const MaxOutput = 200 << 10

// clipOutput bounds a tool result, never splitting a character.
func clipOutput(s string) string {
	if len(s) <= MaxOutput {
		return s
	}
	return cutBytes(s, MaxOutput) + "\n… output truncated at 200 KB"
}
