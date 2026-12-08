// Command worker runs scheduled and triggered background jobs.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/db"
	"github.com/Exorails/exorails/backend/internal/logging"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
	"github.com/Exorails/exorails/backend/internal/worker"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	log := logging.Setup(cfg.Env, cfg.LogLevel, "worker", cfg.GitSHA)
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
	v, err := vault.New(cfg.VaultMasterKey, cfg.VaultMasterKeyPrevious, cfg.VaultKeyVersion)
	if err != nil {
		log.Error("vault", "err", err)
		os.Exit(1)
	}
	m := mailer.FromConfig(cfg)
	st := store.New(pool)
	svc := service.New(cfg, st, rdb, v, m)
	w := worker.New(cfg, st, rdb, svc)
	w.HeartbeatFile = worker.DefaultHeartbeatFile
	log.Info("worker started", "cron", cfg.EnableCron, "jobs", w.String())
	w.Run(ctx)
	log.Info("worker stopped")
}
