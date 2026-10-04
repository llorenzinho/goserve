// Package app is the composition root: it registers every dependency into a
// samber/do/v2 injector. main.go only loads config, creates the injector and
// orchestrates lifecycle; it knows nothing about concrete implementations.
package app

import (
	"log/slog"
	"net/http"

	"github.com/samber/do/v2"

	"goserve/internal/api"
	"goserve/internal/config"
	"goserve/internal/email"
	"goserve/internal/limiter"
	"goserve/internal/logger"
	"goserve/internal/middleware"
	"goserve/internal/ratelimit"
	"goserve/internal/server"
	"goserve/internal/spa"
)

// ProvideAll registers every service of the application into the injector.
func ProvideAll(i *do.RootScope, cfg config.Config) {
	// Config is a pre-created value.
	do.ProvideValue(i, cfg)

	// Structured logger.
	do.Provide(i, func(i do.Injector) (*slog.Logger, error) {
		c := do.MustInvoke[config.Config](i)
		return logger.New(c.Logger), nil
	})

	// Email sender adapter, chosen by email.adapter.
	do.Provide(i, func(i do.Injector) (email.Sender, error) {
		c := do.MustInvoke[config.Config](i)
		l := do.MustInvoke[*slog.Logger](i)
		return email.NewSender(c.Email, l)
	})

	// Rate limit / usage store.
	do.Provide(i, func(i do.Injector) (ratelimit.Store, error) {
		c := do.MustInvoke[config.Config](i)
		return ratelimit.NewMemoryStore(c.Usage)
	})

	// Strategy-aware rate-limit enforcer (identity resolution + policy).
	do.Provide(i, func(i do.Injector) (*limiter.Limiter, error) {
		c := do.MustInvoke[config.Config](i)
		store := do.MustInvoke[ratelimit.Store](i)
		return limiter.New(store, c.Usage), nil
	})

	// API handlers.
	do.Provide(i, func(i do.Injector) (*api.Handlers, error) {
		return api.NewHandlers(
			do.MustInvoke[email.Sender](i),
			do.MustInvoke[*limiter.Limiter](i),
			do.MustInvoke[*slog.Logger](i),
		), nil
	})

	// HTTP router, wiring middleware and the SPA handler.
	do.Provide(i, func(i do.Injector) (*http.ServeMux, error) {
		c := do.MustInvoke[config.Config](i)
		l := do.MustInvoke[*slog.Logger](i)
		h := do.MustInvoke[*api.Handlers](i)
		lm := do.MustInvoke[*limiter.Limiter](i)

		clientID := middleware.ClientID(c.Usage, l)
		base := []func(http.Handler) http.Handler{
			middleware.RequestID,
			middleware.AccessLog(l),
			middleware.Recover(l),
		}

		mux := http.NewServeMux()
		mux.HandleFunc("GET /healthz", h.Health)
		mux.Handle("POST /api/v1/email", middleware.Chain(
			http.HandlerFunc(h.SendEmail),
			append(base, clientID, middleware.RateLimit(lm, l))...,
		))
		mux.Handle("GET /api/v1/usage", middleware.Chain(
			http.HandlerFunc(h.Usage),
			append(base, clientID)...,
		))

		spaHandler, err := spa.Build(c.SPA, l)
		if err != nil {
			return nil, err
		}
		mux.Handle("/", middleware.Chain(spaHandler, base...))
		return mux, nil
	})

	// HTTP server.
	do.Provide(i, func(i do.Injector) (*http.Server, error) {
		c := do.MustInvoke[config.Config](i)
		mux := do.MustInvoke[*http.ServeMux](i)
		return server.NewHTTPServer(c.Server, mux), nil
	})
}
