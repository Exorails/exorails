package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	yaml "go.yaml.in/yaml/v3"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(httpConnector{}) }

// httpConnector exposes a REST API as MCP tools, driven by an OpenAPI
// document when one is given, or a single generic request tool otherwise.
type httpConnector struct{}

func (httpConnector) Spec() Spec {
	return Spec{
		Type: "http", Name: "REST API (OpenAPI)", SecretKind: "credentials", SecretOptional: true,
		Description: "Turn any HTTP API into agent tools. Give an OpenAPI URL and its operations become tools; the gateway calls them and injects your key. Without a spec, a single request tool covers the base URL.",
		SecretLabel: "API key or token", SecretHint: "The bearer token or API key (leave empty for a public API).",
		Fields: []Field{
			{Key: "baseUrl", Label: "Base URL", Type: "text", Placeholder: "https://api.example.com/v1", Hint: "Required if the OpenAPI document has no servers, or to override it."},
			{Key: "specUrl", Label: "OpenAPI document URL", Type: "text", Placeholder: "https://api.example.com/openapi.json", Hint: "JSON or YAML. Its operations become tools. Optional."},
			{Key: "spec", Label: "OpenAPI document (paste)", Type: "textarea", Hint: "Alternative to the URL: paste the JSON or YAML here."},
			{Key: "authScheme", Label: "Authentication", Type: "select", Default: "bearer", Options: []string{"bearer", "header", "query", "none"}, Hint: "How the key is sent."},
			{Key: "authName", Label: "Header or query name", Type: "text", Default: "Authorization", Hint: "For header or query auth (e.g. X-API-Key, api_key)."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Only GET and HEAD operations. Turn off to expose POST, PUT, PATCH and DELETE."},
		},
		Docs: "/docs/connectors#rest-api",
	}
}

func (httpConnector) Validate(cfg Config) (Config, error) {
	base := strings.TrimRight(cfg.str("baseUrl", ""), "/")
	if base != "" && !hasHTTPScheme(base) {
		return nil, errors.New("base URL must be https")
	}
	specURL := cfg.str("specUrl", "")
	if specURL != "" && !hasHTTPScheme(specURL) {
		return nil, errors.New("the OpenAPI document URL must be https")
	}
	scheme := cfg.str("authScheme", "bearer")
	switch scheme {
	case "bearer", "header", "query", "none":
	default:
		return nil, errors.New("authentication must be bearer, header, query or none")
	}
	if base == "" && specURL == "" && strings.TrimSpace(cfg.str("spec", "")) == "" {
		return nil, errors.New("give a base URL, an OpenAPI document URL, or paste a document")
	}
	out := Config{
		"baseUrl":    base,
		"specUrl":    specURL,
		"spec":       cfg.str("spec", ""),
		"authScheme": scheme,
		"authName":   cfg.str("authName", "Authorization"),
		"readOnly":   cfg.ReadOnly(),
	}
	// A prior probe recorded the operations; keep them so the tool list is
	// stable if Tools() is computed before the next probe repopulates them.
	if v, ok := cfg["operations"]; ok {
		out["operations"] = v
	}
	return out, nil
}

// operation is one callable endpoint.
type operation struct {
	Name    string
	Method  string
	Path    string
	Summary string
	Params  []oaParam
	HasBody bool
}

type oaParam struct {
	Name     string
	In       string // path | query | header
	Required bool
	Desc     string
	Type     string
}

// decodeOps returns the operations for a config: the ones a probe recorded
// (cfg["operations"], persisted after Open fetched the spec), or, for a
// pasted spec, parsed inline without a network call.
func decodeOps(cfg Config) []operation {
	if v, ok := cfg["operations"]; ok && v != nil {
		if b, err := json.Marshal(v); err == nil {
			var ops []operation
			if json.Unmarshal(b, &ops) == nil && len(ops) > 0 {
				return ops
			}
		}
	}
	if raw := strings.TrimSpace(cfg.str("spec", "")); raw != "" {
		if doc, err := parseOpenAPI([]byte(raw)); err == nil {
			return doc.operations(cfg.ReadOnly())
		}
	}
	return nil
}

func (httpConnector) Tools(cfg Config) []model.ToolSnapshot {
	ops := decodeOps(cfg)
	if len(ops) == 0 {
		// No spec: a single generic request tool.
		methods := "GET, HEAD"
		if !cfg.ReadOnly() {
			methods = "GET, POST, PUT, PATCH, DELETE"
		}
		return []model.ToolSnapshot{
			tool("request", "Call the API", "Send an HTTP request to a path under the base URL. Allowed methods: "+methods+". `query` is added to the URL; `body` is sent as JSON.",
				`{"type":"object","properties":{"method":{"type":"string"},"path":{"type":"string","description":"Path under the base URL, e.g. /users/1"},"query":{"type":"object"},"body":{}},"required":["path"]}`, cfg.ReadOnly(), !cfg.ReadOnly()),
		}
	}
	var tools []model.ToolSnapshot
	for _, op := range ops {
		ro := op.Method == "GET" || op.Method == "HEAD"
		props := map[string]any{}
		var required []string
		for _, p := range op.Params {
			props[p.Name] = map[string]any{"type": p.Type, "description": strings.TrimSpace(p.In + " parameter. " + p.Desc)}
			if p.Required {
				required = append(required, p.Name)
			}
		}
		if op.HasBody {
			props["body"] = map[string]any{"description": "Request body (sent as JSON)."}
		}
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		sb, _ := json.Marshal(schema)
		desc := op.Summary
		if desc == "" {
			desc = op.Method + " " + op.Path
		}
		tools = append(tools, tool(op.Name, op.Summary, desc, string(sb), ro, !ro))
	}
	return tools
}

type httpSession struct {
	http    *http.Client
	g       Dialer
	base    string
	cfg     Config
	secret  string
	ops     map[string]operation
	opsList []operation
}

func (httpConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	client := &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 30 * time.Second}
	s := &httpSession{http: client, g: g, cfg: cfg, secret: strings.TrimSpace(string(secret)), ops: map[string]operation{}}

	var doc *openapiDoc
	specOrigin := ""
	if raw := strings.TrimSpace(cfg.str("spec", "")); raw != "" {
		d, err := parseOpenAPI([]byte(raw))
		if err != nil {
			return nil, fmt.Errorf("the pasted OpenAPI document could not be parsed: %w", err)
		}
		doc = d
	} else if specURL := cfg.str("specUrl", ""); specURL != "" {
		if _, err := g.ValidateURL(specURL); err != nil {
			return nil, err
		}
		fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(fctx, "GET", specURL, nil)
		req.Header.Set("Accept", "application/json, application/yaml, text/yaml")
		req.Header.Set("User-Agent", "Exorails-Connector/1")
		res, err := client.Do(req)
		if err != nil {
			return nil, errors.New("the OpenAPI document could not be fetched")
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("the OpenAPI document URL returned %d", res.StatusCode)
		}
		d, err := parseOpenAPI(body)
		if err != nil {
			return nil, fmt.Errorf("the OpenAPI document could not be parsed: %w", err)
		}
		doc = d
		if u, err := url.Parse(specURL); err == nil {
			specOrigin = u.Scheme + "://" + u.Host
		}
	}

	base := strings.TrimRight(cfg.str("baseUrl", ""), "/")
	if base == "" && doc != nil {
		for _, srv := range doc.Servers {
			switch {
			case hasHTTPScheme(srv.URL):
				base = strings.TrimRight(srv.URL, "/")
			case strings.HasPrefix(srv.URL, "/") && specOrigin != "":
				// A relative server ("/api/v3") is resolved against the
				// document's own origin.
				base = strings.TrimRight(specOrigin+srv.URL, "/")
			}
			if base != "" {
				break
			}
		}
	}
	if base == "" {
		return nil, errors.New("no base URL: set one, or use a document with an https server")
	}
	// The guard enforces https and refuses private hosts in production.
	if _, err := g.ValidateURL(base); err != nil {
		return nil, err
	}
	s.base = base

	if doc != nil {
		s.opsList = doc.operations(cfg.ReadOnly())
		for _, op := range s.opsList {
			s.ops[op.Name] = op
		}
	}
	return s, nil
}

