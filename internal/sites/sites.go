// Package sites builds the per-host tenant registry of a multi-site goserve
// deployment. Each configured hostname gets its own SPA handler, email sender
// and rate limiter; requests are routed to a site by the Host header and
// unknown hosts are rejected by the caller.
//
// When no sites are configured the registry falls back to the legacy
// single-site configuration (top-level spa/email/usage), which matches any
// host.
package sites

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"goserve/internal/config"
	"goserve/internal/limiter"
	"goserve/internal/notify"
	"goserve/internal/ratelimit"
	"goserve/internal/spa"
)

// Site is the runtime bundle of one tenant.
type Site struct {
	// Host is the normalized hostname this site serves ("" for the fallback).
	Host string
	// Handler serves the site's SPA.
	Handler http.Handler
	// Sender delivers the site's notifications.
	Sender notify.Sender
	// Limiter enforces the site's rate-limit budget.
	Limiter *limiter.Limiter
}

// Registry resolves requests to sites by hostname.
type Registry struct {
	sites    map[string]*Site
	fallback *Site
	stores   []*ratelimit.MemoryStore
}

// Build constructs a site for every configured hostname, or a single fallback
// site from the legacy configuration when sites is empty.
func Build(cfg config.Config, logger *slog.Logger) (*Registry, error) {
	r := &Registry{sites: make(map[string]*Site, len(cfg.Sites))}

	if len(cfg.Sites) == 0 {
		site, err := buildSite("", cfg.SPA, cfg.Notify, cfg.Usage, logger, r)
		if err != nil {
			return nil, fmt.Errorf("build site: %w", err)
		}
		r.fallback = site
		return r, nil
	}

	for _, sc := range cfg.Sites {
		host := NormalizeHost(sc.Host)
		site, err := buildSite(host, sc.SPA, sc.Notify, effectiveUsage(cfg.Usage, sc.Usage), logger, r)
		if err != nil {
			_ = r.Close()
			return nil, fmt.Errorf("build site %q: %w", host, err)
		}
		r.sites[host] = site
	}
	return r, nil
}

func buildSite(host string, spaCfg config.SPAConfig, notifyCfg config.NotifyConfig, usage config.UsageConfig, logger *slog.Logger, r *Registry) (*Site, error) {
	handler, err := spa.Build(spaCfg, logger)
	if err != nil {
		return nil, err
	}
	sender, err := notify.New(notifyCfg, logger)
	if err != nil {
		return nil, err
	}
	store, err := ratelimit.NewMemoryStore(usage)
	if err != nil {
		return nil, err
	}
	r.stores = append(r.stores, store)
	return &Site{
		Host:    host,
		Handler: handler,
		Sender:  sender,
		Limiter: limiter.New(store, usage),
	}, nil
}

// effectiveUsage layers a site's usage overrides over the global usage
// configuration (identity, secrets and trusted proxies stay global).
func effectiveUsage(global config.UsageConfig, site config.SiteUsageConfig) config.UsageConfig {
	if site.MaxSendsPerWindow > 0 {
		global.MaxSendsPerWindow = site.MaxSendsPerWindow
	}
	if site.MaxRecipientsPerRequest > 0 {
		global.MaxRecipientsPerRequest = site.MaxRecipientsPerRequest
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

// ServeHTTP delegates to the resolved site's SPA handler.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if site := r.SiteFromRequest(req); site != nil {
		site.Handler.ServeHTTP(w, req)
		return
	}
	http.NotFound(w, req)
}

// Close releases per-site background resources (rate-limit store janitors).
func (r *Registry) Close() error {
	var errs []error
	for _, s := range r.stores {
		if err := s.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
