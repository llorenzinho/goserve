// Package logger builds the application's structured logger on top of log/slog.
package logger

import (
	"io"
	"log/slog"
	"os"
	"strings"

	"goserve/internal/config"
)

// New returns a *slog.Logger writing JSON to stdout at the configured level.
// When logger.format is "text" (useful for local terminals) a text handler is
// used instead.
func New(cfg config.LoggerConfig) *slog.Logger {
	lvl, err := parseLevel(cfg.Level)
	if err != nil {
		// Fail open: never crash on a bad level; default to info.
		lvl = slog.LevelInfo
	}
	return NewWithWriter(os.Stdout, cfg.Format, lvl)
}

// NewWithWriter is a testable variant that writes to an arbitrary io.Writer.
func NewWithWriter(w io.Writer, format string, level slog.Level) *slog.Logger {
	var handler slog.Handler
	if strings.EqualFold(format, "text") {
		handler = slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})
	} else {
		handler = slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})
	}
	return slog.New(handler)
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, nil
	}
}