// Facts persists the derived operations so Tools() (called without a
// network round-trip) and re-probes produce the same tool list.
func (s *httpSession) Facts() map[string]any {
	if len(s.opsList) == 0 {
		return map[string]any{}
	}
	return map[string]any{"operations": s.opsList}
}

func (s *httpSession) Ping(ctx context.Context) error {
	// The base URL host was validated at Open; a HEAD may 401/404 but proves
	// reachability. Any transport error is a real failure.
	req, err := http.NewRequestWithContext(ctx, "HEAD", s.base, nil)
	if err != nil {
		return err
	}
	res, err := s.http.Do(req)
	if err != nil {
		return errors.New("the API could not be reached")
	}
	res.Body.Close()
	return nil
}

func (s *httpSession) Close() error { return nil }

func (s *httpSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	if name == "request" && len(s.ops) == 0 {
		return s.generic(ctx, a)
	}
	op, ok := s.ops[name]
	if !ok {
		return nil, ErrUnknownTool
	}
	return s.callOp(ctx, op, a)
}

func (s *httpSession) generic(ctx context.Context, a args) (*Result, error) {
	method := strings.ToUpper(strings.TrimSpace(a.str("method")))
	if method == "" {
		method = "GET"
	}
	if err := s.methodAllowed(method); err != nil {
		return errResult("%v", err), nil
	}
	path := a.str("path")
	if path == "" {
		return errResult("path is required"), nil
	}
	q := url.Values{}
	var qm map[string]any
	if extJSONObj(a["query"], &qm) {
		for k, v := range qm {
			q.Set(k, fmt.Sprint(v))
		}
	}
	var body []byte
	if len(a["body"]) > 0 && string(a["body"]) != "null" {
		body = a["body"]
	}
	return s.send(ctx, method, path, q, nil, body)
}

