// Package app is the composition root: it registers every dependency into a
// samber/do/v2 injector. main.go only loads config, creates the injector and
// orchestrates lifecycle; it knows nothing about concrete implementations.
package app

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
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
	// Release mode keeps gin's own plain-text debug output out of the
	// structured logs; it must be set before any engine is built.
	gin.SetMode(gin.ReleaseMode)

	// Config is a pre-created value.
	do.ProvideValue(i, cfg)

	// Structured logger.
	do.Provide(i, func(i do.Injector) (*slog.Logger, error) {
		c := do.MustInvoke[config.Config](i)
		return logger.New(c.Logger), nil
	})

	// Tenant sites registry: per-host gateway routes and SPA handler
	// (single-site fallback when sites is empty).
	do.Provide(i, func(i do.Injector) (*sites.Registry, error) {
		c := do.MustInvoke[config.Config](i)
		l := do.MustInvoke[*slog.Logger](i)
		return sites.Build(c, l)
	})

	// API handlers answered by the gateway itself.
	do.Provide(i, func(i do.Injector) (*api.Handlers, error) {
		return api.NewHandlers(do.MustInvoke[*slog.Logger](i)), nil
	})

	// Root gin engine: global middleware, the health probe, and the per-host
	// dispatch to each site's engine (gateway routes, then the SPA).
	do.Provide(i, func(i do.Injector) (*gin.Engine, error) {
		c := do.MustInvoke[config.Config](i)
		l := do.MustInvoke[*slog.Logger](i)
		h := do.MustInvoke[*api.Handlers](i)
		reg := do.MustInvoke[*sites.Registry](i)

		engine := gin.New()
		engine.RedirectTrailingSlash = false
		engine.RedirectFixedPath = false
		if err := engine.SetTrustedProxies(c.Usage.TrustedProxies); err != nil {
			return nil, err
		}
		engine.Use(
			middleware.RequestID(),
			middleware.AccessLog(l),
			middleware.Recover(l),
			middleware.Security(c.Security),
			middleware.PathGuard(),
		)
		engine.GET(config.HealthPath, h.Health)
		engine.NoRoute(reg.Dispatch(l))
		return engine, nil
	})

	// HTTP server.
	do.Provide(i, func(i do.Injector) (*http.Server, error) {
		c := do.MustInvoke[config.Config](i)
		engine := do.MustInvoke[*gin.Engine](i)
		return server.NewHTTPServer(c.Server, engine), nil
	})
}
