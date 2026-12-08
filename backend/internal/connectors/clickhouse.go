package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(clickhouseConnector{}) }

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// clickhouseConnector uses the ClickHouse HTTP interface (port 8443/8123).
type clickhouseConnector struct{}

func (clickhouseConnector) Spec() Spec {
	return Spec{
		Type: "clickhouse", Name: "ClickHouse", SecretKind: "url",
		Description: "Run analytical SQL on your ClickHouse (or ClickHouse Cloud) from the agent. Paste the HTTPS URL with credentials; the gateway connects for you.",
		SecretLabel: "HTTPS URL with credentials", SecretHint: "https://default:password@host.clickhouse.cloud:8443",
		Fields: []Field{
			{Key: "database", Label: "Default database", Type: "text", Default: "default"},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Sends readonly=1: only SELECT-like statements. Turn off to expose execute."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 2000)."},
			{Key: "timeoutSeconds", Label: "Query timeout (s)", Type: "number", Default: 15, Hint: "Max 60."},
		},
		Docs: "/docs/connectors#clickhouse",
	}
}

func (clickhouseConnector) Validate(cfg Config) (Config, error) {
	return Config{
		"database":       cfg.str("database", "default"),
		"readOnly":       cfg.ReadOnly(),
		"maxRows":        cfg.integer("maxRows", 200, 1, 2000),
		"timeoutSeconds": cfg.integer("timeoutSeconds", 15, 1, 60),
	}, nil
}

func (clickhouseConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	tools := []model.ToolSnapshot{
		tool("query", "Run a SQL query", "Run one SQL statement and return the rows as a table (rows capped by `limit`). "+map[bool]string{true: "The session is read-only (readonly=1).", false: "Writes go through execute."}[ro],
			`{"type":"object","properties":{"sql":{"type":"string"},"limit":{"type":"integer"}},"required":["sql"]}`, ro, !ro),
		tool("schema", "Inspect the schema", "List the tables of a database, or the columns of one table when `table` is given.",
			`{"type":"object","properties":{"database":{"type":"string"},"table":{"type":"string"}}}`, true, false),
		tool("explain", "Explain a query", "Return the query plan (EXPLAIN).", `{"type":"object","properties":{"sql":{"type":"string"}},"required":["sql"]}`, true, false),
	}
	if !ro {
		tools = append(tools, tool("execute", "Execute a statement", "Run an INSERT, ALTER, CREATE or other statement. Irreversible: confirm with the user first.",
			`{"type":"object","properties":{"sql":{"type":"string"}},"required":["sql"]}`, false, true))
	}
	return tools
}

type clickhouseSession struct {
	h   *httpBase
	cfg Config
}

func (clickhouseConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	raw := strings.TrimSpace(string(secret))
	if raw == "" {
		return nil, errors.New("the ClickHouse URL is required")
	}
	if !hasHTTPScheme(raw) {
		raw = "https://" + raw
	}
	h, err := newHTTPBase(g, stripUserInfo(raw), time.Duration(cfg.integer("timeoutSeconds", 15, 1, 60)+5)*time.Second)
	if err != nil {
		return nil, err
	}
	if base, err := h.basicFromURL(raw); err == nil {
		h.base = base
	}
	s := &clickhouseSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := s.run(pctx, "SELECT version()", 1, true); err != nil {
		return nil, err
	}
	return s, nil
}

func stripUserInfo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.User = nil
	return u.String()
}

func (s *clickhouseSession) Facts() map[string]any { return map[string]any{} }
func (s *clickhouseSession) Ping(ctx context.Context) error {
	_, err := s.run(ctx, "SELECT 1", 1, true)
	return err
}
func (s *clickhouseSession) Close() error { return nil }

// run posts a statement; readOnly asks the server to refuse writes.
func (s *clickhouseSession) run(ctx context.Context, sql string, limit int, readOnly bool) ([]byte, error) {
	q := url.Values{"database": {s.cfg.str("database", "default")}, "default_format": {"JSONCompact"}, "max_execution_time": {fmt.Sprint(s.cfg.integer("timeoutSeconds", 15, 1, 60))}}
	if readOnly {
		q.Set("readonly", "1")
	}
	if limit > 0 {
		q.Set("max_result_rows", fmt.Sprint(limit))
		q.Set("result_overflow_mode", "break")
	}
	st, data, err := s.h.do(ctx, http.MethodPost, "/", q, []byte(sql), map[string]string{"Content-Type": "text/plain"})
	if err != nil {
		return nil, err
	}
	if st >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if st == 401 || st == 403 || strings.Contains(msg, "AUTHENTICATION_FAILED") {
			return nil, errors.New("authentication failed")
		}
		return nil, errors.New(msg)
	}
	return data, nil
}

func (s *clickhouseSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	ro := s.cfg.ReadOnly()
	switch name {
	case "query":
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		limit := a.integer("limit", s.cfg.integer("maxRows", 200, 1, 2000), 1, 2000)
		data, err := s.run(ctx, sql, limit, ro)
		if err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: chTable(data, limit)}, nil
	case "execute":
		if ro {
			return errResult("%v", ErrReadOnly), nil
		}
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		data, err := s.run(ctx, sql, 0, false)
		if err != nil {
			return errResult("%v", err), nil
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			return &Result{Text: "OK"}, nil
		}
		return &Result{Text: chTable(data, 200)}, nil
	case "schema":
		db := a.str("database")
		if db == "" {
			db = s.cfg.str("database", "default")
		}
		tbl := a.str("table")
		var sql string
		if tbl == "" {
			sql = fmt.Sprintf("SELECT name, engine, total_rows FROM system.tables WHERE database = '%s' ORDER BY name LIMIT 500", chEscape(db))
		} else {
			sql = fmt.Sprintf("SELECT name, type, default_expression, comment FROM system.columns WHERE database = '%s' AND table = '%s' ORDER BY position", chEscape(db), chEscape(tbl))
		}
		data, err := s.run(ctx, sql, 500, true)
		if err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: chTable(data, 500)}, nil
	case "explain":
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		data, err := s.run(ctx, "EXPLAIN "+sql, 500, true)
		if err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: chTable(data, 500)}, nil
	}
	return nil, ErrUnknownTool
}

func chEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `\'`)
}

// chTable renders a JSONCompact result as a markdown table.
func chTable(data []byte, limit int) string {
	var out struct {
		Meta []struct {
			Name string `json:"name"`
		} `json:"meta"`
		Data [][]any `json:"data"`
		Rows int     `json:"rows"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return clipOutput(string(data))
	}
	cols := make([]string, 0, len(out.Meta))
	for _, m := range out.Meta {
		cols = append(cols, m.Name)
	}
	truncated := len(out.Data) >= limit
	return table(cols, out.Data, truncated)
}