func (s *httpSession) callOp(ctx context.Context, op operation, a args) (*Result, error) {
	if err := s.methodAllowed(op.Method); err != nil {
		return errResult("%v", err), nil
	}
	path := op.Path
	q := url.Values{}
	headers := map[string]string{}
	for _, p := range op.Params {
		v := a.str(p.Name)
		if v == "" && p.Required {
			return errResult("%s is required", p.Name), nil
		}
		if v == "" {
			continue
		}
		switch p.In {
		case "path":
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(v))
		case "query":
			q.Set(p.Name, v)
		case "header":
			headers[p.Name] = v
		}
	}
	var body []byte
	if op.HasBody && len(a["body"]) > 0 && string(a["body"]) != "null" {
		body = a["body"]
	}
	return s.send(ctx, op.Method, path, q, headers, body)
}

func (s *httpSession) methodAllowed(method string) error {
	if s.cfg.ReadOnly() && method != "GET" && method != "HEAD" {
		return fmt.Errorf("%s is a write method and this connector is read-only", method)
	}
	return nil
}

func (s *httpSession) send(ctx context.Context, method, path string, q url.Values, headers map[string]string, body []byte) (*Result, error) {
	full := s.base
	if !strings.HasPrefix(path, "/") {
		full += "/"
	}
	full += path
	// Auth in the query string.
	if s.cfg.str("authScheme", "bearer") == "query" && s.secret != "" {
		q.Set(s.cfg.str("authName", "api_key"), s.secret)
	}
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(full, "?") {
			sep = "&"
		}
		full += sep + q.Encode()
	}
	if _, err := s.g.ValidateURL(full); err != nil {
		return errResult("the request URL is not allowed: %v", err), nil
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, rd)
	if err != nil {
		return errResult("%v", err), nil
	}
	req.Header.Set("Accept", "application/json, */*")
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	switch s.cfg.str("authScheme", "bearer") {
	case "bearer":
		if s.secret != "" {
			req.Header.Set("Authorization", "Bearer "+s.secret)
		}
	case "header":
		if s.secret != "" {
			req.Header.Set(s.cfg.str("authName", "Authorization"), s.secret)
		}
	}
	res, err := s.http.Do(req)
	if err != nil {
		return errResult("request failed: the API could not be reached"), nil
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, MaxOutput))
	head := fmt.Sprintf("HTTP %d %s\n", res.StatusCode, http.StatusText(res.StatusCode))
	text := head + string(data)
	if res.StatusCode >= 400 {
		return &Result{Text: clipOutput(text), IsError: true}, nil
	}
	return &Result{Text: clipOutput(text)}, nil
}

