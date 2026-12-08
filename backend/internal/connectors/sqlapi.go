package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Snowflake and Databricks SQL through their HTTP statement APIs: a personal
// or programmatic access token, no driver, the same read-only guard as the
// database connectors.

func init() {
	register(snowflakeConnector{})
	register(databricksConnector{})
}

var (
	sqlCommentRe = regexp.MustCompile(`(?s)--[^\n]*|/\*.*?\*/`)
	sqlStringRe  = regexp.MustCompile(`'(?:[^']|'')*'|"(?:[^"]|"")*"`)
	sqlWriteRe   = regexp.MustCompile(`(?i)\b(insert|update|delete|merge|create|drop|alter|truncate|grant|revoke|call|copy|put|remove|unload|undrop|use|set|begin|commit|rollback|execute|exec|into)\b`)
)

// readOnlyQuery accepts one read statement for the warehouses: SELECT,
// WITH, SHOW, DESCRIBE, EXPLAIN, LIST, and nothing that writes hidden in
// it (SELECT … INTO, a CTE that ends in a DELETE, a second statement after
// a semicolon). The SQL Server guard is stricter (SELECT only): these APIs
// have metadata statements the model needs.
func readOnlyQuery(stmt string) error {
	s := strings.TrimSpace(sqlCommentRe.ReplaceAllString(stmt, " "))
	s = strings.TrimSuffix(strings.TrimSpace(s), ";")
	if strings.Contains(s, ";") {
		return errors.New("one statement at a time")
	}
	bare := sqlStringRe.ReplaceAllString(s, "''")
	first := strings.ToLower(strings.Fields(bare + " ")[0])
	switch first {
	case "select", "with", "show", "describe", "desc", "explain", "list":
	default:
		return fmt.Errorf("only read statements are allowed here (%s is refused while read-only is on)", strings.ToUpper(first))
	}
	if m := sqlWriteRe.FindString(bare); m != "" {
		return fmt.Errorf("read-only: %s is not allowed in a query", strings.ToUpper(m))
	}
	return nil
}

