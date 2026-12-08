package connectors

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeClickHouse answers the HTTP interface with JSONCompact results and
// records the query parameters of the last request.
func fakeClickHouse(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if !ok || user != "default" || pw != "s3cret" {
			w.WriteHeader(401)
			w.Write([]byte("Code: 516. DB::Exception: default: Authentication failed: password is incorrect. (AUTHENTICATION_FAILED)"))
			return
		}
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.URL.RawQuery+" | "+string(body))
		sql := strings.TrimSpace(string(body))
		switch {
		case strings.HasPrefix(sql, "SELECT version()"), sql == "SELECT 1":
			w.Write([]byte(`{"meta":[{"name":"version()","type":"String"}],"data":[["24.8.1"]],"rows":1}`))
		case strings.HasPrefix(sql, "SELECT name, engine"):
			w.Write([]byte(`{"meta":[{"name":"name"},{"name":"engine"},{"name":"total_rows"}],"data":[["events","MergeTree",1234]],"rows":1}`))
		case strings.HasPrefix(sql, "EXPLAIN"):
			w.Write([]byte(`{"meta":[{"name":"explain"}],"data":[["Expression ((Projection + Before ORDER BY))"],["  ReadFromMergeTree (default.events)"]],"rows":2}`))
		case strings.HasPrefix(sql, "INSERT"):
			if r.URL.Query().Get("readonly") == "1" {
				w.WriteHeader(400)
				w.Write([]byte("Code: 164. DB::Exception: default: Cannot execute query in readonly mode. (READONLY)"))
				return
			}
			w.Write([]byte(""))
		default:
			w.Write([]byte(`{"meta":[{"name":"id"},{"name":"name"}],"data":[[1,"widget"],[2,"gadget"]],"rows":2}`))
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &seen
}

func TestClickHouseConnector(t *testing.T) {
	srv, seen := fakeClickHouse(t)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("clickhouse")
	ctx := context.Background()
	dsn := strings.Replace(srv.URL, "http://", "http://default:s3cret@", 1)

	cfg, err := c.Validate(Config{"readOnly": true, "maxRows": 1})
	if err != nil {
		t.Fatal(err)
	}
	if names := toolNames(c.Tools(cfg)); names["execute"] {
		t.Fatalf("read-only hides execute: %v", names)
	}
	sess, err := c.Open(ctx, g, cfg, []byte(dsn))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sess.Close()
	call := func(tool, args string) *Result {
		t.Helper()
		r, err := sess.Call(ctx, tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return r
	}
	r := call("query", `{"sql":"SELECT id, name FROM products"}`)
	if r.IsError || !strings.Contains(r.Text, "| widget |") || !strings.Contains(r.Text, "truncated") {
		t.Fatalf("query → table with row cap: %+v", r)
	}
	last := (*seen)[len(*seen)-1]
	if !strings.Contains(last, "readonly=1") || !strings.Contains(last, "default_format=JSONCompact") || !strings.Contains(last, "max_result_rows=1") {
		t.Fatalf("read-only query must send readonly=1 and JSONCompact: %s", last)
	}
	if r := call("execute", `{"sql":"INSERT INTO products VALUES (3, 'x')"}`); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("execute refused in read-only: %+v", r)
	}
	if r := call("schema", `{}`); r.IsError || !strings.Contains(r.Text, "events") || !strings.Contains(r.Text, "MergeTree") {
		t.Fatalf("schema: %+v", r)
	}
	if r := call("explain", `{"sql":"SELECT * FROM events"}`); r.IsError || !strings.Contains(r.Text, "ReadFromMergeTree") {
		t.Fatalf("explain: %+v", r)
	}
	if _, err := sess.Call(ctx, "nope", nil); err != ErrUnknownTool {
		t.Fatalf("unknown tool: %v", err)
	}

	// Writable: execute goes through without readonly=1.
	rw, _ := c.Validate(Config{"readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "execute", json.RawMessage(`{"sql":"INSERT INTO products VALUES (3, 'x')"}`)); r.IsError || r.Text != "OK" {
		t.Fatalf("execute: %+v", r)
	}
	if last := (*seen)[len(*seen)-1]; strings.Contains(last, "readonly=1") {
		t.Fatalf("execute must not send readonly=1: %s", last)
	}

	// Bad password → sanitized auth error, no URL.
	if _, err := c.Open(ctx, g, cfg, []byte(strings.Replace(srv.URL, "http://", "http://default:wrong@", 1))); err == nil || err.Error() != "authentication failed" {
		t.Fatalf("expected 'authentication failed', got %v", err)
	}
	// Strict guard refuses loopback.
	if _, err := c.Open(ctx, &netguard.Guard{}, cfg, []byte(dsn)); err == nil {
		t.Fatal("loopback must be refused by the guard")
	}
}
