package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(elasticConnector{}) }

// elasticConnector speaks the Elasticsearch / OpenSearch REST API.
type elasticConnector struct{}

func (elasticConnector) Spec() Spec {
	return Spec{
		Type: "elasticsearch", Name: "Elasticsearch / OpenSearch", SecretKind: "url",
		Description: "Search, count, inspect indices and mappings on your Elasticsearch or OpenSearch cluster. Paste the HTTPS URL with credentials or an API key.",
		SecretLabel: "HTTPS URL with credentials", SecretHint: `https://elastic:password@host:9243  (or {"url":"https://host:9243","apiKey":"…"})`,
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Search and inspect only. Turn off to expose index_document and delete_document."},
			{Key: "maxHits", Label: "Hit limit", Type: "number", Default: 50, Hint: "Documents returned per search (max 500)."},
		},
		Docs: "/docs/connectors#elasticsearch",
	}
}

func (elasticConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxHits": cfg.integer("maxHits", 50, 1, 500)}, nil
}

func (elasticConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	tools := []model.ToolSnapshot{
		tool("search", "Search an index", "Run a Query DSL search on an index (or pattern). `query` is the DSL object; `size` caps hits; optional `sort` and `fields`.",
			`{"type":"object","properties":{"index":{"type":"string"},"query":{"type":"object"},"size":{"type":"integer"},"sort":{"type":"array","items":{}},"fields":{"type":"array","items":{"type":"string"},"description":"_source fields to return"}},"required":["index"]}`, true, false),
		tool("count", "Count documents", "Count documents matching a Query DSL object.", `{"type":"object","properties":{"index":{"type":"string"},"query":{"type":"object"}},"required":["index"]}`, true, false),
		tool("get", "Get a document", "Fetch one document by id.", `{"type":"object","properties":{"index":{"type":"string"},"id":{"type":"string"}},"required":["index","id"]}`, true, false),
		tool("indices", "List indices", "List indices with document counts and sizes (optionally matching a pattern).", `{"type":"object","properties":{"pattern":{"type":"string"}}}`, true, false),
		tool("mapping", "Index mapping", "Return the field mapping of an index.", `{"type":"object","properties":{"index":{"type":"string"}},"required":["index"]}`, true, false),
		tool("cluster_health", "Cluster health", "Status, node and shard counts.", `{"type":"object","properties":{}}`, true, false),
	}
	if !ro {
		tools = append(tools,
			tool("index_document", "Index a document", "Create or replace a document (optional id).", `{"type":"object","properties":{"index":{"type":"string"},"id":{"type":"string"},"document":{"type":"object"}},"required":["index","document"]}`, false, false),
			tool("delete_document", "Delete a document", "Delete one document by id. Irreversible.", `{"type":"object","properties":{"index":{"type":"string"},"id":{"type":"string"}},"required":["index","id"]}`, false, true),
		)
	}
	return tools
}

type elasticSession struct {
	h   *httpBase
	cfg Config
}

func (elasticConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	raw := strings.TrimSpace(string(secret))
	if raw == "" {
		return nil, errors.New("the cluster URL is required")
	}
	var apiKey, urlStr string
	if strings.HasPrefix(raw, "{") {
		var j struct {
			URL    string `json:"url"`
			APIKey string `json:"apiKey"`
		}
		if json.Unmarshal([]byte(raw), &j) != nil || j.URL == "" {
			return nil, errors.New("credentials JSON needs url (and optionally apiKey)")
		}
		urlStr, apiKey = j.URL, j.APIKey
	} else {
		urlStr = raw
	}
	if !hasHTTPScheme(urlStr) {
		urlStr = "https://" + urlStr
	}
	h, err := newHTTPBase(g, stripUserInfo(urlStr), 30*time.Second)
	if err != nil {
		return nil, err
	}
	if base, err := h.basicFromURL(urlStr); err == nil {
		h.base = base
	}
	if apiKey != "" {
		h.header["Authorization"] = "ApiKey " + apiKey
	}
	s := &elasticSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.getJSON(pctx, "/", nil, nil); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *elasticSession) Facts() map[string]any          { return map[string]any{} }
func (s *elasticSession) Ping(ctx context.Context) error { return s.h.getJSON(ctx, "/", nil, nil) }
func (s *elasticSession) Close() error                   { return nil }

