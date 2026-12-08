package connectors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(mssqlConnector{}) }

// mssqlConnector speaks TDS to SQL Server / Azure SQL through go-mssqldb.
type mssqlConnector struct{}

func (mssqlConnector) Spec() Spec {
	return Spec{
		Type: "mssql", Name: "SQL Server", SecretKind: "dsn",
		Description: "Query and inspect your SQL Server or Azure SQL from the agent. Paste a connection string; the gateway connects for you, nothing to install.",
		SecretLabel: "Connection string", SecretHint: "sqlserver://user:password@host:1433?database=app&encrypt=true",
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Only SELECT statements are sent. Turn off to expose execute."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 2000)."},
			{Key: "statementTimeoutMs", Label: "Statement timeout (ms)", Type: "number", Default: 15000, Hint: "Max 60000."},
		},
		Docs: "/docs/connectors#sql-server",
	}
}

func (mssqlConnector) Validate(cfg Config) (Config, error) {
	out := Config{"readOnly": cfg.ReadOnly(), "maxRows": cfg.integer("maxRows", 200, 1, 2000), "statementTimeoutMs": cfg.integer("statementTimeoutMs", 15000, 500, 60000)}
	if v, ok := cfg["serverVersion"]; ok {
		out["serverVersion"] = v
	}
	return out, nil
}

func (mssqlConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	tools := []model.ToolSnapshot{
		tool("query", "Run a SQL query", "Run one SELECT and return the rows as a table. Parameters go in `params` as @p1, @p2…; rows are capped by `limit`. "+map[bool]string{true: "Only SELECT statements are accepted (read-only).", false: "Writes go through execute."}[ro],
			`{"type":"object","properties":{"sql":{"type":"string"},"params":{"type":"array","items":{}},"limit":{"type":"integer"}},"required":["sql"]}`, ro, !ro),
		tool("schema", "Inspect the schema", "List the tables of the database, or the columns of one table when `table` is given (schema.table or table).",
			`{"type":"object","properties":{"table":{"type":"string"}}}`, true, false),
	}
	if !ro {
		tools = append(tools, tool("execute", "Execute a write statement", "Run an INSERT, UPDATE, DELETE or DDL statement and return the affected row count. Irreversible: confirm with the user before destructive changes.",
			`{"type":"object","properties":{"sql":{"type":"string"},"params":{"type":"array","items":{}}},"required":["sql"]}`, false, true))
	}
	return tools
}

type mssqlSession struct {
	db    *sql.DB
	cfg   Config
	facts map[string]any
}

// guardNetDialer adapts the SSRF guard to go-mssqldb's Dialer interface.
type guardNetDialer struct{ g Dialer }

func (d guardNetDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.g.DialContext(ctx, network, addr)
}

func (mssqlConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	dsn := strings.TrimSpace(string(secret))
	if dsn == "" {
		return nil, errors.New("connection string is empty")
	}
	if !strings.HasPrefix(dsn, "sqlserver://") && !strings.Contains(dsn, "server=") {
		dsn = "sqlserver://" + dsn
	}
	host := ""
	if u, err := url.Parse(dsn); err == nil && u.Host != "" {
		host = u.Hostname()
	} else if m := regexp.MustCompile(`(?i)server=([^;,]+)`).FindStringSubmatch(dsn); len(m) == 2 {
		host = strings.TrimPrefix(strings.TrimSpace(m[1]), "tcp:")
		if i := strings.IndexAny(host, ",:"); i > 0 {
			host = host[:i]
		}
	}
	if host == "" {
		return nil, errors.New("connection string has no host")
	}
	if err := guardHost(g, host); err != nil {
		return nil, err
	}
	connector, err := mssql.NewConnector(dsn)
	if err != nil {
		return nil, errors.New("connection string is not valid (expected sqlserver://user:password@host:1433?database=app)")
	}
	connector.Dialer = guardNetDialer{g}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(2 * time.Minute)
	db.SetConnMaxLifetime(30 * time.Minute)
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s := &mssqlSession{db: db, cfg: cfg, facts: map[string]any{}}
	var version string
	if err := db.QueryRowContext(pctx, "select @@VERSION").Scan(&version); err != nil {
		db.Close()
		return nil, sanitizeSQLErr(err)
	}
	if i := strings.Index(version, "\n"); i > 0 {
		version = version[:i]
	}
	s.facts["serverVersion"] = strings.TrimSpace(version)
	return s, nil
}

func (s *mssqlSession) Facts() map[string]any          { return s.facts }
func (s *mssqlSession) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *mssqlSession) Close() error                   { return s.db.Close() }

var selectOnly = regexp.MustCompile(`(?is)^\s*(with\b|select\b)`)

