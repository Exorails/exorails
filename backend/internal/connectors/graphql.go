package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(graphqlConnector{}) }

// graphqlConnector exposes any GraphQL endpoint: schema discovery through
// introspection, queries, and mutations when writes are allowed.
type graphqlConnector struct{}

func (graphqlConnector) Spec() Spec {
	return Spec{
		Type: "graphql", Name: "GraphQL API", SecretKind: "credentials", SecretOptional: true,
		Description: "Explore the schema and run queries on any GraphQL endpoint (Shopify, GitHub, Hasura, Apollo, your own). Mutations only when read-only is off.",
		SecretLabel: "API key or token", SecretHint: "Bearer token or API key (leave empty for a public endpoint).",
		Fields: []Field{
			{Key: "endpoint", Label: "GraphQL endpoint", Type: "text", Placeholder: "https://api.example.com/graphql", Required: true},
			{Key: "authScheme", Label: "Authentication", Type: "select", Default: "bearer", Options: []string{"bearer", "header", "none"}},
			{Key: "authName", Label: "Header name", Type: "text", Default: "Authorization", Hint: "For header auth (e.g. X-Shopify-Access-Token)."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Queries only. Turn off to allow mutations."},
		},
		Docs: "/docs/connectors#graphql",
	}
}

func (graphqlConnector) Validate(cfg Config) (Config, error) {
	ep := strings.TrimSpace(cfg.str("endpoint", ""))
	if ep == "" {
		return nil, errors.New("endpoint is required")
	}
	if !hasHTTPScheme(ep) {
		return nil, errors.New("endpoint must be an https URL")
	}
	scheme := cfg.str("authScheme", "bearer")
	switch scheme {
	case "bearer", "header", "none":
	default:
		return nil, errors.New("authentication must be bearer, header or none")
	}
	return Config{"endpoint": ep, "authScheme": scheme, "authName": cfg.str("authName", "Authorization"), "readOnly": cfg.ReadOnly()}, nil
}

func (graphqlConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	desc := "Run a GraphQL query with optional variables. "
	if ro {
		desc += "Mutations are refused (read-only)."
	} else {
		desc += "Mutations are allowed: confirm with the user before changing data."
	}
	return []model.ToolSnapshot{
		tool("schema", "Explore the schema", "Introspect the schema: the fields of Query (and Mutation), or the fields of one type when `type` is given.", `{"type":"object","properties":{"type":{"type":"string"}}}`, true, false),
		tool("query", "Run a query", desc, `{"type":"object","properties":{"query":{"type":"string"},"variables":{"type":"object"},"operationName":{"type":"string"}},"required":["query"]}`, ro, !ro),
	}
}

type graphqlSession struct {
	h   *httpBase
	cfg Config
}

// declaresMutation reports whether a document declares a mutation anywhere.
// Operations live at the top level, so the scan tracks brace depth and skips
// comments and strings, which no regular expression can do: the previous
// guard anchored on the start of a line and a document holding
// `query Q { … } mutation M { … }` on one line walked straight past it.
// `operationName` then chooses which operation runs.
func declaresMutation(doc string) bool {
	depth, word := 0, strings.Builder{}
	flush := func() bool {
		w := word.String()
		word.Reset()
		return depth == 0 && w == "mutation"
	}
	for i := 0; i < len(doc); i++ {
		c := doc[i]
		switch {
		case c == '#': // comment to the end of the line
			if flush() {
				return true
			}
			for i < len(doc) && doc[i] != '\n' {
				i++
			}
		case c == '"': // string or block string, escapes included
			if flush() {
				return true
			}
			if strings.HasPrefix(doc[i:], `"""`) {
				if j := strings.Index(doc[i+3:], `"""`); j >= 0 {
					i += 3 + j + 2
					continue
				}
				return false // unterminated: nothing more to read
			}
			for i++; i < len(doc); i++ {
				if doc[i] == '\\' {
					i++
					continue
				}
				if doc[i] == '"' {
					break
				}
			}
		case c == '{':
			if flush() {
				return true
			}
			depth++
		case c == '}':
			if flush() {
				return true
			}
			if depth > 0 {
				depth--
			}
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9':
			word.WriteByte(c)
		default:
			if flush() {
				return true
			}
		}
	}
	return flush()
}

func (graphqlConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := newHTTPBase(g, cfg.str("endpoint", ""), 30*time.Second)
	if err != nil {
		return nil, err
	}
	if tok := strings.TrimSpace(string(secret)); tok != "" {
		switch cfg.str("authScheme", "bearer") {
		case "bearer":
			h.header["Authorization"] = "Bearer " + tok
		case "header":
			h.header[cfg.str("authName", "Authorization")] = tok
		}
	}
	s := &graphqlSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *graphqlSession) Facts() map[string]any { return map[string]any{} }
func (s *graphqlSession) Ping(ctx context.Context) error {
	_, err := s.post(ctx, `{ __typename }`, nil, "")
	return err
}
func (s *graphqlSession) Close() error { return nil }

func (s *graphqlSession) post(ctx context.Context, query string, variables json.RawMessage, op string) ([]byte, error) {
	body := map[string]any{"query": query}
	if len(variables) > 0 && string(variables) != "null" {
		body["variables"] = variables
	}
	if op != "" {
		body["operationName"] = op
	}
	b, _ := json.Marshal(body)
	st, data, err := s.h.do(ctx, http.MethodPost, "", nil, b, nil)
	if err != nil {
		return nil, err
	}
	if st >= 300 {
		return nil, httpErr(st, data)
	}
	return data, nil
}

const introspectRoots = `{ __schema { queryType { name } mutationType { name } } }`

func (s *graphqlSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch name {
	case "query":
		q := strings.TrimSpace(a.str("query"))
		if q == "" {
			return errResult("query is required"), nil
		}
		if s.cfg.ReadOnly() && declaresMutation(q) {
			return errResult("this document declares a mutation and the connector is read-only; send only queries, or turn read-only off"), nil
		}
		data, err := s.post(ctx, q, a["variables"], a.str("operationName"))
		if err != nil {
			return errResult("%v", err), nil
		}
		var env struct {
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		_ = json.Unmarshal(data, &env)
		res := &Result{Text: pretty(data)}
		if len(env.Errors) > 0 {
			res.IsError = true
		}
		return res, nil
	case "schema":
		typ := strings.TrimSpace(a.str("type"))
		if typ == "" {
			roots, err := s.post(ctx, introspectRoots, nil, "")
			if err != nil {
				return errResult("%v", err), nil
			}
			var r struct {
				Data struct {
					Schema struct {
						QueryType    *struct{ Name string } `json:"queryType"`
						MutationType *struct{ Name string } `json:"mutationType"`
					} `json:"__schema"`
				} `json:"data"`
			}
			_ = json.Unmarshal(roots, &r)
			var b strings.Builder
			if r.Data.Schema.QueryType != nil {
				b.WriteString(s.typeFields(ctx, r.Data.Schema.QueryType.Name, "Query"))
			}
			if r.Data.Schema.MutationType != nil && !s.cfg.ReadOnly() {
				b.WriteString("\n" + s.typeFields(ctx, r.Data.Schema.MutationType.Name, "Mutation"))
			}
			if b.Len() == 0 {
				return errResult("introspection is disabled on this endpoint"), nil
			}
			return &Result{Text: clipOutput(b.String())}, nil
		}
		return &Result{Text: clipOutput(s.typeFields(ctx, typ, typ))}, nil
	}
	return nil, ErrUnknownTool
}

const typeQuery = `query($name:String!){ __type(name:$name){ name kind description fields{ name description args{ name type{ ...T } } type{ ...T } } inputFields{ name type{ ...T } } enumValues{ name } } } fragment T on __Type { kind name ofType { kind name ofType { kind name ofType { kind name } } } }`

func (s *graphqlSession) typeFields(ctx context.Context, name, label string) string {
	vars, _ := json.Marshal(map[string]string{"name": name})
	data, err := s.post(ctx, typeQuery, vars, "")
	if err != nil {
		return fmt.Sprintf("%s: %v\n", label, err)
	}
	var r struct {
		Data struct {
			Type *struct {
				Kind        string `json:"kind"`
				Description string `json:"description"`
				Fields      []struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					Args        []gqlArg        `json:"args"`
					Type        json.RawMessage `json:"type"`
				} `json:"fields"`
				InputFields []struct {
					Name string          `json:"name"`
					Type json.RawMessage `json:"type"`
				} `json:"inputFields"`
				EnumValues []struct{ Name string } `json:"enumValues"`
			} `json:"__type"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &r) != nil || r.Data.Type == nil {
		return fmt.Sprintf("%s: type %s not found\n", label, name)
	}
	t := r.Data.Type
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s %s)", label, strings.ToLower(t.Kind), name)
	if t.Description != "" {
		fmt.Fprintf(&b, " — %s", clip(t.Description, 160))
	}
	b.WriteString("\n")
	for _, f := range t.Fields {
		var args []string
		for _, ar := range f.Args {
			args = append(args, ar.Name+": "+typeName(ar.Type))
		}
		fmt.Fprintf(&b, "  %s", f.Name)
		if len(args) > 0 {
			fmt.Fprintf(&b, "(%s)", strings.Join(args, ", "))
		}
		fmt.Fprintf(&b, ": %s", typeName(f.Type))
		if f.Description != "" {
			fmt.Fprintf(&b, "  # %s", clip(strings.ReplaceAll(f.Description, "\n", " "), 100))
		}
		b.WriteString("\n")
	}
	for _, f := range t.InputFields {
		fmt.Fprintf(&b, "  %s: %s\n", f.Name, typeName(f.Type))
	}
	if len(t.EnumValues) > 0 {
		names := make([]string, 0, len(t.EnumValues))
		for _, e := range t.EnumValues {
			names = append(names, e.Name)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "  values: %s\n", strings.Join(names, ", "))
	}
	return b.String()
}

type gqlArg struct {
	Name string          `json:"name"`
	Type json.RawMessage `json:"type"`
}

// typeName renders an introspected type reference like [String!]!.
func typeName(raw json.RawMessage) string {
	var t struct {
		Kind   string          `json:"kind"`
		Name   string          `json:"name"`
		OfType json.RawMessage `json:"ofType"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return "?"
	}
	switch t.Kind {
	case "NON_NULL":
		return typeName(t.OfType) + "!"
	case "LIST":
		return "[" + typeName(t.OfType) + "]"
	}
	if t.Name == "" {
		return "?"
	}
	return t.Name
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
