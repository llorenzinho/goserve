package middleware

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"goserve/internal/limiter"
)

// RateLimit enforces a route's request budget. Every request is recorded
// against the limiter's keys (blocked attempts count toward usage); a denied
// request responds 429 with a Retry-After header and X-RateLimit-* headers.
// A store failure fails closed with 503.
func RateLimit(lim *limiter.Limiter, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		res, err := lim.Allow(r.Context(), r)
		if err != nil {
			logger.Error("rate limit store failure", "error", err, "client_id", lim.ClientID(r))
			AbortJSONError(c, http.StatusServiceUnavailable, "rate limiting unavailable")
			return
		}

		c.Header("X-RateLimit-Limit", strconv.Itoa(res.Limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(res.Remaining()))
		if res.RetryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(int(res.RetryAfter.Seconds()+0.5)))
		}

		if !res.Allowed {
			logger.Warn("rate limit exceeded",
				"client_id", lim.ClientID(r),
				"path", r.URL.Path,
				"count", res.Count,
				"limit", res.Limit,
				"retry_after", res.RetryAfter.String(),
			)
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error":       "rate limit exceeded",
				"retry_after": res.RetryAfter.String(),
			})
			return
		}
		c.Next()
	}
}