// writesInDisguise catches the statements that open like a read and change
// data anyway: SELECT … INTO makes a table, and a common table expression
// can lead a DELETE, an UPDATE, an INSERT or a MERGE.
var writesInDisguise = regexp.MustCompile(`(?is)\b(into\b|delete\b|update\b|insert\b|merge\b|truncate\b|drop\b|alter\b|create\b|exec(ute)?\b|grant\b|revoke\b)`)

// readOnlySQL accepts a single statement that only reads. The rolled-back
// transaction in read() is what actually guarantees it; this refusal exists
// so the agent is told plainly rather than watching its write vanish.
func readOnlySQL(q string) error {
	if !selectOnly.MatchString(q) {
		return errors.New("only SELECT statements are allowed on a read-only connector")
	}
	if i := strings.Index(q, ";"); i >= 0 && strings.TrimSpace(q[i+1:]) != "" {
		return errors.New("one statement at a time")
	}
	if writesInDisguise.MatchString(q) {
		return errors.New("this statement writes: a read-only connector runs it in a transaction it rolls back, so turn read-only off to keep the change")
	}
	return nil
}

// read runs a statement and discards whatever it changed. SQL Server has no
// read-only transaction to ask for, so the guard cannot be the shape of the
// statement alone: SELECT … INTO creates a table, and a CTE can lead a
// DELETE or an INSERT. Reading inside a transaction that is always rolled
// back makes the promise hold whatever the statement turns out to be.
func (s *mssqlSession) read(ctx context.Context, q string, limit int, params []any) ([]string, [][]any, bool, error) {
	if !s.cfg.ReadOnly() {
		rows, err := s.db.QueryContext(ctx, q, namedParams(params)...)
		if err != nil {
			return nil, nil, false, err
		}
		defer rows.Close()
		return scanRows(rows, limit)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return nil, nil, false, err
	}
	defer tx.Rollback() //nolint:errcheck // the rollback is the point
	rows, err := tx.QueryContext(ctx, q, namedParams(params)...)
	if err != nil {
		return nil, nil, false, err
	}
	defer rows.Close()
	return scanRows(rows, limit)
}

func (s *mssqlSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	qctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.integer("statementTimeoutMs", 15000, 500, 60000))*time.Millisecond)
	defer cancel()
	switch name {
	case "query":
		q := strings.TrimSpace(a.str("sql"))
		if q == "" {
			return errResult("sql is required"), nil
		}
		if s.cfg.ReadOnly() {
			if err := readOnlySQL(q); err != nil {
				return errResult("%v", err), nil
			}
		}
		limit := a.integer("limit", s.cfg.integer("maxRows", 200, 1, 2000), 1, 2000)
		cols, out, truncated, err := s.read(qctx, q, limit, a.anyList("params"))
		if err != nil {
			return errResult("%v", sanitizeSQLErr(err)), nil
		}
		return &Result{Text: table(cols, out, truncated)}, nil
	case "execute":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		q := strings.TrimSpace(a.str("sql"))
		if q == "" {
			return errResult("sql is required"), nil
		}
		res, err := s.db.ExecContext(qctx, q, namedParams(a.anyList("params"))...)
		if err != nil {
			return errResult("%v", sanitizeSQLErr(err)), nil
		}
		n, _ := res.RowsAffected()
		return &Result{Text: fmt.Sprintf("%d row(s) affected", n)}, nil
	case "schema":
		tbl := strings.TrimSpace(a.str("table"))
		if tbl == "" {
			rows, err := s.db.QueryContext(qctx, "select table_schema, table_name, table_type from information_schema.tables order by 1, 2")
			if err != nil {
				return errResult("%v", sanitizeSQLErr(err)), nil
			}
			cols, out, trunc, _ := scanRows(rows, 500)
			rows.Close()
			return &Result{Text: table(cols, out, trunc)}, nil
		}
		schema, name := "dbo", tbl
		if i := strings.Index(tbl, "."); i > 0 {
			schema, name = tbl[:i], tbl[i+1:]
		}
		rows, err := s.db.QueryContext(qctx, "select column_name, data_type, character_maximum_length, is_nullable, column_default from information_schema.columns where table_schema = @p1 and table_name = @p2 order by ordinal_position", schema, name)
		if err != nil {
			return errResult("%v", sanitizeSQLErr(err)), nil
		}
		cols, out, _, _ := scanRows(rows, 1000)
		rows.Close()
		if len(out) == 0 {
			return errResult("table %s.%s not found", schema, name), nil
		}
		return &Result{Text: fmt.Sprintf("Table %s.%s\n\n%s", schema, name, table(cols, out, false))}, nil
	}
	return nil, ErrUnknownTool
}

// namedParams turns positional params into @p1, @p2… as go-mssqldb expects.
func namedParams(vals []any) []any {
	out := make([]any, 0, len(vals))
	for i, v := range vals {
		out = append(out, sql.Named(fmt.Sprintf("p%d", i+1), v))
	}
	return out
}
