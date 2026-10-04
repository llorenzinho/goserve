package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"goserve/internal/config"
	"goserve/internal/token"
)

type ctxKeyClientID struct{}

// WithClientID stores the client ID in the context.
func WithClientID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyClientID{}, id)
}

// ClientIDFrom returns the client ID stored in the context, if any.
func ClientIDFrom(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(ctxKeyClientID{}).(string)
	return id, ok
}

// ClientID issues an HMAC-signed cookie token on first contact and verifies it
// on subsequent requests.
//
// Tokens are opaque and signed with usage.cookie_secret, so clients cannot
// fabricate a valid identity. The middleware records a convenience client ID in
// the context for logging; the rate limiter independently verifies the cookie
// from the request, so an identity in context is never trusted for enforcement.
//
// When cookie signing is not configured (ip-only strategy, or an empty secret)
// no cookie is advertised and rate limiting falls back to the IP anchor.
func ClientID(cfg config.UsageConfig, logger *slog.Logger) func(http.Handler) http.Handler {
	useCookies := cfg.CookieSecret != "" && cfg.Strategy != config.UsageStrategyIP
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := time.Now()
			id := clientIDFromCookie(r, cfg, now)
			if id == "" && useCookies {
				tok, err := token.Issue(cfg.CookieSecret, cfg.CookieTTL, now)
				if err != nil {
					logger.Warn("cookie signing unavailable; rate limiting falls back to IP", "error", err)
				} else {
					id = tok
					setClientCookie(w, cfg, tok)
				}
			}
			r = r.WithContext(WithClientID(r.Context(), id))
			next.ServeHTTP(w, r)
		})
	}
}

// clientIDFromCookie returns the request's cookie value only when its signature
// verifies; forged or malformed tokens are ignored.
func clientIDFromCookie(r *http.Request, cfg config.UsageConfig, now time.Time) string {
	if cfg.CookieSecret == "" {
		return ""
	}
	c, err := r.Cookie(cfg.CookieName)
	if err != nil {
		return ""
	}
	if _, ok := token.Verify(cfg.CookieSecret, c.Value, now); !ok {
		return ""
	}
	return c.Value
}

func setClientCookie(w http.ResponseWriter, cfg config.UsageConfig, id string) {
	//nolint:gosec // cookie attributes are config-driven (Secure is off for dev)
	http.SetCookie(w, &http.Cookie{
		Name:     cfg.CookieName,
		Value:    id,
		Path:     "/",
		MaxAge:   int(cfg.CookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}
