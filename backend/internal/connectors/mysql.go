package connectors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(mysqlConnector{}) }

type mysqlConnector struct{}

// The driver only dials through globally registered network names, so each
// session registers its own (a dialer may be a per-machine tunnel) and
// removes it on Close.
var mysqlNetSeq atomic.Uint64

func registerMysqlDialer(g Dialer) string {
	name := fmt.Sprintf("exorails-%d", mysqlNetSeq.Add(1))
	mysql.RegisterDialContext(name, func(ctx context.Context, addr string) (net.Conn, error) {
		return g.DialContext(ctx, "tcp", addr)
	})
	return name
}

func (mysqlConnector) Spec() Spec {
	return Spec{
		Type: "mysql", Name: "MySQL", SecretKind: "dsn",
		Description: "Query, inspect and explain your MySQL or MariaDB from the agent. Paste a connection string; the gateway connects for you, nothing to install.",
		SecretLabel: "Connection string", SecretHint: "mysql://user:password@host:3306/dbname?tls=true  (or user:password@tcp(host:3306)/dbname)",
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Runs every query in a READ ONLY transaction. Turn off to expose an execute tool for writes."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 2000)."},
			{Key: "statementTimeoutMs", Label: "Statement timeout (ms)", Type: "number", Default: 15000, Hint: "SELECTs longer than this are cancelled (max 60000)."},
		},
		Docs: "/docs/connectors#mysql",
	}
}

func (mysqlConnector) Validate(cfg Config) (Config, error) {
	out := Config{
		"readOnly":           cfg.ReadOnly(),
		"maxRows":            cfg.integer("maxRows", 200, 1, 2000),
		"statementTimeoutMs": cfg.integer("statementTimeoutMs", 15000, 500, 60000),
	}
	if v, ok := cfg["serverVersion"]; ok {
		out["serverVersion"] = v
	}
	return out, nil
}

func (mysqlConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	limit := cfg.integer("maxRows", 200, 1, 2000)
	tools := []model.ToolSnapshot{
		tool("query", "Run a SQL query", "Run one SQL statement and return the rows as a table. Parameters go in `params` as ? placeholders. Rows are capped by `limit` (default "+fmt.Sprint(limit)+"). "+roNote(ro),
			`{"type":"object","properties":{"sql":{"type":"string","description":"One SQL statement"},"params":{"type":"array","items":{},"description":"Positional parameters for ? placeholders"},"limit":{"type":"integer"}},"required":["sql"]}`, ro, !ro),
		tool("schema", "Inspect the schema", "List the tables of the database, or the columns, keys and indexes of one table when `table` is given.",
			`{"type":"object","properties":{"table":{"type":"string"}}}`, true, false),
		tool("explain", "Explain a query plan", "Return the execution plan of a SELECT (EXPLAIN).",
			`{"type":"object","properties":{"sql":{"type":"string"}},"required":["sql"]}`, true, false),
	}
	if !ro {
		tools = append(tools, tool("execute", "Execute a write statement", "Run an INSERT, UPDATE, DELETE or DDL statement and return the affected row count. Irreversible: confirm with the user before destructive changes.",
			`{"type":"object","properties":{"sql":{"type":"string"},"params":{"type":"array","items":{}}},"required":["sql"]}`, false, true))
	}
	return tools
}

type mysqlSession struct {
	db    *sql.DB
	cfg   Config
	facts map[string]any
	net   string // driver network name registered for this session
}

func (mysqlConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	raw := strings.TrimSpace(string(secret))
	if raw == "" {
		return nil, errors.New("connection string is empty")
	}
	// Accept a URL form (mysql://user:pass@host:port/db) as well as the
	// driver's native DSN.
	raw = normalizeMySQLDSN(raw)
	c, err := mysql.ParseDSN(raw)
	if err != nil {
		return nil, errors.New("connection string is not valid (expected mysql://user:password@host:3306/db or user:password@tcp(host:3306)/db)")
	}
	if c.Addr == "" {
		return nil, errors.New("connection string has no host")
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		host = c.Addr
	}
	if err := guardHost(g, host); err != nil {
		return nil, err
	}
	netName := registerMysqlDialer(g)
	c.Net = netName
	lockMySQLConfig(c)
	adoptMySQLTLSParams(c)
	db, err := sql.Open("mysql", c.FormatDSN())
	if err != nil {
		return nil, sanitizeSQLErr(err)
	}
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(2 * time.Minute)
	db.SetConnMaxLifetime(30 * time.Minute)
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s := &mysqlSession{db: db, cfg: cfg, facts: map[string]any{}, net: netName}
	var version string
	if err := db.QueryRowContext(pctx, "select version()").Scan(&version); err != nil {
		s.Close()
		return nil, sanitizeSQLErr(err)
	}
	s.facts["serverVersion"] = version
	return s, nil
}

