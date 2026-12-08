// Command relay terminates Exorails Connect agents and brokers tunnel
// streams for the gateway (mcp.exorails.net/connect/*).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/connect"
	"github.com/Exorails/exorails/backend/internal/db"
	"github.com/Exorails/exorails/backend/internal/logging"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

// relayStore adapts the store's relay queries to connect.Store (the store
// keeps its own row types; the fields are identical).
type relayStore struct{ *store.Store }

func (s relayStore) MachineByTokenHash(ctx context.Context, hash string) (*connect.Machine, error) {
	m, err := s.Store.MachineByTokenHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	out := connect.Machine(*m)
	return &out, nil
}

func (s relayStore) MachineRoutes(ctx context.Context, machineID string) ([]connect.Route, error) {
	rows, err := s.Store.MachineRoutes(ctx, machineID)
	if err != nil {
		return nil, err
	}
	out := make([]connect.Route, len(rows))
	for i, r := range rows {
		out[i] = connect.Route(r)
	}
	return out, nil
}

func (s relayStore) AllowedRoute(ctx context.Context, machineID, envID, target string) (*connect.Route, error) {
	r, err := s.Store.AllowedRoute(ctx, machineID, envID, target)
	if err != nil {
		return nil, err
	}
	out := connect.Route(*r)
	return &out, nil
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	log := logging.Setup(cfg.Env, cfg.LogLevel, "relay", cfg.GitSHA)
	if cfg.RelaySharedSecret == "" {
		log.Error("RELAY_SHARED_SECRET is required")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL, 8)
	if err != nil {
		log.Error("db", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	rdb, err := cache.Connect(ctx, cfg.RedisURL)
	if err != nil {
		log.Error("redis", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()

	st := store.New(pool)
	var wh *webhooks.Dispatcher
	if v, err := vault.New(cfg.VaultMasterKey, cfg.VaultMasterKeyPrevious, cfg.VaultKeyVersion); err == nil {
		wh = webhooks.New(st, v, &netguard.Guard{AllowPrivate: cfg.SSRFAllowPrivate}, cfg.PublicAppURL)
	}
	relay := connect.NewRelay(connect.RelayOptions{
		Store: relayStore{st}, Redis: rdb, Secret: cfg.RelaySharedSecret, ID: cfg.RelayID, Logger: log,
		OnDisconnected: func(orgID, machineID, machineName, reason string) {
			if wh == nil {
				return
			}
			wh.DispatchAsync(webhooks.Event{
				Type:     webhooks.EventConnectOffline,
				OrgID:    orgID,
				Title:    "Connect machine went offline: " + machineName,
				Summary:  "Exorails Connect agent on " + machineName + " disconnected (" + reason + ").",
				Severity: "warn",
				URL:      cfg.PublicAppURL + "/machines",
				Data:     map[string]any{"machineId": machineID, "machineName": machineName, "reason": reason},
			})
		},
	})
	srv := &http.Server{
		Addr:              cfg.RelayAddr,
		Handler:           relay.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No Read/WriteTimeout: agent connections are long-lived WebSockets.
	}
	go func() {
		log.Info("relay listening", "addr", cfg.RelayAddr, "relay", cfg.RelayID)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	log.Info("shutting down", "machines", relay.Online())
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	relay.Shutdown(sctx)
}
