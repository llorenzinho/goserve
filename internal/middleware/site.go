package middleware

import (
	"context"
	"log/slog"
	"net/http"

	"goserve/internal/sites"
)

type ctxKeySite struct{}

// WithSite stores the resolved site in the context.
func WithSite(ctx context.Context, s *sites.Site) context.Context {
	return context.WithValue(ctx, ctxKeySite{}, s)
}

// SiteFrom returns the site stored in the context, if any.
func SiteFrom(ctx context.Context) (*sites.Site, bool) {
	s, ok := ctx.Value(ctxKeySite{}).(*sites.Site)
	return s, ok
}

// Site resolves the tenant site from the request Host and rejects unknown
// hosts with 404. In single-site fallback mode every host resolves.
func Site(registry *sites.Registry, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			site := registry.SiteFromRequest(r)
			if site == nil {
				logger.Warn("unknown site host", "host", r.Host)
				writeJSONError(w, http.StatusNotFound, "unknown site")
				return
			}
			next.ServeHTTP(w, r.WithContext(WithSite(r.Context(), site)))
		})
	}
}
