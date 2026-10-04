package spa

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"

	"goserve/internal/config"
)

// newProxy builds a reverse proxy that serves the SPA from another FQDN. All
// requests (including asset paths) are forwarded, so caching and routing stay
// on the upstream host.
func newProxy(cfg config.ProxyConfig, logger *slog.Logger) (http.Handler, error) {
	target, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse spa.proxy.url: %w", err)
	}
	if target.Scheme == "" || target.Host == "" {
		return nil, fmt.Errorf("spa.proxy.url must be an absolute URL, got %q", cfg.URL)
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	if cfg.FlushInterval > 0 {
		proxy.FlushInterval = cfg.FlushInterval
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Error("spa proxy error", "target", target.String(), "path", r.URL.Path, "error", err)
		http.Error(w, "spa backend unreachable", http.StatusBadGateway)
	}
	return proxy, nil
}
