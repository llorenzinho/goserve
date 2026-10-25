// Package middleware provides the cross-cutting gin middleware of the
// gateway: request IDs, JSON access logging, panic recovery, security
// headers, CORS, path hardening, body limits, bearer-token presence checks,
// client identification via cookies and per-client rate limiting.
package middleware

import (
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
)

// RequestIDHeader carries the request ID in both directions (and upstream).
const RequestIDHeader = "X-Request-ID"

// inboundRequestID bounds what a client may supply as its request ID, so an
// arbitrary header value never reaches logs or upstream services verbatim.
var inboundRequestID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// assignRequestID is built once: requestid.New records the header name in a
// package-level variable, so building it per engine would race with requests
// already being served.
var assignRequestID = requestid.New(requestid.WithCustomHeaderStrKey(RequestIDHeader))

// RequestID ensures every request carries an ID, echoing a well-formed inbound
// X-Request-ID or generating a UUID, and propagates it into the response and
// the request headers (so forwarded requests carry it upstream).
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		if id := c.GetHeader(RequestIDHeader); id != "" && !inboundRequestID.MatchString(id) {
			c.Request.Header.Del(RequestIDHeader)
		}
		assignRequestID(c)
	}
}

// RequestIDFrom returns the request ID of the request, if any.
func RequestIDFrom(c *gin.Context) (string, bool) {
	id := requestid.Get(c)
	return id, id != ""
}

// AccessLog emits one structured JSON log line per request. The query string
// is never logged: it may carry tokens.
func AccessLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		c.Next()

		attrs := []any{
			"method", c.Request.Method,
			"path", path,
			"status", c.Writer.Status(),
			"bytes", max(c.Writer.Size(), 0),
			"duration_ms", float64(time.Since(start).Microseconds()) / 1000.0,
			"remote_addr", c.Request.RemoteAddr,
			"user_agent", c.Request.UserAgent(),
		}
		if id, ok := RequestIDFrom(c); ok {
			attrs = append(attrs, "request_id", id)
		}
		logger.Info("http_request", attrs...)
	}
}

// Recover catches panics, logs the stack trace and responds with 500 instead
// of killing the process. Aborted connections (broken pipe, aborted proxy
// copies) are handled by gin without a stack trace.
func Recover(logger *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, rec any) {
		attrs := []any{"panic", rec, "stack", string(debug.Stack())}
		if id, ok := RequestIDFrom(c); ok {
			attrs = append(attrs, "request_id", id)
		}
		logger.Error("panic recovered", attrs...)
		AbortJSONError(c, http.StatusInternalServerError, "internal server error")
	})
}

// AbortJSONError stops the chain and answers {"error": msg}.
func AbortJSONError(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}
