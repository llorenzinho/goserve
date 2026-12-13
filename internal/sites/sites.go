// Package sites builds the per-host tenant registry of a multi-site goserve
// deployment. Each configured hostname gets its own gin engine serving its
// gateway routes, with its SPA as the fallback for every other path; requests
// are routed to a site by the Host header and unknown hosts are rejected.
//
// When no sites are configured the registry falls back to the legacy
// single-site configuration (top-level spa/gateway/usage), which matches any
// host.
package sites

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"goserve/internal/config"
	"goserve/internal/gateway"
	"goserve/internal/middleware"
	"goserve/internal/spa"
)

// Site is the runtime bundle of one tenant.
type Site struct {
	// Host is the normalized hostname this site serves ("" for the fallback).
	Host string
	// Handler serves the site: gateway routes first, the SPA otherwise.
	Handler http.Handler
	// Gateway holds the site's forwarding routes.
	Gateway *gateway.Gateway
}

// Registry resolves requests to sites by hostname.
type Registry struct {
	sites    map[string]*Site
	fallback *Site
	gateways []*gateway.Gateway
}

// Build constructs a site for every configured hostname, or a single fallback
// site from the legacy configuration when sites is empty.
func Build(cfg config.Config, logger *slog.Logger) (*Registry, error) {
	r := &Registry{sites: make(map[string]*Site, len(cfg.Sites))}

	if len(cfg.Sites) == 0 {
		site, err := buildSite("", cfg.SPA, cfg.Gateway, cfg.Usage, config.SiteSecurityConfig{}, logger, r)
		if err != nil {
			_ = r.Close()
			return nil, fmt.Errorf("build site: %w", err)
		}
		r.fallback = site
		return r, nil
	}

	for _, sc := range cfg.Sites {
		host := NormalizeHost(sc.Host)
		site, err := buildSite(host, sc.SPA, sc.Gateway, effectiveUsage(cfg.Usage, sc.Usage), sc.Security, logger, r)
		if err != nil {
			_ = r.Close()
			return nil, fmt.Errorf("build site %q: %w", host, err)
		}
		r.sites[host] = site
	}
	return r, nil
}

func buildSite(host string, spaCfg config.SPAConfig, gwCfg config.GatewayConfig, usage config.UsageConfig, sec config.SiteSecurityConfig, logger *slog.Logger, r *Registry) (*Site, error) {
	spaHandler, err := spa.Build(spaCfg, logger)
	if err != nil {
		return nil, err
	}
	gw, err := gateway.Build(gwCfg, usage, logger)
	if err != nil {
		return nil, err
	}
	r.gateways = append(r.gateways, gw)

	engine, err := newSiteEngine(gw, spaHandler, usage, sec)
	if err != nil {
		return nil, err
	}
	return &Site{Host: host, Handler: engine, Gateway: gw}, nil
}

// newSiteEngine builds the gin engine of one site. Gateway routes are real
// gin routes (a known path with a disallowed method answers 405); every other
// path falls through to the SPA. Paths are matched exactly as they are
// forwarded: no trailing-slash redirects and no slash cleaning, so the route
// that matched is always the route that forwards.
func newSiteEngine(gw *gateway.Gateway, spaHandler http.Handler, usage config.UsageConfig, sec config.SiteSecurityConfig) (*gin.Engine, error) {
	engine := gin.New()
	engine.HandleMethodNotAllowed = true
	engine.RedirectTrailingSlash = false
	engine.RedirectFixedPath = false
	if err := engine.SetTrustedProxies(usage.TrustedProxies); err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}
	if mw := middleware.SiteSecurity(sec); mw != nil {
		engine.Use(mw)
	}
	gw.Register(engine)
	engine.NoMethod(func(c *gin.Context) {
		middleware.AbortJSONError(c, http.StatusMethodNotAllowed, "method not allowed")
	})
	engine.NoRoute(gin.WrapH(spaHandler))
	return engine, nil
}

// Dispatch is the terminal gin handler of the root engine: it resolves the
// site from the Host header and hands the request to the site's engine.
// Unknown hosts are answered 404.
func (r *Registry) Dispatch(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		site := r.SiteFromRequest(c.Request)
		if site == nil {
			logger.Warn("unknown site host", "host", c.Request.Host)
			middleware.AbortJSONError(c, http.StatusNotFound, "unknown site")
			return
		}
		site.Handler.ServeHTTP(c.Writer, c.Request)
		c.Abort()
	}
}

// Routes returns the number of gateway routes across every site.
func (r *Registry) Routes() int {
	n := 0
	for _, gw := range r.gateways {
		n += gw.Len()
	}
	return n
}

// effectiveUsage layers a site's usage overrides over the global usage
// configuration (identity, secrets and trusted proxies stay global).
func effectiveUsage(global config.UsageConfig, site config.SiteUsageConfig) config.UsageConfig {
	if site.MaxRequestsPerWindow > 0 {
		global.MaxRequestsPerWindow = site.MaxRequestsPerWindow
	}
	if site.Window > 0 {
		global.Window = site.Window
	}
	if site.ClientIPSource != "" {
		global.ClientIPSource = site.ClientIPSource
	}
	return global
}

// NormalizeHost lowercases a hostname, strips a trailing dot and removes the
// port (keeping IPv6 literals intact).
func NormalizeHost(host string) string {
	host = strings.TrimSpace(host)
	// Strip the port: only when the last colon comes after the closing bracket
	// (or when there is no bracket at all).
	if i := strings.LastIndex(host, ":"); i > strings.LastIndex(host, "]") {
		host = host[:i]
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// HostFrom returns the normalized Host header of the request (no port).
func HostFrom(r *http.Request) string {
	return NormalizeHost(r.Host)
}

// Resolve returns the site for a host, or nil when unknown and there is no
// single-site fallback.
func (r *Registry) Resolve(host string) *Site {
	if r.fallback != nil {
		return r.fallback
	}
	return r.sites[NormalizeHost(host)]
}

// SiteFromRequest resolves the site for a request.
func (r *Registry) SiteFromRequest(req *http.Request) *Site {
	return r.Resolve(HostFrom(req))
}

// Close releases per-site background resources (rate-limit store janitors).
func (r *Registry) Close() error {
	var errs []error
	for _, gw := range r.gateways {
		if err := gw.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
