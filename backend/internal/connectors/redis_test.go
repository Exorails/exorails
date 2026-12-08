package connectors

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

func TestRedisConnector(t *testing.T) {
	mr := miniredis.RunT(t)
	mr.Set("greeting", "hello")
	mr.HSet("user:1", "name", "Mara", "role", "owner")
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("redis")
	ctx := context.Background()

	cfg, err := c.Validate(Config{"readOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tl := range c.Tools(cfg) {
		names = append(names, tl.Name)
	}
	if strings.Contains(strings.Join(names, ","), "set") {
		t.Fatalf("read-only tools must hide set/del: %v", names)
	}
	sess, err := c.Open(ctx, g, cfg, []byte("redis://"+mr.Addr()))
	if err != nil {
		t.Fatal(err)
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
	if r := call("get", `{"key":"greeting"}`); r.IsError || !strings.Contains(r.Text, `"hello"`) {
		t.Fatalf("get: %+v", r)
	}
	if r := call("get", `{"key":"user:1"}`); r.IsError || !strings.Contains(r.Text, "Mara") || !strings.Contains(r.Text, `"hash"`) {
		t.Fatalf("hash get: %+v", r)
	}
	if r := call("scan", `{"match":"user:*"}`); r.IsError || !strings.Contains(r.Text, "user:1") {
		t.Fatalf("scan: %+v", r)
	}
	if r := call("command", `{"args":["HGET","user:1","role"]}`); r.IsError || !strings.Contains(r.Text, "owner") {
		t.Fatalf("command: %+v", r)
	}
	if r := call("command", `{"args":["SET","x","1"]}`); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("write command must be refused on read-only: %+v", r)
	}
	if r := call("command", `{"args":["FLUSHALL"]}`); !r.IsError {
		t.Fatalf("FLUSHALL must never be allowed: %+v", r)
	}
	if r := call("command", `{"args":["KEYS","*"]}`); !r.IsError {
		t.Fatalf("KEYS must be refused: %+v", r)
	}
	if _, err := sess.Call(ctx, "nope", nil); err != ErrUnknownTool {
		t.Fatalf("unknown tool: %v", err)
	}

	// Writes when read-only is off.
	rw, _ := c.Validate(Config{"readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte(mr.Addr()))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "set", json.RawMessage(`{"key":"x","value":"42","ttlSeconds":60}`)); r.IsError {
		t.Fatalf("set: %+v", r)
	}
	if v, _ := mr.Get("x"); v != "42" {
		t.Fatalf("value not written: %q", v)
	}
	if r, _ := sess2.Call(ctx, "del", json.RawMessage(`{"keys":["x"]}`)); r.IsError || !strings.Contains(r.Text, "1 key") {
		t.Fatalf("del: %+v", r)
	}

	// Private hosts are refused when the guard says so.
	strict := &netguard.Guard{}
	if _, err := c.Open(ctx, strict, cfg, []byte("redis://"+mr.Addr())); err == nil {
		t.Fatal("loopback must be refused by the guard")
	}
}
