package connectors

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// SQL Server needs a live server for a round-trip; it mirrors MySQL, which
// shares the database/sql plumbing. Here we lock down the guard rails.

func TestMSSQLGuardRails(t *testing.T) {
	for _, ok := range []string{"select 1", "  SELECT name FROM t", "WITH x AS (select 1) select * from x", "select 1;", "select 1 ; "} {
		if err := readOnlySQL(ok); err != nil {
			t.Fatalf("%q should be allowed: %v", ok, err)
		}
	}
	for _, bad := range []string{"update t set a = 1", "delete from t", "insert into t values (1)", "select 1; delete from t", "exec sp_who", "drop table t"} {
		if err := readOnlySQL(bad); err == nil {
			t.Fatalf("%q must be refused on a read-only connector", bad)
		}
	}
	params := namedParams([]any{"a", 2})
	if len(params) != 2 || params[0].(sql.NamedArg).Name != "p1" || params[1].(sql.NamedArg).Name != "p2" || params[1].(sql.NamedArg).Value != 2 {
		t.Fatalf("named params: %+v", params)
	}

	c, _ := Get("mssql")
	ro := toolNames(c.Tools(mustValidate(t, c, Config{"readOnly": true})))
	if ro["execute"] || !ro["query"] || !ro["schema"] {
		t.Fatalf("read-only tools: %v", ro)
	}
	if rw := toolNames(c.Tools(mustValidate(t, c, Config{"readOnly": false}))); !rw["execute"] {
		t.Fatalf("execute exposed when writable: %v", rw)
	}

	// Host extraction feeds the guard for both DSN forms: a strict guard
	// refuses loopback before any TDS handshake.
	strict := &netguard.Guard{}
	cfg := mustValidate(t, c, Config{})
	for _, dsn := range []string{"sqlserver://sa:pw@127.0.0.1:1433?database=app", "server=127.0.0.1,1433;user id=sa;password=pw;database=app", "sa:pw@127.0.0.1:1433?database=app"} {
		if _, err := c.Open(context.Background(), strict, cfg, []byte(dsn)); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Fatalf("%q: private host must be refused by the guard, got %v", dsn, err)
		}
	}
	if _, err := c.Open(context.Background(), strict, cfg, []byte("")); err == nil {
		t.Fatal("empty DSN must be refused")
	}
	// With private hosts allowed, no listener → a sanitized connection error
	// that never carries the DSN.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.Open(ctx, &netguard.Guard{AllowPrivate: true}, cfg, []byte("sqlserver://sa:pw@127.0.0.1:1?database=app")); err == nil || strings.Contains(err.Error(), "pw@") {
		t.Fatalf("expected a sanitized connection error, got %v", err)
	}
}

// A statement that opens like a read and writes anyway must be refused, and
// would be discarded even if it were not: the guard cannot rest on the
// first keyword alone.
func TestMSSQLRefusesWritesThatLookLikeReads(t *testing.T) {
	for _, q := range []string{
		"SELECT * INTO backup_users FROM users",
		"WITH c AS (SELECT id FROM users) DELETE FROM c",
		"WITH c AS (SELECT 1 AS n) INSERT INTO target SELECT n FROM c",
		"WITH c AS (SELECT id FROM users) UPDATE c SET id = 1",
		"select 1; drop table users",
		"SELECT * FROM users EXEC sp_who",
	} {
		if err := readOnlySQL(q); err == nil {
			t.Errorf("accepted a write: %s", q)
		}
	}
	for _, q := range []string{
		"SELECT id, email FROM users WHERE id = @p1",
		"WITH recent AS (SELECT * FROM orders WHERE created_at > @p1) SELECT count(*) FROM recent",
		"select top 10 * from information_schema.columns",
	} {
		if err := readOnlySQL(q); err != nil {
			t.Errorf("refused a read: %s (%v)", q, err)
		}
	}
}
