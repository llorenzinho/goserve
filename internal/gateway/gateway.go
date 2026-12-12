// Package gateway turns a site's gateway configuration into gin routes that
// forward requests to internal services.
//
// Each route owns a path prefix, an upstream URL and the HTTP methods it lets
// through. A route is either public or requires a bearer token (presence
// only, never verified here); in both cases the client's Authorization header
// is forwarded unchanged, so the upstream always validates the caller's own
// credentials — the gateway never holds or substitutes credentials. Routes
// can carry a dedicated rate-limit budget built on the shared limiter, and
// the site's CORS policy applies to all of them, except routes that hand CORS
// to their upstream (cors.mode: passthrough).
package gateway

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/oauth2"

	"goserve/internal/config"
	"goserve/internal/limiter"
	"goserve/internal/middleware"
	"goserve/internal/ratelimit"
)

// Gateway is the runtime form of a site's gateway configuration.
type Gateway struct {
	routes   []*Route
	cors     gin.HandlerFunc
	clientID gin.HandlerFunc
	stores   []*ratelimit.MemoryStore
	logger   *slog.Logger
}

// Route is one forwarding rule.
type Route struct {
	cfg      config.RouteConfig
	upstream *url.URL
	proxy    http.Handler
	limiter  *limiter.Limiter
	// idTokens authenticates the gateway to the upstream (upstream_auth);
	// nil when the route sends no gateway credential.
	idTokens oauth2.TokenSource
}

// Build validates the runtime requirements of every route (upstream URL) and
// assembles the gateway. usage is the site's
// effective usage configuration: it drives client identity and the default
// budget of rate-limited routes.
func Build(cfg config.GatewayConfig, usage config.UsageConfig, logger *slog.Logger, opts ...Option) (*Gateway, error) {
	o := options{idTokens: defaultIDTokenSource}
	for _, opt := range opts {
		opt(&o)
	}
	g := &Gateway{logger: logger}
	// Client IP resolution only needs the usage configuration, not a store.
	ips := limiter.New(nil, usage)

	methods := make([]string, 0, 6)
	for _, rc := range cfg.Routes {
		rc = withDefaults(rc)
		r, err := g.buildRoute(rc, usage, ips, o)
		if err != nil {
			_ = g.Close()
			return nil, fmt.Errorf("gateway route %s: %w", rc.Prefix, err)
		}
		g.routes = append(g.routes, r)
		methods = appendUnique(methods, rc.Methods...)
	}

	g.cors = middleware.CORS(cfg.CORS, methods)
	if usage.UsesCookies() {
		g.clientID = middleware.ClientID(usage, logger)
	}
	return g, nil
}

func (g *Gateway) buildRoute(rc config.RouteConfig, usage config.UsageConfig, ips *limiter.Limiter, o options) (*Route, error) {
	upstream, err := url.Parse(rc.Upstream)
	if err != nil {
		return nil, fmt.Errorf("parse upstream: %w", err)
	}
	if (upstream.Scheme != "http" && upstream.Scheme != "https") || upstream.Host == "" {
		return nil, fmt.Errorf("upstream must be an absolute http(s) URL, got %q", rc.Upstream)
	}

	idTokens, err := upstreamTokenSource(rc, upstream, o.idTokens)
	if err != nil {
		return nil, err
	}

	r := &Route{
		cfg:      rc,
		upstream: upstream,
		proxy:    newProxy(rc, upstream, usage, ips, g.logger),
		idTokens: idTokens,
	}
	if rc.RateLimit.Enabled {
		budget := routeUsage(usage, rc.RateLimit)
		store, err := ratelimit.NewMemoryStore(budget)
		if err != nil {
			return nil, err
		}
		g.stores = append(g.stores, store)
		r.limiter = limiter.New(store, budget)
	}
	return r, nil
}

// Register adds every route to the router: the prefix itself and everything
// below it, for each allowed method plus OPTIONS (CORS preflight). The chain
// per route is CORS → body limit → bearer check → client id → rate limit →
// proxy, so preflights and rejected requests never reach the upstream. The
// exception is cors.mode: passthrough: the site CORS step is skipped and OPTIONS
// goes through the same chain (minus the bearer check) to the upstream.
func (g *Gateway) Register(router gin.IRoutes) {
	for _, r := range g.routes {
		chain := g.chain(r, false)
		preflight := g.preflightChain()
		if r.passthrough() {
			preflight = g.chain(r, true)
		}
		for _, path := range []string{r.cfg.Prefix, r.cfg.Prefix + "/*path"} {
			for _, m := range r.cfg.Methods {
				router.Handle(m, path, chain...)
			}
			router.OPTIONS(path, preflight...)
		}
		g.logger.Debug("gateway route registered",
			"prefix", r.cfg.Prefix,
			"upstream", r.upstream.Redacted(),
			"methods", r.cfg.Methods,
			"auth_required", r.cfg.Auth.Required,
			"upstream_auth", r.idTokens != nil,
			"rate_limited", r.limiter != nil,
		)
	}
}