// sqlTools are the tools of an SQL-over-HTTP connector.
func sqlTools(cfg Config, catalogWord string) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("query", "Run a query", "Run a read query (SELECT, WITH, SHOW, DESCRIBE). Rows are capped by the options; add a LIMIT for large tables.", `{"type":"object","properties":{"sql":{"type":"string"}},"required":["sql"]}`, true, false),
		tool("list_tables", "List tables", "Tables and views of a "+catalogWord+" and schema (defaults from the options).", `{"type":"object","properties":{"`+catalogWord+`":{"type":"string"},"schema":{"type":"string"}}}`, true, false),
		tool("describe_table", "Describe a table", "Columns and types of a table, given as schema.table or "+catalogWord+".schema.table.", `{"type":"object","properties":{"table":{"type":"string"}},"required":["table"]}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t, tool("execute", "Execute a statement", "Run any statement (INSERT, UPDATE, DDL…). Only with read-only off.", `{"type":"object","properties":{"sql":{"type":"string"}},"required":["sql"]}`, false, true))
	}
	return t
}

// sqlResult renders columns and rows.
func sqlResult(cols []string, rows [][]any, truncated bool) *Result {
	if len(cols) == 0 {
		return &Result{Text: "Done."}
	}
	return &Result{Text: table(cols, rows, truncated)}
}

// quoteIdent escapes a dotted identifier for SHOW/DESCRIBE.
func quoteIdent(s string) string {
	parts := strings.Split(strings.TrimSpace(s), ".")
	for i, p := range parts {
		p = strings.Trim(p, "\"`")
		parts[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(parts, ".")
}

func backtickIdent(s string) string {
	parts := strings.Split(strings.TrimSpace(s), ".")
	for i, p := range parts {
		p = strings.Trim(p, "\"`")
		parts[i] = "`" + strings.ReplaceAll(p, "`", "``") + "`"
	}
	return strings.Join(parts, ".")
}

// ---- Snowflake ----

// SnowflakeTokenHeader tells the SQL API the bearer is a programmatic
// access token rather than an OAuth token.
const snowflakeTokenType = "PROGRAMMATIC_ACCESS_TOKEN"

type snowflakeConnector struct{}

func (snowflakeConnector) Spec() Spec {
	return Spec{
		Type: "snowflake", Name: "Snowflake", SecretKind: "credentials",
		Description: "Query your Snowflake account through its SQL API with a programmatic access token. Read-only by default; nothing to install.",
		SecretLabel: "Programmatic access token", SecretHint: "A programmatic access token of a user with a least-privilege role",
		Fields: []Field{
			{Key: "accountUrl", Label: "Account URL", Type: "text", Placeholder: "https://myorg-myaccount.snowflakecomputing.com", Required: true, Hint: "Organization-account URL; the region form works too."},
			{Key: "warehouse", Label: "Warehouse", Type: "text", Placeholder: "COMPUTE_WH", Hint: "Used for every query; the user's default otherwise."},
			{Key: "database", Label: "Database", Type: "text", Placeholder: "ANALYTICS"},
			{Key: "schema", Label: "Schema", Type: "text", Placeholder: "PUBLIC"},
			{Key: "role", Label: "Role", Type: "text", Placeholder: "ANALYST", Hint: "The user's default role when empty."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "On: SELECT, SHOW, DESCRIBE. Off: any statement, after a confirmation."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 5000)."},
		},
		Docs: "/docs/connectors#snowflake",
	}
}

func (snowflakeConnector) Validate(cfg Config) (Config, error) {
	base := strings.TrimRight(cfg.str("accountUrl", ""), "/")
	if base == "" {
		return nil, errors.New("accountUrl is required")
	}
	if !strings.HasPrefix(base, "https://") {
		if strings.Contains(base, "://") {
			return nil, errors.New("accountUrl must be an https URL")
		}
		base = "https://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || !strings.HasSuffix(strings.ToLower(u.Host), ".snowflakecomputing.com") {
		return nil, errors.New("accountUrl must be your <org>-<account>.snowflakecomputing.com address")
	}
	return Config{
		"accountUrl": "https://" + u.Host, "warehouse": cfg.str("warehouse", ""), "database": cfg.str("database", ""), "schema": cfg.str("schema", ""), "role": cfg.str("role", ""),
		"readOnly": cfg.ReadOnly(), "maxRows": cfg.integer("maxRows", 200, 1, 5000),
	}, nil
}

func (snowflakeConnector) Tools(cfg Config) []model.ToolSnapshot { return sqlTools(cfg, "database") }

type snowflakeSession struct {
	h   *httpBase
	cfg Config
}

func (snowflakeConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	tok := strings.TrimSpace(string(secret))
	if tok == "" {
		return nil, errors.New("authentication failed: a programmatic access token is required")
	}
	h, err := newHTTPBase(g, cfg.str("accountUrl", ""), 90*time.Second)
	if err != nil {
		return nil, err
	}
	h.header["Authorization"] = "Bearer " + tok
	h.header["X-Snowflake-Authorization-Token-Type"] = snowflakeTokenType
	s := &snowflakeSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *snowflakeSession) Facts() map[string]any { return nil }
func (s *snowflakeSession) Close() error          { return nil }
func (s *snowflakeSession) Ping(ctx context.Context) error {
	_, _, _, err := s.run(ctx, "SELECT 1", 1)
	return err
}

type snowflakeResponse struct {
	Code            string `json:"code"`
	Message         string `json:"message"`
	StatementHandle string `json:"statementHandle"`
	ResultSetMeta   struct {
		NumRows int64 `json:"numRows"`
		RowType []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"rowType"`
		PartitionInfo []struct {
			RowCount int64 `json:"rowCount"`
		} `json:"partitionInfo"`
	} `json:"resultSetMetaData"`
	Data [][]*string `json:"data"`
}

// run submits a statement and waits for its first partition.
func (s *snowflakeSession) run(ctx context.Context, sql string, limit int) ([]string, [][]any, bool, error) {
	body := map[string]any{"statement": sql, "timeout": 60, "parameters": map[string]any{"MULTI_STATEMENT_COUNT": 1}}
	for _, k := range []string{"warehouse", "database", "schema", "role"} {
		if v := s.cfg.str(k, ""); v != "" {
			body[k] = v
		}
	}
	b, _ := json.Marshal(body)
	st, data, err := s.h.do(ctx, http.MethodPost, "/api/v2/statements", url.Values{"async": {"false"}}, b, nil)
	if err != nil {
		return nil, nil, false, err
	}
	var out snowflakeResponse
	_ = json.Unmarshal(data, &out)
	// 202: still running; poll the handle until it lands or the context ends.
	for st == http.StatusAccepted && out.StatementHandle != "" {
		select {
		case <-ctx.Done():
			return nil, nil, false, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
		st, data, err = s.h.do(ctx, http.MethodGet, "/api/v2/statements/"+url.PathEscape(out.StatementHandle), nil, nil, nil)
		if err != nil {
			return nil, nil, false, err
		}
		out = snowflakeResponse{}
		_ = json.Unmarshal(data, &out)
	}
	if st >= 300 {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			return nil, nil, false, httpErr(st, data)
		}
		if st == 401 || st == 403 {
			return nil, nil, false, fmt.Errorf("authentication failed (%d): %s", st, msg)
		}
		return nil, nil, false, fmt.Errorf("snowflake: %s", msg)
	}
	cols := make([]string, 0, len(out.ResultSetMeta.RowType))
	for _, c := range out.ResultSetMeta.RowType {
		cols = append(cols, c.Name)
	}
	rows := make([][]any, 0, len(out.Data))
	for _, r := range out.Data {
		if len(rows) >= limit {
			break
		}
		row := make([]any, len(r))
		for i, v := range r {
			if v == nil {
				row[i] = nil
			} else {
				row[i] = *v
			}
		}
		rows = append(rows, row)
	}
	truncated := int64(len(rows)) < out.ResultSetMeta.NumRows
	return cols, rows, truncated, nil
}

func (s *snowflakeSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := s.cfg.integer("maxRows", 200, 1, 5000)
	exec := func(sql string) (*Result, error) {
		cols, rows, trunc, err := s.run(ctx, sql, limit)
		if err != nil {
			return errResult("%v", err), nil
		}
		return sqlResult(cols, rows, trunc), nil
	}
	switch name {
	case "query":
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		if s.cfg.ReadOnly() {
			if err := readOnlyQuery(sql); err != nil {
				return errResult("%v", err), nil
			}
		}
		return exec(sql)
	case "execute":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		return exec(sql)
	case "list_tables":
		db, sch := a.str("database"), a.str("schema")
		if db == "" {
			db = s.cfg.str("database", "")
		}
		if sch == "" {
			sch = s.cfg.str("schema", "")
		}
		scope := ""
		switch {
		case db != "" && sch != "":
			scope = " IN SCHEMA " + quoteIdent(db+"."+sch)
		case db != "":
			scope = " IN DATABASE " + quoteIdent(db)
		}
		cols, rows, trunc, err := s.run(ctx, "SHOW TERSE OBJECTS"+scope, limit)
		if err != nil {
			return errResult("%v", err), nil
		}
		return sqlResult(cols, rows, trunc), nil
	case "describe_table":
		t := strings.TrimSpace(a.str("table"))
		if t == "" {
			return errResult("table is required"), nil
		}
		return exec("DESCRIBE TABLE " + quoteIdent(t))
	}
	return nil, ErrUnknownTool
}

// ---- Databricks SQL ----

type databricksConnector struct{}

func (databricksConnector) Spec() Spec {
	return Spec{
		Type: "databricks", Name: "Databricks SQL", SecretKind: "credentials",
		Description: "Query a Databricks SQL warehouse through the statement API with a personal access token. Read-only by default; nothing to install.",
		SecretLabel: "Personal access token", SecretHint: "dapi… token of a user or service principal",
		Fields: []Field{
			{Key: "host", Label: "Workspace URL", Type: "text", Placeholder: "https://adb-1234567890.12.azuredatabricks.net", Required: true},
			{Key: "warehouseId", Label: "SQL warehouse id", Type: "text", Placeholder: "abcdef1234567890", Required: true, Hint: "SQL Warehouses → the warehouse → Connection details."},
			{Key: "catalog", Label: "Catalog", Type: "text", Placeholder: "main"},
			{Key: "schema", Label: "Schema", Type: "text", Placeholder: "default"},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "On: SELECT, SHOW, DESCRIBE. Off: any statement, after a confirmation."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 5000)."},
		},
		Docs: "/docs/connectors#databricks",
	}
}

func (databricksConnector) Validate(cfg Config) (Config, error) {
	host := strings.TrimRight(cfg.str("host", ""), "/")
	if host == "" {
		return nil, errors.New("host is required")
	}
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	u, err := url.Parse(host)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("host must be your https workspace URL")
	}
	wh := cfg.str("warehouseId", "")
	if wh == "" {
		return nil, errors.New("warehouseId is required")
	}
	return Config{"host": "https://" + u.Host, "warehouseId": wh, "catalog": cfg.str("catalog", ""), "schema": cfg.str("schema", ""), "readOnly": cfg.ReadOnly(), "maxRows": cfg.integer("maxRows", 200, 1, 5000)}, nil
}

func (databricksConnector) Tools(cfg Config) []model.ToolSnapshot { return sqlTools(cfg, "catalog") }

type databricksSession struct {
	h   *httpBase
	cfg Config
}

func (databricksConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := openBearer(g, cfg.str("host", ""), secret)
	if err != nil {
		return nil, err
	}
	h.client.Timeout = 90 * time.Second
	s := &databricksSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *databricksSession) Facts() map[string]any { return nil }
func (s *databricksSession) Close() error          { return nil }
func (s *databricksSession) Ping(ctx context.Context) error {
	_, _, _, err := s.run(ctx, "SELECT 1", 1)
	return err
}

type databricksStatement struct {
	StatementID string `json:"statement_id"`
	Status      struct {
		State string `json:"state"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"status"`
	Manifest struct {
		Schema struct {
			Columns []struct {
				Name string `json:"name"`
				Type string `json:"type_text"`
			} `json:"columns"`
		} `json:"schema"`
		TotalRowCount int64 `json:"total_row_count"`
		Truncated     bool  `json:"truncated"`
	} `json:"manifest"`
	Result struct {
		DataArray [][]*string `json:"data_array"`
	} `json:"result"`
}

func (s *databricksSession) run(ctx context.Context, sql string, limit int) ([]string, [][]any, bool, error) {
	body := map[string]any{"statement": sql, "warehouse_id": s.cfg.str("warehouseId", ""), "wait_timeout": "30s", "on_wait_timeout": "CONTINUE", "disposition": "INLINE", "format": "JSON_ARRAY", "row_limit": limit}
	if c := s.cfg.str("catalog", ""); c != "" {
		body["catalog"] = c
	}
	if sc := s.cfg.str("schema", ""); sc != "" {
		body["schema"] = sc
	}
	b, _ := json.Marshal(body)
	st, data, err := s.h.do(ctx, http.MethodPost, "/api/2.0/sql/statements", nil, b, nil)
	if err != nil {
		return nil, nil, false, err
	}
	if st >= 300 {
		return nil, nil, false, httpErr(st, data)
	}
	var out databricksStatement
	_ = json.Unmarshal(data, &out)
	for out.Status.State == "PENDING" || out.Status.State == "RUNNING" {
		select {
		case <-ctx.Done():
			return nil, nil, false, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
		st, data, err = s.h.do(ctx, http.MethodGet, "/api/2.0/sql/statements/"+url.PathEscape(out.StatementID), nil, nil, nil)
		if err != nil {
			return nil, nil, false, err
		}
		if st >= 300 {
			return nil, nil, false, httpErr(st, data)
		}
		out = databricksStatement{}
		_ = json.Unmarshal(data, &out)
	}
	if out.Status.State != "SUCCEEDED" {
		msg := out.Status.Error.Message
		if msg == "" {
			msg = strings.ToLower(out.Status.State)
		}
		return nil, nil, false, fmt.Errorf("databricks: %s", msg)
	}
	cols := make([]string, 0, len(out.Manifest.Schema.Columns))
	for _, c := range out.Manifest.Schema.Columns {
		cols = append(cols, c.Name)
	}
	rows := make([][]any, 0, len(out.Result.DataArray))
	for _, r := range out.Result.DataArray {
		row := make([]any, len(r))
		for i, v := range r {
			if v == nil {
				row[i] = nil
			} else {
				row[i] = *v
			}
		}
		rows = append(rows, row)
	}
	return cols, rows, out.Manifest.Truncated || int64(len(rows)) < out.Manifest.TotalRowCount, nil
}

func (s *databricksSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := s.cfg.integer("maxRows", 200, 1, 5000)
	exec := func(sql string) (*Result, error) {
		cols, rows, trunc, err := s.run(ctx, sql, limit)
		if err != nil {
			return errResult("%v", err), nil
		}
		return sqlResult(cols, rows, trunc), nil
	}
	switch name {
	case "query":
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		if s.cfg.ReadOnly() {
			if err := readOnlyQuery(sql); err != nil {
				return errResult("%v", err), nil
			}
		}
		return exec(sql)
	case "execute":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		return exec(sql)
	case "list_tables":
		cat, sch := a.str("catalog"), a.str("schema")
		if cat == "" {
			cat = s.cfg.str("catalog", "")
		}
		if sch == "" {
			sch = s.cfg.str("schema", "")
		}
		switch {
		case cat != "" && sch != "":
			return exec("SHOW TABLES IN " + backtickIdent(cat+"."+sch))
		case sch != "":
			return exec("SHOW TABLES IN " + backtickIdent(sch))
		case cat != "":
			return exec("SHOW SCHEMAS IN " + backtickIdent(cat))
		}
		return exec("SHOW TABLES")
	case "describe_table":
		t := strings.TrimSpace(a.str("table"))
		if t == "" {
			return errResult("table is required"), nil
		}
		return exec("DESCRIBE TABLE " + backtickIdent(t))
	}
	return nil, ErrUnknownTool
}
