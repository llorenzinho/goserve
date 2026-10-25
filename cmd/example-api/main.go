// Command example-api runs the tiny internal service the gateway forwards to
// in development and integration tests (see internal/exampleapi).
//
// Environment:
//
//	EXAMPLE_API_ADDR  listen address (default ":9000")
//	EXAMPLE_API_TOKEN bearer token accepted by the protected endpoints
//	                  (empty = any non-empty bearer token is accepted)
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

	"goserve/internal/exampleapi"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	addr := os.Getenv("EXAMPLE_API_ADDR")
	if addr == "" {
		addr = ":9000"
	}
	token := os.Getenv("EXAMPLE_API_TOKEN")

	srv := &http.Server{
		Addr:              addr,
		Handler:           exampleapi.NewHandler(token),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Info("example-api listening", "addr", addr, "fixed_token", token != "")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("example-api", "error", err)
		os.Exit(1)
	}
}
