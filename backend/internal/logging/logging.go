// Package logging configures the process-wide slog logger: JSON in
// production, human-readable text elsewhere, level driven by LOG_LEVEL.
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// Setup installs the default slog logger and returns it.
func Setup(env, level, service, gitSHA string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if env == "production" {
		h = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	l := slog.New(h).With("service", service, "sha", gitSHA)
	slog.SetDefault(l)
	return l
}
