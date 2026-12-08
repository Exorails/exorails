// Package testutil provides the database, Redis and vault fixtures shared by
// integration tests. Tests skip when TEST_DATABASE_URL (or the local default)
// is not reachable.
package testutil

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/db"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

const defaultTestDB = "postgres://exorails@127.0.0.1:55432/exorails_test?sslmode=disable"

// DB returns a migrated, emptied test database.
func DB(t *testing.T) (*pgxpool.Pool, *store.Store) {
	t.Helper()
	return DBConns(t, 4)
}

// DBConns is DB over a pool of maxConns connections. A small pool turns a
// store function that acquires a second connection while it holds a
// transaction into a deadlock in the test instead of in production.
func DBConns(t *testing.T, maxConns int32) (*pgxpool.Pool, *store.Store) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		url = defaultTestDB
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, url, maxConns)
	if err != nil {
		t.Skipf("test database not reachable (%v)", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_, err = pool.Exec(ctx, `truncate users, orgs, environments, calls, stripe_events, enterprise_leads, changelog_entries, incidents, job_runs, announcements, feature_flags, oauth_clients, admin_audit_log, audit_log, agent_hosts, agent_host_tasks, agent_backups, browser_workers, org_webhooks, tool_approvals cascade`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool, store.New(pool)
}

// Redis returns a go-redis client bound to an in-process miniredis.
func Redis(t *testing.T) *redis.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { c.Close() })
	return c
}

// Vault returns a vault with a fixed key.
func Vault(t *testing.T) *vault.Vault {
	t.Helper()
	v, err := vault.New(bytes.Repeat([]byte{42}, 32), nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Config returns a development config suitable for tests.
func Config() *config.Config {
	return &config.Config{
		Env: "test", GitSHA: "test", LogLevel: "warn",
		PublicWebURL: "http://localhost:3000", PublicAppURL: "http://app.localhost:3000", PublicAPIURL: "http://localhost:4000", PublicMCPURL: "http://localhost:4100",
		VaultMasterKey:       bytes.Repeat([]byte{42}, 32),
		MailTransport:        "log",
		UpstreamTimeout:      30 * time.Second,
		UpstreamIdleTimeout:  time.Minute,
		MaxRequestBodyBytes:  1 << 20,
		MaxUpstreamRespBytes: 10 << 20,
		GatewayRatePerSecond: 1000,
		SSRFAllowPrivate:     true,
		StaffEmails:          []string{"staff@exorails.test"},
	}
}