// passthrough reports whether the upstream, not the site policy, owns CORS.
func (r *Route) passthrough() bool { return r.cfg.CORS.Mode == config.CORSModePassthrough }

// chain builds the handlers of a route. preflight is the forwarded OPTIONS
// of a passthrough route: browsers send preflights without credentials, so
// the bearer check is skipped for them.
func (g *Gateway) chain(r *Route, preflight bool) []gin.HandlerFunc {
	var chain []gin.HandlerFunc
	if g.cors != nil && !r.passthrough() {
		chain = append(chain, g.cors)
	}
	chain = append(chain, middleware.BodyLimit(r.cfg.MaxBodyBytes))
	if r.cfg.Auth.Required && !preflight {
		chain = append(chain, middleware.RequireBearer())
	}
	if r.limiter != nil {
		if g.clientID != nil {
			chain = append(chain, g.clientID)
		}
		chain = append(chain, middleware.RateLimit(r.limiter, g.logger))
	}
	return append(chain, g.forward(r))
}

// forward sends the request upstream. The client may not supply the gateway's
// Cloud Run credential: any inbound X-Serverless-Authorization is dropped and,
// for upstream_auth routes, replaced by the gateway's own ID token. The
// client's Authorization header is never touched.
func (g *Gateway) forward(r *Route) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Header.Del(ServerlessAuthorizationHeader)
		if r.idTokens != nil {
			tok, err := r.idTokens.Token()
			if err != nil {
				g.logger.Error("gateway upstream credential unavailable",
					"prefix", r.cfg.Prefix,
					"upstream", r.upstream.Redacted(),
					"error", err,
				)
				middleware.AbortJSONError(c, http.StatusBadGateway, "upstream unavailable")
				return
			}
			c.Request.Header.Set(ServerlessAuthorizationHeader, "Bearer "+tok.AccessToken)
		}
		extendWriteDeadline(c.Writer, r.cfg.StreamWriteTimeout)
		r.proxy.ServeHTTP(proxyWriter{c.Writer}, c.Request)
	}
}

// extendWriteDeadline replaces the server's per-request write deadline with
// now+d (d == 0 keeps it). server.read_timeout is left alone: it only bounds
// the upload of the request (verified by TestStreamWriteTimeout: it does not
// cut a response already streaming). An error (a writer without deadline
// support) is ignored: the server timeout then simply stays in force.
func extendWriteDeadline(w http.ResponseWriter, d time.Duration) {
	if d > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
	}
}

// proxyWriter hides gin's CloseNotifier from the reverse proxy (gin's
// implementation panics when the underlying writer lacks one); the proxy
// follows the request context instead. Unwrap keeps flushing available
// through http.ResponseController.
type proxyWriter struct{ http.ResponseWriter }

func (w proxyWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// preflightChain answers OPTIONS locally: the CORS middleware handles real
// preflights, anything else gets an empty 204. OPTIONS is forwarded only on
// passthrough routes (see Register).
func (g *Gateway) preflightChain() []gin.HandlerFunc {
	answer := func(c *gin.Context) { c.AbortWithStatus(http.StatusNoContent) }
	if g.cors == nil {
		return []gin.HandlerFunc{answer}
	}
	return []gin.HandlerFunc{g.cors, answer}
}

// Len returns the number of configured routes.
func (g *Gateway) Len() int { return len(g.routes) }

// Close releases the background resources of rate-limited routes.
func (g *Gateway) Close() error {
	var errs []error
	for _, s := range g.stores {
		if err := s.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// withDefaults fills the optional route settings. Viper cannot default the
// fields of list items, so this happens here.
func withDefaults(rc config.RouteConfig) config.RouteConfig {
	if rc.Timeout == 0 {
		rc.Timeout = config.DefaultRouteTimeout
	}
	if rc.MaxBodyBytes == 0 {
		rc.MaxBodyBytes = config.DefaultRouteMaxBodyBytes
	}
	return rc
}

// routeUsage layers a route's rate-limit overrides over the site's usage
// configuration (identity settings stay the site's).
func routeUsage(site config.UsageConfig, rl config.RouteRateLimitConfig) config.UsageConfig {
	if rl.MaxRequestsPerWindow > 0 {
		site.MaxRequestsPerWindow = rl.MaxRequestsPerWindow
	}
	if rl.Window > 0 {
		site.Window = rl.Window
	}
	return site
}

func appendUnique(dst []string, values ...string) []string {
	for _, v := range values {
		if !slices.Contains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}
