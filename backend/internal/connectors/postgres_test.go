package connectors

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

const defaultTestDB = "postgres://exorails@127.0.0.1:55432/exorails_test?sslmode=disable"

func TestPostgresConnector(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = defaultTestDB
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("test database not reachable (%v)", err)
	}
	defer admin.Close(ctx)
	_, _ = admin.Exec(ctx, `drop table if exists connector_fixture`)
	if _, err := admin.Exec(ctx, `create table connector_fixture (id serial primary key, name text not null, price numeric(8,2)); insert into connector_fixture (name, price) values ('widget', 9.99), ('gadget', 19.5)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `drop table if exists connector_fixture`) })

	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("postgres")
	cfg, err := c.Validate(Config{"readOnly": true, "maxRows": 1})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := c.Open(ctx, g, cfg, []byte(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if v, _ := sess.Facts()["serverVersion"].(string); v == "" {
		t.Fatal("server version fact expected")
	}
	call := func(tool, args string) *Result {
		t.Helper()
		r, err := sess.Call(ctx, tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return r
	}
	r := call("query", `{"sql":"select name, price from connector_fixture order by id"}`)
	if r.IsError || !strings.Contains(r.Text, "widget") || strings.Contains(r.Text, "gadget") || !strings.Contains(r.Text, "truncated") {
		t.Fatalf("query with row limit: %+v", r)
	}
	if r := call("query", `{"sql":"select name from connector_fixture where price > $1 order by id","params":[10],"limit":10}`); r.IsError || !strings.Contains(r.Text, "gadget") || strings.Contains(r.Text, "widget") {
		t.Fatalf("params: %+v", r)
	}
	if r := call("query", `{"sql":"insert into connector_fixture (name) values ('x')"}`); !r.IsError || !strings.Contains(strings.ToLower(r.Text), "read-only") {
		t.Fatalf("read-only must refuse writes: %+v", r)
	}
	if r := call("query", `{"sql":"select 1; select 2"}`); !r.IsError {
		t.Fatalf("multiple statements must be refused: %+v", r)
	}
	if r := call("schema", `{}`); r.IsError || !strings.Contains(r.Text, "connector_fixture") {
		t.Fatalf("schema list: %+v", r)
	}
	if r := call("schema", `{"table":"connector_fixture"}`); r.IsError || !strings.Contains(r.Text, "price") || !strings.Contains(r.Text, "connector_fixture_pkey") {
		t.Fatalf("schema table: %+v", r)
	}
	if r := call("explain", `{"sql":"select * from connector_fixture where id = 1"}`); r.IsError || !strings.Contains(r.Text, "connector_fixture") {
		t.Fatalf("explain: %+v", r)
	}
	if _, err := sess.Call(ctx, "execute", json.RawMessage(`{"sql":"delete from connector_fixture"}`)); err != nil {
		t.Fatal(err)
	} else if r, _ := sess.Call(ctx, "execute", json.RawMessage(`{"sql":"delete from connector_fixture"}`)); !r.IsError {
		t.Fatal("execute must be refused in read-only mode")
	}

	// Writes with read-only off.
	rw, _ := c.Validate(Config{"readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "execute", json.RawMessage(`{"sql":"update connector_fixture set price = price + 1 where name = $1","params":["widget"]}`)); r.IsError || !strings.Contains(r.Text, "1 row") {
		t.Fatalf("execute: %+v", r)
	}
	var price float64
	if err := admin.QueryRow(ctx, `select price from connector_fixture where name = 'widget'`).Scan(&price); err != nil || price < 10.9 {
		t.Fatalf("write not committed: %v %v", err, price)
	}

	// Bad credentials are reported without the connection string.
	if _, err := c.Open(ctx, g, cfg, []byte("postgres://nobody:wrong@127.0.0.1:55432/exorails_test?sslmode=disable")); err == nil || strings.Contains(err.Error(), "://") {
		t.Fatalf("expected a sanitized auth error, got %v", err)
	}
}