// ---- minimal OpenAPI 3 model ----

type openapiDoc struct {
	Servers []struct {
		URL string `json:"url" yaml:"url"`
	} `json:"servers" yaml:"servers"`
	Paths map[string]map[string]json.RawMessage `json:"paths" yaml:"paths"`
}

type oaOperation struct {
	OperationID string `json:"operationId" yaml:"operationId"`
	Summary     string `json:"summary" yaml:"summary"`
	Parameters  []struct {
		Name     string `json:"name" yaml:"name"`
		In       string `json:"in" yaml:"in"`
		Required bool   `json:"required" yaml:"required"`
		Desc     string `json:"description" yaml:"description"`
		Schema   struct {
			Type string `json:"type" yaml:"type"`
		} `json:"schema" yaml:"schema"`
	} `json:"parameters" yaml:"parameters"`
	RequestBody json.RawMessage `json:"requestBody" yaml:"requestBody"`
}

func parseOpenAPI(b []byte) (*openapiDoc, error) {
	var doc openapiDoc
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
	} else {
		var m map[string]any
		if err := yaml.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		// Re-encode through JSON so the json tags drive decoding uniformly.
		jb, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(jb, &doc); err != nil {
			return nil, err
		}
	}
	if len(doc.Paths) == 0 {
		return nil, errors.New("no paths in the document")
	}
	return &doc, nil
}

var oaMethods = []string{"get", "post", "put", "patch", "delete", "head"}

func (d *openapiDoc) operations(readOnly bool) []operation {
	var ops []operation
	paths := make([]string, 0, len(d.Paths))
	for p := range d.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	seen := map[string]bool{}
	for _, p := range paths {
		item := d.Paths[p]
		for _, m := range oaMethods {
			raw, ok := item[m]
			if !ok {
				continue
			}
			method := strings.ToUpper(m)
			if readOnly && method != "GET" && method != "HEAD" {
				continue
			}
			var o oaOperation
			if json.Unmarshal(raw, &o) != nil {
				continue
			}
			name := sanitizeToolName(o.OperationID)
			if name == "" {
				name = sanitizeToolName(strings.ToLower(m) + "_" + p)
			}
			for seen[name] {
				name = name + "_"
			}
			seen[name] = true
			op := operation{Name: name, Method: method, Path: p, Summary: strings.TrimSpace(o.Summary), HasBody: len(o.RequestBody) > 0 && method != "GET" && method != "HEAD"}
			for _, pr := range o.Parameters {
				if pr.In != "path" && pr.In != "query" && pr.In != "header" {
					continue
				}
				t := pr.Schema.Type
				if t == "" {
					t = "string"
				}
				op.Params = append(op.Params, oaParam{Name: pr.Name, In: pr.In, Required: pr.Required || pr.In == "path", Desc: pr.Desc, Type: t})
			}
			ops = append(ops, op)
			if len(ops) >= 80 {
				return ops
			}
		}
	}
	return ops
}

func sanitizeToolName(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-' || r == '/' || r == '.' || r == ' ' || r == '{' || r == '}':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(strings.ReplaceAll(b.String(), "__", "_"), "_")
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

func extJSONObj(raw json.RawMessage, out *map[string]any) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}
