package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(postgres{}) }

// postgres speaks the PostgreSQL wire protocol through pgx.
type postgres struct{}

func (postgres) Spec() Spec {
	return Spec{
		Type: "postgres", Name: "PostgreSQL", SecretKind: "dsn",
		Description: "Query, inspect and explain your database from the agent. Paste a connection string; the gateway connects for you, nothing to install.",
		SecretLabel: "Connection string", SecretHint: "postgres://user:password@host:5432/dbname?sslmode=require",
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Runs every query in a READ ONLY transaction. Turn off to expose an execute tool for writes."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 2000)."},
			{Key: "statementTimeoutMs", Label: "Statement timeout (ms)", Type: "number", Default: 15000, Hint: "Queries longer than this are cancelled (max 60000)."},
		},
		Docs: "/docs/connectors#postgresql",
	}
}

func (postgres) Validate(cfg Config) (Config, error) {
	out := Config{
		"readOnly":           cfg.ReadOnly(),
		"maxRows":            cfg.integer("maxRows", 200, 1, 2000),
		"statementTimeoutMs": cfg.integer("statementTimeoutMs", 15000, 500, 60000),
	}
	for _, k := range []string{"serverVersion"} {
		if v, ok := cfg[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (p postgres) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	tools := []model.ToolSnapshot{
		tool("query", "Run a SQL query", "Run one SQL statement and return the rows as a table. Parameters go in `params` as $1, $2… Rows are capped by `limit` (default "+fmt.Sprint(cfg.integer("maxRows", 200, 1, 2000))+"). "+roNote(ro),
			`{"type":"object","properties":{"sql":{"type":"string","description":"One SQL statement"},"params":{"type":"array","items":{},"description":"Positional parameters for $1, $2…"},"limit":{"type":"integer","description":"Maximum rows to return"}},"required":["sql"]}`, ro, !ro),
		tool("schema", "Inspect the schema", "List the tables of the database, or the columns, keys and indexes of one table when `table` is given.",
			`{"type":"object","properties":{"schema":{"type":"string","description":"Schema name (default: all user schemas)"},"table":{"type":"string","description":"Table name to describe"}}}`, true, false),
		tool("explain", "Explain a query plan", "Return the execution plan of a statement (EXPLAIN). With `analyze` true the statement is executed to measure it"+map[bool]string{true: " (only reads are possible on this read-only connector)", false: ""}[ro]+".",
			`{"type":"object","properties":{"sql":{"type":"string"},"analyze":{"type":"boolean"}},"required":["sql"]}`, true, false),
	}
	if !ro {
		tools = append(tools, tool("execute", "Execute a write statement", "Run an INSERT, UPDATE, DELETE or DDL statement inside a transaction and return the affected row count (or the RETURNING rows). Irreversible: confirm with the user before destructive changes.",
			`{"type":"object","properties":{"sql":{"type":"string"},"params":{"type":"array","items":{}}},"required":["sql"]}`, false, true))
	}
	return tools
}

func roNote(ro bool) string {
	if ro {
		return "The connection is read-only: writes are refused by the database."
	}
	return "Writes are allowed: prefer the execute tool for them."
}

type pgSession struct {
	pool  *pgxpool.Pool
	cfg   Config
	facts map[string]any
}

func (postgres) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	dsn := strings.TrimSpace(string(secret))
	if dsn == "" {
		return nil, errors.New("connection string is empty")
	}
	pc, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("connection string: %w", sanitizePgErr(err))
	}
	if pc.ConnConfig.Host == "" {
		return nil, errors.New("connection string has no host")
	}
	if ip := net.ParseIP(pc.ConnConfig.Host); ip != nil {
		if _, err := g.ValidateURL("https://" + net.JoinHostPort(pc.ConnConfig.Host, "1")); err != nil {
			return nil, err
		}
	} else if _, err := g.ValidateURL("https://" + pc.ConnConfig.Host); err != nil {
		return nil, err
	}
	pc.MaxConns = 3
	pc.MinConns = 0
	pc.MaxConnIdleTime = 2 * time.Minute
	pc.MaxConnLifetime = 30 * time.Minute
	pc.ConnConfig.ConnectTimeout = 8 * time.Second
	pc.ConnConfig.DialFunc = g.DialContext
	pc.ConnConfig.RuntimeParams["application_name"] = "exorails-connector"
	if cfg.ReadOnly() {
		pc.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, sanitizePgErr(err)
	}
	s := &pgSession{pool: pool, cfg: cfg, facts: map[string]any{}}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var version string
	if err := pool.QueryRow(pctx, "select current_setting('server_version')").Scan(&version); err != nil {
		pool.Close()
		return nil, sanitizePgErr(err)
	}
	s.facts["serverVersion"] = version
	return s, nil
}

func (s *pgSession) Facts() map[string]any { return s.facts }

func (s *pgSession) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *pgSession) Close() error {
	s.pool.Close()
	return nil
}

func (s *pgSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch name {
	case "query":
		return s.query(ctx, a, false)
	case "execute":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		return s.query(ctx, a, true)
	case "schema":
		return s.schema(ctx, a)
	case "explain":
		return s.explain(ctx, a)
	}
	return nil, ErrUnknownTool
}