func indexPath(index string) (string, error) {
	index = strings.TrimSpace(index)
	if index == "" || strings.ContainsAny(index, " /?#\\") || strings.HasPrefix(index, "_") && index != "_all" {
		return "", errors.New("index is required and must be an index name or pattern")
	}
	return "/" + url.PathEscape(index), nil
}

func (s *elasticSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	ro := s.cfg.ReadOnly()
	switch name {
	case "search":
		p, err := indexPath(a.str("index"))
		if err != nil {
			return errResult("%v", err), nil
		}
		body := map[string]any{"size": a.integer("size", s.cfg.integer("maxHits", 50, 1, 500), 0, 500)}
		var q map[string]any
		if extJSONObj(a["query"], &q) {
			body["query"] = q
		} else {
			body["query"] = map[string]any{"match_all": map[string]any{}}
		}
		if sort := a.anyList("sort"); sort != nil {
			body["sort"] = sort
		}
		if f := a.strings("fields"); len(f) > 0 {
			body["_source"] = f
		}
		b, _ := json.Marshal(body)
		st, data, err := s.h.do(ctx, http.MethodPost, p+"/_search", nil, b, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: pretty(data)}, nil
	case "count":
		p, err := indexPath(a.str("index"))
		if err != nil {
			return errResult("%v", err), nil
		}
		body := map[string]any{}
		var q map[string]any
		if extJSONObj(a["query"], &q) {
			body["query"] = q
		}
		b, _ := json.Marshal(body)
		st, data, err := s.h.do(ctx, http.MethodPost, p+"/_count", nil, b, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: pretty(data)}, nil
	case "get":
		p, err := indexPath(a.str("index"))
		if err != nil {
			return errResult("%v", err), nil
		}
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		st, data, err := s.h.do(ctx, http.MethodGet, p+"/_doc/"+url.PathEscape(id), nil, nil, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: pretty(data)}, nil
	case "indices":
		path := "/_cat/indices"
		if pat := strings.TrimSpace(a.str("pattern")); pat != "" {
			if p, err := indexPath(pat); err == nil {
				path += p
			}
		}
		st, data, err := s.h.do(ctx, http.MethodGet, path, url.Values{"format": {"json"}, "h": {"index,health,status,docs.count,store.size"}, "s": {"index"}}, nil, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		var rows []map[string]any
		if json.Unmarshal(data, &rows) != nil {
			return &Result{Text: pretty(data)}, nil
		}
		var out [][]any
		for _, r := range rows {
			out = append(out, []any{r["index"], r["health"], r["status"], r["docs.count"], r["store.size"]})
		}
		return &Result{Text: table([]string{"index", "health", "status", "docs", "size"}, out, false)}, nil
	case "mapping":
		p, err := indexPath(a.str("index"))
		if err != nil {
			return errResult("%v", err), nil
		}
		st, data, err := s.h.do(ctx, http.MethodGet, p+"/_mapping", nil, nil, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: pretty(data)}, nil
	case "cluster_health":
		st, data, err := s.h.do(ctx, http.MethodGet, "/_cluster/health", nil, nil, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: pretty(data)}, nil
	case "index_document", "delete_document":
		if ro {
			return errResult("%v", ErrReadOnly), nil
		}
		p, err := indexPath(a.str("index"))
		if err != nil {
			return errResult("%v", err), nil
		}
		id := strings.TrimSpace(a.str("id"))
		if name == "delete_document" {
			if id == "" {
				return errResult("id is required"), nil
			}
			st, data, err := s.h.do(ctx, http.MethodDelete, p+"/_doc/"+url.PathEscape(id), nil, nil, nil)
			if err != nil {
				return errResult("%v", err), nil
			}
			if st >= 300 {
				return errResult("%v", httpErr(st, data)), nil
			}
			return &Result{Text: fmt.Sprintf("deleted %s", id)}, nil
		}
		doc := a["document"]
		if len(doc) == 0 {
			return errResult("document is required"), nil
		}
		path, method := p+"/_doc", http.MethodPost
		if id != "" {
			path, method = p+"/_doc/"+url.PathEscape(id), http.MethodPut
		}
		st, data, err := s.h.do(ctx, method, path, nil, doc, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: pretty(data)}, nil
	}
	return nil, ErrUnknownTool
}
