// browserd runs on dedicated browser worker nodes (never on the shared saas
// control-plane VPS). It manages isolated Chromium containers, an anti-SSRF
// egress proxy, encrypted profile hibernation and the live noVNC viewer.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Exorails/exorails/backend/internal/browserd"
	"github.com/Exorails/exorails/backend/internal/netguard"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	controlAddr := env("BROWSERD_CONTROL_ADDR", "127.0.0.1:8091")
	viewerAddr := env("BROWSERD_VIEWER_ADDR", "127.0.0.1:8092")
	proxyPort := env("BROWSERD_PROXY_PORT", "18080")
	controlSecret := os.Getenv("BROWSERD_CONTROL_SECRET")
	workDir := env("BROWSERD_WORK_DIR", "/tmp/exorails-browserd")
	idleMin := envInt("BROWSERD_IDLE_MINUTES", 15)
	maxSess := envInt("BROWSERD_MAX_SESSIONS", 32)
	secureCookie := env("BROWSERD_SECURE_COOKIE", "true") != "false"

	var pubKey ed25519.PublicKey
	if raw := os.Getenv("BROWSERD_JWT_PUBKEY"); raw != "" {
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(b) != ed25519.PublicKeySize {
			slog.Error("invalid BROWSERD_JWT_PUBKEY")
			os.Exit(1)
		}
		pubKey = ed25519.PublicKey(b)
	}

	var store browserd.ProfileStore
	if env("BROWSERD_STORAGE_MODE", "local") == "s3" {
		store = &browserd.S3Store{
			Endpoint:  os.Getenv("BROWSERD_S3_ENDPOINT"),
			Region:    env("BROWSERD_S3_REGION", "gra"),
			Bucket:    os.Getenv("BROWSERD_S3_BUCKET"),
			AccessKey: os.Getenv("BROWSERD_S3_ACCESS_KEY"),
			SecretKey: os.Getenv("BROWSERD_S3_SECRET_KEY"),
		}
	} else {
		store = &browserd.LocalStore{Dir: env("BROWSERD_LOCAL_STORE_DIR", workDir+"/store")}
	}

	rt := &browserd.DockerRuntime{
		Image:       env("BROWSERD_DOCKER_IMAGE", "exorails-browser:dev"),
		NetworkName: env("BROWSERD_DOCKER_NETWORK", "exorails-browser-net"),
	}
	bridgeIP, err := rt.BridgeIP(ctx)
	if err != nil {
		slog.Error("failed to initialize isolated browser docker network", "err", err)
		os.Exit(1)
	}

	proxy := browserd.NewEgressProxy(&netguard.Guard{})
	proxyAddr, err := proxy.Start(net.JoinHostPort(bridgeIP, proxyPort))
	if err != nil {
		slog.Error("failed to start egress proxy", "err", err)
		os.Exit(1)
	}
	slog.Info("browserd: egress proxy listening", "addr", proxyAddr)

	mgr := browserd.NewManager(rt, store, proxy, workDir)
	mgr.IdleTimeout = time.Duration(idleMin) * time.Minute
	mgr.MaxSessions = maxSess
	mgr.SetProxyURL("http://" + proxyAddr)

	ctrlSrv := &http.Server{
		Addr:              controlAddr,
		Handler:           browserd.NewControlServer(mgr, controlSecret),
		ReadHeaderTimeout: 15 * time.Second,
	}
	viewSrv := &http.Server{
		Addr:              viewerAddr,
		Handler:           browserd.NewViewerServer(mgr, pubKey, secureCookie),
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		slog.Info("browserd: control API listening", "addr", controlAddr)
		if err := ctrlSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("control server failed", "err", err)
		}
	}()
	go func() {
		slog.Info("browserd: viewer listening", "addr", viewerAddr)
		if err := viewSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("viewer server failed", "err", err)
		}
	}()

	// Background idle reaper
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				mgr.ReapIdle(ctx)
			case <-ctx.Done():
				return
			}
		}
	}()

	<-ctx.Done()
	slog.Info("browserd: shutting down, hibernating active sessions...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = viewSrv.Shutdown(shutCtx)
	_ = ctrlSrv.Shutdown(shutCtx)
	mgr.Shutdown(shutCtx)
	_ = proxy.Close(shutCtx)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}