func (s *pgSession) begin(ctx context.Context) (pgx.Tx, error) {
	opts := pgx.TxOptions{}
	if s.cfg.ReadOnly() {
		opts.AccessMode = pgx.ReadOnly
	}
	tx, err := s.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("set local statement_timeout = %d", s.cfg.integer("statementTimeoutMs", 15000, 500, 60000))); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

// query runs one statement; write reports affected rows when nothing is
// returned. The extended protocol used by pgx refuses multiple statements.
func (s *pgSession) query(ctx context.Context, a args, write bool) (*Result, error) {
	sql := strings.TrimSpace(a.str("sql"))
	if sql == "" {
		return errResult("sql is required"), nil
	}
	limit := a.integer("limit", s.cfg.integer("maxRows", 200, 1, 2000), 1, 2000)
	tx, err := s.begin(ctx)
	if err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, sql, a.anyList("params")...)
	if err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	cols := []string{}
	for _, f := range rows.FieldDescriptions() {
		cols = append(cols, f.Name)
	}
	var out [][]any
	truncated := false
	for rows.Next() {
		if len(out) >= limit {
			truncated = true
			break
		}
		vals, err := rows.Values()
		if err != nil {
			rows.Close()
			return errResult("%v", sanitizePgErr(err)), nil
		}
		out = append(out, vals)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	tag := rows.CommandTag()
	if write {
		if err := tx.Commit(ctx); err != nil {
			return errResult("commit: %v", sanitizePgErr(err)), nil
		}
	}
	if len(cols) == 0 {
		return &Result{Text: fmt.Sprintf("%s — %d row(s) affected", tag.String(), tag.RowsAffected())}, nil
	}
	return &Result{Text: table(cols, out, truncated)}, nil
}

func (s *pgSession) explain(ctx context.Context, a args) (*Result, error) {
	sql := strings.TrimSpace(a.str("sql"))
	if sql == "" {
		return errResult("sql is required"), nil
	}
	opts := "FORMAT TEXT"
	if a.boolean("analyze") {
		opts = "ANALYZE, BUFFERS, FORMAT TEXT"
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, "EXPLAIN ("+opts+") "+sql)
	if err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err == nil {
			b.WriteString(line + "\n")
		}
	}
	if err := rows.Err(); err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	return &Result{Text: clipOutput(b.String())}, nil
}

func (s *pgSession) schema(ctx context.Context, a args) (*Result, error) {
	tx, err := s.begin(ctx)
	if err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	schema, tbl := strings.TrimSpace(a.str("schema")), strings.TrimSpace(a.str("table"))
	if tbl == "" {
		rows, err := tx.Query(ctx, `select table_schema, table_name, table_type from information_schema.tables
			where table_schema not in ('pg_catalog', 'information_schema') and ($1 = '' or table_schema = $1) order by 1, 2 limit 500`, schema)
		if err != nil {
			return errResult("%v", sanitizePgErr(err)), nil
		}
		var out [][]any
		for rows.Next() {
			v, _ := rows.Values()
			out = append(out, v)
		}
		rows.Close()
		return &Result{Text: table([]string{"schema", "table", "type"}, out, len(out) >= 500)}, nil
	}
	if schema == "" {
		schema = "public"
	}
	rows, err := tx.Query(ctx, `select column_name, data_type, is_nullable, column_default from information_schema.columns where table_schema = $1 and table_name = $2 order by ordinal_position`, schema, tbl)
	if err != nil {
		return errResult("%v", sanitizePgErr(err)), nil
	}
	var cols [][]any
	for rows.Next() {
		v, _ := rows.Values()
		cols = append(cols, v)
	}
	rows.Close()
	if len(cols) == 0 {
		return errResult("table %s.%s not found", schema, tbl), nil
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Table %s.%s\n\n", schema, tbl))
	b.WriteString(table([]string{"column", "type", "nullable", "default"}, cols, false))
	idx, err := tx.Query(ctx, `select indexname, indexdef from pg_indexes where schemaname = $1 and tablename = $2 order by indexname`, schema, tbl)
	if err == nil {
		var out [][]any
		for idx.Next() {
			v, _ := idx.Values()
			out = append(out, v)
		}
		idx.Close()
		if len(out) > 0 {
			b.WriteString("\n\nIndexes\n\n" + table([]string{"index", "definition"}, out, false))
		}
	}
	fk, err := tx.Query(ctx, `select conname, pg_get_constraintdef(oid) from pg_constraint where conrelid = ($1 || '.' || quote_ident($2))::regclass and contype in ('p','f','u') order by contype, conname`, schema, tbl)
	if err == nil {
		var out [][]any
		for fk.Next() {
			v, _ := fk.Values()
			out = append(out, v)
		}
		fk.Close()
		if len(out) > 0 {
			b.WriteString("\n\nConstraints\n\n" + table([]string{"constraint", "definition"}, out, false))
		}
	}
	return &Result{Text: clipOutput(b.String())}, nil
}

// sanitizePgErr keeps the database's message and drops connection details.
func sanitizePgErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		msg := pgErr.Message
		if pgErr.Detail != "" {
			msg += " (" + pgErr.Detail + ")"
		}
		if pgErr.Hint != "" {
			msg += " hint: " + pgErr.Hint
		}
		return errors.New(msg)
	}
	msg := err.Error()
	if i := strings.Index(msg, "://"); i >= 0 {
		msg = "connection failed"
	}
	if strings.Contains(strings.ToLower(msg), "password") {
		msg = "authentication failed"
	}
	return errors.New(msg)
}
