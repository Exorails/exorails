// Command api serves the REST API (api.exorails.net).
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/db"
	"github.com/Exorails/exorails/backend/internal/httpapi"
	"github.com/Exorails/exorails/backend/internal/logging"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	log := logging.Setup(cfg.Env, cfg.LogLevel, "api", cfg.GitSHA)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL, 24)
	if err != nil {
		log.Error("db", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		log.Error("migrate", "err", err)
		os.Exit(1)
	}
	rdb, err := cache.Connect(ctx, cfg.RedisURL)
	if err != nil {
		log.Error("redis", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()
	v, err := vault.New(cfg.VaultMasterKey, cfg.VaultMasterKeyPrevious, cfg.VaultKeyVersion)
	if err != nil {
		log.Error("vault", "err", err)
		os.Exit(1)
	}
	m := mailer.FromConfig(cfg)
	st := store.New(pool)
	svc := service.New(cfg, st, rdb, v, m)
	if err := svc.SyncOAuthApps(ctx); err != nil {
		log.Warn("oauth apps", "err", err)
	}
	if err := st.EnsureCallPartitions(ctx, 3); err != nil {
		log.Warn("partitions", "err", err)
	}

	app := httpapi.New(cfg, st, rdb, svc)
	go func() {
		log.Info("api listening", "addr", cfg.APIAddr)
		if err := app.Listen(cfg.APIAddr); err != nil {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = app.ShutdownWithContext(sctx)
}