func (s *mysqlSession) Facts() map[string]any          { return s.facts }
func (s *mysqlSession) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *mysqlSession) Close() error {
	err := s.db.Close()
	mysql.DeregisterDialContext(s.net)
	return err
}

func (s *mysqlSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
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
		return s.exec(ctx, a)
	case "schema":
		return s.schema(ctx, a)
	case "explain":
		return s.explain(ctx, a)
	}
	return nil, ErrUnknownTool
}

func (s *mysqlSession) query(ctx context.Context, a args, _ bool) (*Result, error) {
	q := strings.TrimSpace(a.str("sql"))
	if q == "" {
		return errResult("sql is required"), nil
	}
	limit := a.integer("limit", s.cfg.integer("maxRows", 200, 1, 2000), 1, 2000)
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: s.cfg.ReadOnly()})
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	defer tx.Rollback() //nolint:errcheck
	_, _ = tx.ExecContext(ctx, fmt.Sprintf("set session max_execution_time = %d", s.cfg.integer("statementTimeoutMs", 15000, 500, 60000)))
	rows, err := tx.QueryContext(ctx, q, a.anyList("params")...)
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	cols, out, truncated, err := scanRows(rows, limit)
	rows.Close()
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	if len(cols) == 0 {
		return &Result{Text: "no columns returned"}, nil
	}
	return &Result{Text: table(cols, out, truncated)}, nil
}

func (s *mysqlSession) exec(ctx context.Context, a args) (*Result, error) {
	q := strings.TrimSpace(a.str("sql"))
	if q == "" {
		return errResult("sql is required"), nil
	}
	res, err := s.db.ExecContext(ctx, q, a.anyList("params")...)
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	n, _ := res.RowsAffected()
	return &Result{Text: fmt.Sprintf("%d row(s) affected", n)}, nil
}

func (s *mysqlSession) explain(ctx context.Context, a args) (*Result, error) {
	q := strings.TrimSpace(a.str("sql"))
	if q == "" {
		return errResult("sql is required"), nil
	}
	rows, err := s.db.QueryContext(ctx, "EXPLAIN "+q)
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	cols, out, _, err := scanRows(rows, 500)
	rows.Close()
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	return &Result{Text: table(cols, out, false)}, nil
}

func (s *mysqlSession) schema(ctx context.Context, a args) (*Result, error) {
	tbl := strings.TrimSpace(a.str("table"))
	if tbl == "" {
		rows, err := s.db.QueryContext(ctx, "select table_name, table_type from information_schema.tables where table_schema = database() order by table_name limit 500")
		if err != nil {
			return errResult("%v", sanitizeSQLErr(err)), nil
		}
		cols, out, trunc, _ := scanRows(rows, 500)
		rows.Close()
		return &Result{Text: table(cols, out, trunc)}, nil
	}
	rows, err := s.db.QueryContext(ctx, "select column_name, column_type, is_nullable, column_key, column_default from information_schema.columns where table_schema = database() and table_name = ? order by ordinal_position", tbl)
	if err != nil {
		return errResult("%v", sanitizeSQLErr(err)), nil
	}
	cols, out, _, _ := scanRows(rows, 1000)
	rows.Close()
	if len(out) == 0 {
		return errResult("table %s not found", tbl), nil
	}
	return &Result{Text: fmt.Sprintf("Table %s\n\n%s", tbl, table(cols, out, false))}, nil
}

