// Command server is the goserve HTTP server: it serves an SPA from a pluggable
// backend and exposes email-sending endpoints with per-client rate limiting.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/samber/do/v2"

	"goserve/internal/app"
	"goserve/internal/config"
	"goserve/internal/logger"
	"goserve/internal/sites"
)

func main() {
	if err := run(); err != nil {
		// Config may not have loaded yet: fall back to the default logger.
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	log := logger.New(cfg.Logger)
	log.Info("starting goserve",
		"spa_mode", cfg.SPA.Mode,
		"notify_channel", cfg.Notify.Channel,
		"addr", serverAddr(cfg),
	)

	injector := do.New()
	app.ProvideAll(injector, cfg)

	srv := do.MustInvoke[*http.Server](injector)
	registry := do.MustInvoke[*sites.Registry](injector)
	defer func() { _ = registry.Close() }()

	// Run the listener in the background, surfacing fatal errors on a channel.
	serverErr := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-serverErr:
		return fmt.Errorf("server: %w", err)
	case <-ctx.Done():
		log.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	log.Info("server stopped")
	return nil
}

func serverAddr(cfg config.Config) string {
	host := cfg.Server.Host
	if host == "" {
		host = "0.0.0.0"
	}
	return fmt.Sprintf("%s:%d", host, cfg.Server.Port)
}
