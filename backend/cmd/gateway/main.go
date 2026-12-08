// Command gateway serves the MCP endpoints (mcp.exorails.net).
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

	"github.com/Exorails/exorails/backend/internal/browser"
	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/db"
	"github.com/Exorails/exorails/backend/internal/extract"
	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/logging"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

func main() {
	// A document read live (a Word file, a PDF) is parsed in a child
	// process started from this binary: it must answer as one before
	// anything else runs.
	extract.MaybeChild()
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	log := logging.Setup(cfg.Env, cfg.LogLevel, "gateway", cfg.GitSHA)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL, 16)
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
	// Live reads parse one Office file or PDF at a time, 10 MiB at most,
	// for 20 s, never in this process (it holds the vault key): in a child
	// that reads no secret (this process becomes undumpable) under a hard
	// 512 MiB memory limit. Text files, 2 MiB at most, are read here.
	exe, err := os.Executable()
	if err != nil {
		log.Warn("extract: executable not found; looked up at each read", "err", err)
		exe = ""
	}
	lim := extract.DefaultLimits()
	lim.MaxBytes = 10 << 20
	// A PDF the default reader cannot read is read again by PDFium (its
	// module compiled once, in a child, at start).
	runner := &extract.Runner{Exe: exe, Timeout: 20 * time.Second, Slots: 1, Limits: lim, PDFium: cfg.PDFiumCacheDir}
	extract.SetDefault(runner)
	go func() {
		if err := runner.WarmPDFium(ctx); err != nil {
			log.Warn("extract: PDFium warm-up", "err", err)
		}
	}()
	m := mailer.FromConfig(cfg)

	st := store.New(pool)
	gw := gateway.New(cfg, st, rdb, v, m)
	gw.SetBrowser(browser.New(cfg, st, rdb, v, func(c context.Context, envID string) { gateway.InvalidateEnv(c, rdb, envID) }))
	gw.Run(ctx)

	srv := &http.Server{
		Addr:              cfg.GatewayAddr,
		Handler:           gw.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: SSE responses stream for the duration of a call.
	}
	go func() {
		log.Info("gateway listening", "addr", cfg.GatewayAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	gw.Shutdown()
}
