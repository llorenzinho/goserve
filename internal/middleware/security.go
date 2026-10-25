package middleware

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/secure"
	"github.com/gin-gonic/gin"

	"goserve/internal/config"
)

// Security sets the security response headers (HSTS, X-Frame-Options,
// X-Content-Type-Options, Referrer-Policy, CSP via gin-contrib/secure, plus
// Permissions-Policy and Cross-Origin-Opener-Policy) on every response.
func Security(cfg config.SecurityConfig) gin.HandlerFunc {
	headers := secure.New(secure.Config{
		STSSeconds:              int64(cfg.HSTSMaxAge.Seconds()),
		STSIncludeSubdomains:    cfg.HSTSIncludeSubdomains,
		CustomFrameOptionsValue: cfg.FrameOptions,
		ContentTypeNosniff:      true,
		ContentSecurityPolicy:   cfg.ContentSecurityPolicy,
		ReferrerPolicy:          cfg.ReferrerPolicy,
	})
	return func(c *gin.Context) {
		h := c.Writer.Header()
		if cfg.PermissionsPolicy != "" {
			h.Set("Permissions-Policy", cfg.PermissionsPolicy)
		}
		if cfg.CrossOriginOpenerPolicy != "" {
			h.Set("Cross-Origin-Opener-Policy", cfg.CrossOriginOpenerPolicy)
		}
		headers(c)
	}
}

// CORS builds the gin-contrib/cors policy of a site's gateway routes. It
// returns nil when no origin is allowed: cross-origin requests then get no
// Access-Control-* headers and the browser blocks them. Disallowed origins
// are answered 403.
func CORS(cfg config.CORSConfig, methods []string) gin.HandlerFunc {
	if len(cfg.AllowOrigins) == 0 {
		return nil
	}
	c := cors.Config{
		AllowMethods:     append(slices.Clone(methods), http.MethodOptions),
		AllowHeaders:     cfg.AllowHeaders,
		ExposeHeaders:    cfg.ExposeHeaders,
		AllowCredentials: cfg.AllowCredentials,
		MaxAge:           cfg.MaxAge,
	}
	if slices.Contains(cfg.AllowOrigins, "*") {
		c.AllowAllOrigins = true
	} else {
		c.AllowOrigins = cfg.AllowOrigins
	}
	return cors.New(c)
}

// PathGuard rejects request paths that could be interpreted differently by
// the gateway and an upstream: dot-segments, encoded slashes or backslashes,
// and control characters. Go has already percent-decoded URL.Path, so
// "%2e%2e" shows up here as "..".
func PathGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !safePath(c.Request.URL.Path, c.Request.URL.RawPath) {
			AbortJSONError(c, http.StatusBadRequest, "invalid request path")
			return
		}
		c.Next()
	}
}

func safePath(path, rawPath string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\\") {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	lower := strings.ToLower(rawPath)
	return !strings.Contains(lower, "%2f") && !strings.Contains(lower, "%5c")
}

// BodyLimit caps the request body at n bytes: a declared Content-Length above
// the cap is answered 413 straight away, and a body that turns out larger
// fails while it is read (the proxy then answers 413 too).
func BodyLimit(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength > n {
			AbortJSONError(c, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
		c.Next()
	}
}

// RequireBearer rejects requests without an "Authorization: Bearer <token>"
// header with 401. The token itself is not verified: that is the upstream's
// job; the gateway only keeps anonymous traffic off protected routes.
func RequireBearer() gin.HandlerFunc {
	return func(c *gin.Context) {
		scheme, token, ok := strings.Cut(c.GetHeader("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
			c.Header("WWW-Authenticate", `Bearer realm="goserve"`)
			AbortJSONError(c, http.StatusUnauthorized, "missing bearer token")
			return
		}
		c.Next()
	}
}
