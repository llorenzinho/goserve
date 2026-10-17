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
	"goserve/internal/logger"
	"goserve/internal/middleware"
	"goserve/internal/server"
	"goserve/internal/sites"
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

	// Tenant sites registry: per-host SPA handler, email sender and limiter
	// (single-site fallback when sites is empty).
	do.Provide(i, func(i do.Injector) (*sites.Registry, error) {
		c := do.MustInvoke[config.Config](i)
		l := do.MustInvoke[*slog.Logger](i)
		return sites.Build(c, l)
	})

	// API handlers (resolve the site per request).
	do.Provide(i, func(i do.Injector) (*api.Handlers, error) {
		return api.NewHandlers(do.MustInvoke[*slog.Logger](i)), nil
	})

	// HTTP router, wiring middleware and the SPA handler.
	do.Provide(i, func(i do.Injector) (*http.ServeMux, error) {
		c := do.MustInvoke[config.Config](i)
		l := do.MustInvoke[*slog.Logger](i)
		h := do.MustInvoke[*api.Handlers](i)
		reg := do.MustInvoke[*sites.Registry](i)

		site := middleware.Site(reg, l)
		clientID := middleware.ClientID(c.Usage, l)
		base := []func(http.Handler) http.Handler{
			middleware.RequestID,
			middleware.AccessLog(l),
			middleware.Recover(l),
		}

		mux := http.NewServeMux()
		mux.HandleFunc("GET /healthz", h.Health)
		mux.Handle("POST /api/v1/notify", middleware.Chain(
			http.HandlerFunc(h.SendNotify),
			append(base, site, clientID, middleware.RateLimit(l))...,
		))
		mux.Handle("GET /api/v1/usage", middleware.Chain(
			http.HandlerFunc(h.Usage),
			append(base, site, clientID)...,
		))

		mux.Handle("/", middleware.Chain(
			http.HandlerFunc(reg.ServeHTTP),
			append(base, site)...,
		))
		return mux, nil
	})

	// HTTP server.
	do.Provide(i, func(i do.Injector) (*http.Server, error) {
		c := do.MustInvoke[config.Config](i)
		mux := do.MustInvoke[*http.ServeMux](i)
		return server.NewHTTPServer(c.Server, mux), nil
	})
}