// scanRows reads up to limit rows into [][]any.
func scanRows(rows *sql.Rows, limit int) (cols []string, out [][]any, truncated bool, err error) {
	cols, err = rows.Columns()
	if err != nil {
		return nil, nil, false, err
	}
	for rows.Next() {
		if len(out) >= limit {
			truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return cols, out, truncated, err
		}
		out = append(out, vals)
	}
	return cols, out, truncated, rows.Err()
}

// normalizeMySQLDSN turns a mysql:// URL into the driver's DSN form. It
// parses rather than cuts the string: a password is percent-encoded in a URL
// and must be decoded before it reaches the driver, which expects the DSN
// form where it is literal. The driver also wants the slash before the
// parameters even when no database is named, which a URL copied from a
// provider's console often omits.
func normalizeMySQLDSN(raw string) string {
	if !strings.HasPrefix(raw, "mysql://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	creds := ""
	if u.User != nil {
		creds = u.User.Username()
		if pw, ok := u.User.Password(); ok {
			creds += ":" + pw
		}
		creds += "@"
	}
	db := strings.TrimPrefix(u.Path, "/")
	dsn := fmt.Sprintf("%stcp(%s)/%s", creds, u.Host, db)
	if q := u.RawQuery; q != "" {
		dsn += "?" + q
	}
	return dsn
}

// mysqlMaxPacket caps what one packet from the server may make the gateway
// hold in memory; it is the driver's own default.
const mysqlMaxPacket = 64 << 20

// lockMySQLConfig overrides every setting of a customer's connection string
// that acts on the gateway rather than on the customer's server. The string
// is untrusted, and so is the server it names: with allowAllFiles a server
// answers any query by asking for a local file, and the driver sends it.
func lockMySQLConfig(c *mysql.Config) {
	c.AllowAllFiles = false
	c.MultiStatements = false
	c.InterpolateParams = false
	c.Timeout = 8 * time.Second
	c.ReadTimeout = 30 * time.Second
	c.WriteTimeout = 30 * time.Second
	if c.MaxAllowedPacket <= 0 || c.MaxAllowedPacket > mysqlMaxPacket {
		c.MaxAllowedPacket = mysqlMaxPacket
	}
	if c.Params == nil {
		c.Params = map[string]string{}
	}
}

// adoptMySQLTLSParams turns the TLS spellings the hosted providers hand out
// into the one the driver understands. Aiven and DigitalOcean print
// ssl-mode=REQUIRED, PlanetScale sslaccept=strict, others copy PostgreSQL's
// sslmode=require; the driver knows only tls=. Left alone they are carried
// as unknown parameters, the connection is attempted in clear, and a server
// that requires TLS simply refuses it — with a message about the credential.
func adoptMySQLTLSParams(c *mysql.Config) {
	if c.TLSConfig != "" {
		return
	}
	for _, key := range []string{"ssl-mode", "sslmode", "ssl_mode", "ssl", "sslaccept", "useSSL"} {
		v, ok := c.Params[key]
		if !ok {
			continue
		}
		delete(c.Params, key)
		if c.TLSConfig != "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "disabled", "disable", "false", "0", "off":
			// The customer asked for no TLS: leave the driver's default.
		case "skip-verify", "prefer", "preferred", "accept_invalid_certs", "allow":
			c.TLSConfig = "skip-verify"
		default: // required, verify_ca, verify-full, strict, true, 1…
			c.TLSConfig = "true"
		}
	}
}

func sanitizeSQLErr(err error) error {
	msg := err.Error()
	low := strings.ToLower(msg)
	if strings.Contains(low, "access denied") || strings.Contains(low, "password") {
		return errors.New("authentication failed")
	}
	if strings.Contains(msg, "://") || strings.Contains(low, "dial") || strings.Contains(low, "destination not allowed") {
		if strings.Contains(low, "destination not allowed") {
			return errors.New("destination not allowed")
		}
		return errors.New("connection failed")
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return errors.New(msg)
}

// guardHost validates a bare host through the SSRF guard.
func guardHost(g Dialer, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		_, err := g.ValidateURL("https://" + net.JoinHostPort(host, "1"))
		return err
	}
	_, err := g.ValidateURL("https://" + host)
	return err
}
