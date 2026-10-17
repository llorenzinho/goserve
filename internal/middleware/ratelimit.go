package middleware

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
)

// RateLimit enforces the resolved site's notification send limit. Every
// request is recorded against the site's keys (blocked attempts count toward
// usage); a denied request responds 429 with a Retry-After header and
// X-RateLimit-* headers. Requires the Site middleware to have resolved a site.
func RateLimit(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			site, ok := SiteFrom(r.Context())
			if !ok || site == nil {
				logger.Error("rate limit: site not resolved")
				http.Error(w, "rate limiting unavailable", http.StatusServiceUnavailable)
				return
			}
			res, err := site.Limiter.Allow(r.Context(), r)
			if err != nil {
				logger.Error("rate limit store failure", "error", err, "client_id", site.Limiter.ClientID(r))
				http.Error(w, "rate limiting unavailable", http.StatusServiceUnavailable)
				return
			}

			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(res.Limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(res.Remaining()))
			if res.RetryAfter > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(res.RetryAfter.Seconds()+0.5)))
			}

			if !res.Allowed {
				logger.Warn("notification rate limit exceeded",
					"client_id", site.Limiter.ClientID(r),
					"count", res.Count,
					"limit", res.Limit,
					"retry_after", res.RetryAfter.String(),
				)
				writeRateLimitError(w, http.StatusTooManyRequests, "notification send limit exceeded", res.RetryAfter)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimitError(w http.ResponseWriter, status int, msg string, retryAfter interface{ String() string }) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":       msg,
		"retry_after": retryAfter.String(),
	})
}
