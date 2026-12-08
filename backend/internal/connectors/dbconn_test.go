package connectors

import (
	"context"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
)

// MySQL and MongoDB need a live server for a full round-trip; they mirror the
// Postgres and Redis connectors, which are covered against real servers.
// Here we lock down parsing, the guard and the tool set.

func TestMySQLDSNAndGuard(t *testing.T) {
	if normalizeMySQLDSN("mysql://u:p@db.example.com:3306/shop?tls=true") != "u:p@tcp(db.example.com:3306)/shop?tls=true" {
		t.Fatal("mysql url → dsn")
	}
	if normalizeMySQLDSN("u:p@tcp(host:3306)/db") != "u:p@tcp(host:3306)/db" {
		t.Fatal("native dsn unchanged")
	}
	c, _ := Get("mysql")
	cfg, _ := c.Validate(Config{"readOnly": true})
	names := toolNames(c.Tools(cfg))
	if names["execute"] {
		t.Fatalf("read-only hides execute: %v", names)
	}
	if !toolNames(c.Tools(mustValidate(t, c, Config{"readOnly": false})))["execute"] {
		t.Fatal("execute exposed when writable")
	}
	// The guard refuses a private host in production mode.
	if _, err := c.Open(context.Background(), &netguard.Guard{}, cfg, []byte("root:pw@tcp(127.0.0.1:3306)/db")); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("private host must be refused: %v", err)
	}
}

func TestMongoHostsAndTools(t *testing.T) {
	hosts := mongoHosts("mongodb://u:p@a.example.com:27017,b.example.com:27017/app?replicaSet=rs0")
	if len(hosts) != 2 || hosts[0] != "a.example.com" || hosts[1] != "b.example.com" {
		t.Fatalf("mongo hosts: %v", hosts)
	}
	if h := mongoHosts("mongodb+srv://u:p@cluster.example.net/"); len(h) != 1 || h[0] != "cluster.example.net" {
		t.Fatalf("srv host: %v", h)
	}
	c, _ := Get("mongodb")
	ro := toolNames(c.Tools(mustValidate(t, c, Config{"readOnly": true})))
	if ro["insert_one"] || ro["delete_many"] {
		t.Fatalf("read-only hides writes: %v", ro)
	}
	rw := toolNames(c.Tools(mustValidate(t, c, Config{"readOnly": false})))
	if !rw["insert_one"] || !rw["update_many"] {
		t.Fatalf("writes exposed when writable: %v", rw)
	}
	// The guard refuses a private host.
	if _, err := c.Open(context.Background(), &netguard.Guard{}, mustValidate(t, c, Config{}), []byte("mongodb://127.0.0.1:27017/app")); err == nil {
		t.Fatal("private mongo host must be refused")
	}
}

func toolNames(tools []model.ToolSnapshot) map[string]bool {
	m := map[string]bool{}
	for _, t := range tools {
		m[t.Name] = true
	}
	return m
}

func mustValidate(t *testing.T, c Connector, cfg Config) Config {
	t.Helper()
	out, err := c.Validate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
