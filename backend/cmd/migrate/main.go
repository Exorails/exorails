// Command migrate applies pending database migrations and exits. It is the
// one-shot container run by deploy.sh before rolling out a release.
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/db"
	"github.com/Exorails/exorails/backend/internal/logging"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	logging.Setup(cfg.Env, cfg.LogLevel, "migrate", cfg.GitSHA)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		slog.Error("db", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		slog.Error("migrate", "err", err)
		os.Exit(1)
	}
	v, _ := db.Version(ctx, pool)
	slog.Info("migrations applied", "version", v)
}
