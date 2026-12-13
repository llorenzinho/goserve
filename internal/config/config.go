// Package config loads and validates the application configuration.
//
// Configuration is layered (precedence, highest first):
//
//  1. Environment variables (prefix GOSERVE, nested keys joined with "_",
//     e.g. GOSERVE_SPA_S3_BUCKET overrides spa.s3.bucket)
//  2. The YAML config file (path via GOSERVE_CONFIG or default ./config/config.yaml)
//  3. Built-in defaults
//
// The config file is optional; the app runs on defaults + env vars alone.
package config

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"

	"goserve/internal/validate"
)

const (
	// EnvPrefix is the prefix for every overridable environment variable.
	EnvPrefix = "GOSERVE"
	// ConfigEnvVar points the loader at a specific config file.
	ConfigEnvVar = EnvPrefix + "_CONFIG"

	// SPAModeLocal serves static files from a local directory.
	SPAModeLocal = "local"
	// SPAModeS3 serves from an S3-compatible bucket.
	SPAModeS3 = "s3"
	// SPAModeGCS serves from a GCS bucket.
	SPAModeGCS = "gcs"
	// SPAModeProxy reverse-proxies to another FQDN.
	SPAModeProxy = "proxy"

	// DefaultRouteTimeout bounds how long the gateway waits for upstream
	// response headers when a route does not set a timeout.
	DefaultRouteTimeout = 30 * time.Second
	// DefaultRouteMaxBodyBytes caps request bodies when a route does not set
	// max_body_bytes.
	DefaultRouteMaxBodyBytes int64 = 1 << 20 // 1 MiB

	// CORSModeSite applies the site's CORS policy to the route (default).
	CORSModeSite = "site"
	// CORSModePassthrough leaves CORS to the upstream: the site policy is
	// skipped, OPTIONS is forwarded and upstream Access-Control-* headers are kept.
	CORSModePassthrough = "passthrough"

	// HealthPath is the liveness probe path; gateway routes cannot shadow it.
	HealthPath = "/healthz"

	// UpstreamAuthNone sends no gateway credential to the upstream (default).
	UpstreamAuthNone = "none"
	// UpstreamAuthGoogleIDToken authenticates the gateway to a Cloud Run
	// upstream with a Google-signed ID token in X-Serverless-Authorization.
	UpstreamAuthGoogleIDToken = "google_id_token"

	// UsageStrategyIP rate-limits per client IP address (the strongest anchor).
	UsageStrategyIP = "ip"
	// UsageStrategyCookie rate-limits per signed cookie token only.
	UsageStrategyCookie = "cookie"
	// UsageStrategyIPAndCookie enforces BOTH a per-IP cap and a per-cookie cap.
	UsageStrategyIPAndCookie = "ip-and-cookie"

	// ClientIPSourceRemote trusts only the TCP peer address (secure default).
	ClientIPSourceRemote = "remote"
	// ClientIPSourceXFF uses the right-most X-Forwarded-For hop, for callers
	// directly behind a trusted HTTPS frontend such as Cloud Run, which always
	// appends the real client IP last.
	ClientIPSourceXFF = "x_forwarded_for"

	defaultConfigDir = "config/config.yaml"
)

// Config is the fully resolved application configuration.
type Config struct {
	Server   ServerConfig   `mapstructure:"server"`
	Logger   LoggerConfig   `mapstructure:"logger"`
	Security SecurityConfig `mapstructure:"security"`
	SPA      SPAConfig      `mapstructure:"spa"`
	Gateway  GatewayConfig  `mapstructure:"gateway"`
	Usage    UsageConfig    `mapstructure:"usage"`

	// Sites lists the per-host site configurations. When set, requests are
	// routed by the Host header and unknown hosts are rejected; each site
	// serves its own SPA backend, gateway routes and usage budget. When
	// empty, the top-level spa/gateway/usage keys serve as a single site
	// matching any host (legacy behavior).
	//
	// A list (not a map) because viper flattens dotted keys on unmarshal.
	Sites []SiteConfig `mapstructure:"sites" validate:"omitempty,dive"`
}

// SiteConfig is the per-host configuration of one tenant site.
type SiteConfig struct {
	Host    string          `mapstructure:"host" validate:"required,hostname"`
	SPA     SPAConfig       `mapstructure:"spa"`
	Gateway GatewayConfig   `mapstructure:"gateway"`
	Usage   SiteUsageConfig `mapstructure:"usage"`
	// Security overrides the global security headers for this site and, per
	// path, for individual paths. Absent = the global headers apply as is.
	Security SiteSecurityConfig `mapstructure:"security"`
}

// SiteSecurityConfig layers response-header overrides over the global
// security headers. Header names are matched case-insensitively and limited
// to a fixed set of security headers (see SecurityHeaders).
type SiteSecurityConfig struct {
	// Headers are set on every response of the site, replacing the global
	// value. A value must be non-empty: a header cannot be dropped site-wide
	// by accident (use the global security.* keys for that).
	Headers map[string]string `mapstructure:"headers"`
	// Paths hold per-path overrides, applied on top of Headers. Only the most
	// specific matching rule applies: an exact "path" beats any "prefix", and
	// a longer prefix beats a shorter one.
	Paths []PathSecurityConfig `mapstructure:"paths"`
}

// PathSecurityConfig is one per-path header override: exactly one of Path
// (exact match) or Prefix (the request path starts with it; it must end with
// "/" so it only matches whole path segments).
type PathSecurityConfig struct {
	Path   string `mapstructure:"path"`
	Prefix string `mapstructure:"prefix"`
	// Set replaces header values (non-empty values only).
	Set map[string]string `mapstructure:"set"`
	// Remove deletes headers from responses on this path (Set wins when a
	// header is in both).
	Remove []string `mapstructure:"remove"`
}

// SecurityHeaders lists the header names site/path overrides may set; the
// removable ones are those not marked false.
var SecurityHeaders = map[string]bool{
	"Content-Security-Policy":             true,
	"Content-Security-Policy-Report-Only": true,
	"X-Frame-Options":                     true,
	"Referrer-Policy":                     true,
	"Permissions-Policy":                  true,
	"Cross-Origin-Opener-Policy":          true,
	"Cross-Origin-Embedder-Policy":        true,
	"Cross-Origin-Resource-Policy":        true,
	"Strict-Transport-Security":           false,
	"X-Content-Type-Options":              false,
}

// SiteUsageConfig overrides the global usage budget for a single site. Zero
// values inherit the global usage configuration.
type SiteUsageConfig struct {
	MaxRequestsPerWindow int           `mapstructure:"max_requests_per_window" validate:"omitempty,gte=1"`
	Window               time.Duration `mapstructure:"window" validate:"omitempty,gt=0"`
	ClientIPSource       string        `mapstructure:"client_ip_source" validate:"omitempty,oneof=remote x_forwarded_for"`
}

// ServerConfig controls the HTTP listener.
type ServerConfig struct {
	Host              string        `mapstructure:"host"`
	Port              int           `mapstructure:"port" validate:"gte=1,lte=65535"`
	ReadTimeout       time.Duration `mapstructure:"read_timeout"`
	ReadHeaderTimeout time.Duration `mapstructure:"read_header_timeout"`
	WriteTimeout      time.Duration `mapstructure:"write_timeout"`
	IdleTimeout       time.Duration `mapstructure:"idle_timeout"`
	ShutdownTimeout   time.Duration `mapstructure:"shutdown_timeout"`
	// MaxHeaderBytes caps the size of request headers (0 = net/http default).
	MaxHeaderBytes int `mapstructure:"max_header_bytes" validate:"gte=0"`
}

// LoggerConfig controls structured logging output.
type LoggerConfig struct {
	Level  string `mapstructure:"level"`  // debug | info | warn | error
	Format string `mapstructure:"format"` // json | text
}

// SecurityConfig drives the security response headers applied to every
// response (gateway and SPA alike).
type SecurityConfig struct {
	// HSTSMaxAge is the Strict-Transport-Security max-age (0 disables).
	// Browsers ignore the header on plain-HTTP responses.
	HSTSMaxAge            time.Duration `mapstructure:"hsts_max_age" validate:"gte=0"`
	HSTSIncludeSubdomains bool          `mapstructure:"hsts_include_subdomains"`
	// FrameOptions is the X-Frame-Options value (empty disables).
	FrameOptions string `mapstructure:"frame_options" validate:"omitempty,oneof=DENY SAMEORIGIN"`
	// ContentSecurityPolicy is sent verbatim when set (empty disables: an SPA
	// usually needs a policy tailored to its own assets).
	ContentSecurityPolicy string `mapstructure:"content_security_policy"`
	ReferrerPolicy        string `mapstructure:"referrer_policy"`
	PermissionsPolicy     string `mapstructure:"permissions_policy"`
	// CrossOriginOpenerPolicy is the Cross-Origin-Opener-Policy value (empty disables).
	CrossOriginOpenerPolicy string `mapstructure:"cross_origin_opener_policy" validate:"omitempty,oneof=same-origin same-origin-allow-popups unsafe-none"`
}

// SPAConfig selects how the single-page application is served.
type SPAConfig struct {
	Mode          string        `mapstructure:"mode" validate:"oneof=local s3 gcs proxy"`
	IndexDocument string        `mapstructure:"index_document"`
	CacheTTL      time.Duration `mapstructure:"cache_ttl"`

	Local LocalConfig `mapstructure:"local"`
	S3    S3Config    `mapstructure:"s3"`
	GCS   GCSConfig   `mapstructure:"gcs"`
	Proxy ProxyConfig `mapstructure:"proxy"`
}

// LocalConfig serves static files from a directory on disk.
type LocalConfig struct {
	Dir string `mapstructure:"dir"`
}

// S3Config points at an S3-compatible bucket. Endpoint is optional and enables
// S3-compatible backends such as LocalStack or MinIO.
type S3Config struct {
	Bucket       string `mapstructure:"bucket"`
	Region       string `mapstructure:"region"`
	Endpoint     string `mapstructure:"endpoint"`
	UsePathStyle bool   `mapstructure:"use_path_style"`
	AccessKey    string `mapstructure:"access_key"`
	SecretKey    string `mapstructure:"secret_key"`
}

// GCSConfig points at a Google Cloud Storage bucket. Endpoint is optional and
// enables emulators (STORAGE_EMULATOR_HOST style). Prefix optionally scopes
// every object lookup under a bucket path, e.g. "my-site/latest/".
type GCSConfig struct {
	Bucket          string `mapstructure:"bucket"`
	Prefix          string `mapstructure:"prefix"`
	Endpoint        string `mapstructure:"endpoint"`
	CredentialsFile string `mapstructure:"credentials_file"`
}

// ProxyConfig reverse-proxies every request to another FQDN.
type ProxyConfig struct {
	URL           string        `mapstructure:"url" validate:"omitempty,url"`
	FlushInterval time.Duration `mapstructure:"flush_interval"`
}

// GatewayConfig lists the API routes a site forwards to internal services and
// the CORS policy applied to them.
type GatewayConfig struct {
	CORS   CORSConfig    `mapstructure:"cors"`
	Routes []RouteConfig `mapstructure:"routes" validate:"omitempty,dive"`
}

// CORSConfig is the cross-origin policy of a site's gateway routes. An empty
// allow_origins list disables CORS: cross-origin browser requests are then
// answered without Access-Control-* headers and blocked by the browser.
type CORSConfig struct {
	AllowOrigins     []string      `mapstructure:"allow_origins" validate:"omitempty,dive,cors_origin"`
	AllowHeaders     []string      `mapstructure:"allow_headers" validate:"omitempty,dive,header_name"`
	ExposeHeaders    []string      `mapstructure:"expose_headers" validate:"omitempty,dive,header_name"`
	AllowCredentials bool          `mapstructure:"allow_credentials"`
	MaxAge           time.Duration `mapstructure:"max_age" validate:"gte=0"`
}

// RouteConfig forwards every request under Prefix to Upstream.
type RouteConfig struct {
	// Prefix matches the path itself and everything below it ("/api/orders"
	// matches "/api/orders" and "/api/orders/42", not "/api/ordersx").
	Prefix string `mapstructure:"prefix" validate:"required,route_prefix"`
	// Upstream is the absolute http(s) URL of the internal service; its path,
	// if any, is prepended to the forwarded path.
	Upstream string `mapstructure:"upstream" validate:"required,http_url"`
	// StripPrefix removes Prefix from the forwarded path.
	StripPrefix bool `mapstructure:"strip_prefix"`
	// Methods lists the allowed HTTP methods (uppercase); anything else is
	// answered 405. OPTIONS preflights are handled by the CORS policy.
	Methods []string `mapstructure:"methods" validate:"required,min=1,dive,oneof=GET HEAD POST PUT PATCH DELETE"`
	// Timeout bounds the wait for upstream response headers (0 = default).
	Timeout time.Duration `mapstructure:"timeout" validate:"gte=0"`
	// MaxBodyBytes caps the request body (0 = default).
	MaxBodyBytes int64 `mapstructure:"max_body_bytes" validate:"gte=0"`
	// StreamWriteTimeout replaces server.write_timeout for this route: the
	// whole response may last this long, so SSE and other long streams are not
	// cut by the global timeout (0 = keep server.write_timeout).
	// server.read_timeout is unaffected: it only bounds the request upload.
	StreamWriteTimeout time.Duration `mapstructure:"stream_write_timeout" validate:"gte=0"`
	// ForwardCookies forwards the client's Cookie header upstream (the
	// gateway's own identity cookie is always removed).
	ForwardCookies bool                    `mapstructure:"forward_cookies"`
	CORS           RouteCORSConfig         `mapstructure:"cors"`
	Auth           RouteAuthConfig         `mapstructure:"auth"`
	UpstreamAuth   RouteUpstreamAuthConfig `mapstructure:"upstream_auth"`
	RateLimit      RouteRateLimitConfig    `mapstructure:"rate_limit"`
}

// RouteCORSConfig selects who answers CORS for a route.
type RouteCORSConfig struct {
	// Mode is site (default: the site's gateway.cors policy) or passthrough
	// (the upstream owns CORS).
	Mode string `mapstructure:"mode" validate:"omitempty,oneof=site passthrough"`
}

// RouteUpstreamAuthConfig authenticates the gateway itself to the upstream,
// e.g. a Cloud Run service that only admits listed invokers (roles/run.invoker).
// It never replaces the client's credentials: the caller's Authorization header
// is still forwarded unchanged, and the gateway's own token travels in
// X-Serverless-Authorization, which Cloud Run verifies and strips.
type RouteUpstreamAuthConfig struct {
	// Mode is none (default) or google_id_token.
	Mode string `mapstructure:"mode" validate:"omitempty,oneof=none google_id_token"`
	// Audience of the ID token; defaults to the scheme and host of upstream
	// (the Cloud Run service URL).
	Audience string `mapstructure:"audience" validate:"omitempty,http_url"`
}

// RouteAuthConfig controls how a route treats client credentials. The
// client's Authorization header is always forwarded unchanged: the gateway
// never substitutes or holds credentials of its own, so the upstream always
// sees, and must validate, the caller's token.
type RouteAuthConfig struct {
	// Required rejects requests without an "Authorization: Bearer <token>"
	// header with 401. The token is not verified: the upstream does that.
	// When false the route is public.
	Required bool `mapstructure:"required"`
}

// RouteRateLimitConfig enables a dedicated rate-limit budget for a route.
// Zero values inherit the site's usage configuration.
type RouteRateLimitConfig struct {
	Enabled              bool          `mapstructure:"enabled"`
	MaxRequestsPerWindow int           `mapstructure:"max_requests_per_window" validate:"omitempty,gte=1"`
	Window               time.Duration `mapstructure:"window" validate:"omitempty,gt=0"`
}

// UsageConfig drives per-client rate limiting of gateway routes.
//
// Strategy selects the client identity used to enforce limits:
//
//	ip            - the client's real IP address (a per-IP cap)
//	cookie        - a signed cookie token (per-browser cap)
//	ip-and-cookie - BOTH limits, the stricter one governs
//
// CookieSigned tokens require CookieSecret; rotation or forgery of the cookie
// cannot bypass an ip or ip-and-cookie strategy because the IP is always
// charged.
type UsageConfig struct {
	Strategy             string        `mapstructure:"strategy" validate:"oneof=ip cookie ip-and-cookie"`
	MaxRequestsPerWindow int           `mapstructure:"max_requests_per_window" validate:"gte=1"`
	Window               time.Duration `mapstructure:"window" validate:"gt=0"`
	CookieName           string        `mapstructure:"cookie_name" validate:"required"`
	CookieSecret         string        `mapstructure:"cookie_secret"`
	CookieTTL            time.Duration `mapstructure:"cookie_ttl"`
	CookieSecure         bool          `mapstructure:"cookie_secure"`
	TrustedProxies       []string      `mapstructure:"trusted_proxies" validate:"omitempty,dive,ip_prefix"`
	ClientIPSource       string        `mapstructure:"client_ip_source" validate:"oneof=remote x_forwarded_for"`
}

// UsesCookies reports whether the strategy identifies clients by signed cookie.
func (u UsageConfig) UsesCookies() bool {
	return u.Strategy != UsageStrategyIP && u.CookieSecret != ""
}

// Load resolves the configuration from the environment, config file and defaults.
func Load() (Config, error) {
	v := viper.New()
	v.SetConfigType("yaml")
	if p := os.Getenv(ConfigEnvVar); p != "" {
		v.SetConfigFile(p)
	} else {
		v.SetConfigName("config")
		v.AddConfigPath("config")
		v.AddConfigPath(".")
	}

	setDefaults(v)

	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
		// No config file: defaults + env vars are enough.
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("unmarshal config: %w", err)
	}

	// Cloud Run injects PORT and expects the container to listen on it. Honor
	// that convention unless the operator explicitly set GOSERVE_SERVER_PORT.
	if os.Getenv("GOSERVE_SERVER_PORT") == "" {
		if p := os.Getenv("PORT"); p != "" {
			if n, err := strconv.Atoi(p); err == nil && n >= 1 && n <= 65535 {
				cfg.Server.Port = n
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func setDefaults(v *viper.Viper) {
	server := map[string]any{
		"host":                "",
		"port":                8080,
		"read_timeout":        "15s",
		"read_header_timeout": "5s",
		"write_timeout":       "60s",
		"idle_timeout":        "60s",
		"shutdown_timeout":    "10s",
		"max_header_bytes":    1 << 16,
	}
	v.SetDefault("server", server)

	v.SetDefault("logger.level", "info")
	v.SetDefault("logger.format", "json")

	v.SetDefault("security.hsts_max_age", "8760h")
	v.SetDefault("security.hsts_include_subdomains", false)
	v.SetDefault("security.frame_options", "DENY")
	v.SetDefault("security.content_security_policy", "")
	v.SetDefault("security.referrer_policy", "strict-origin-when-cross-origin")
	v.SetDefault("security.permissions_policy", "camera=(), microphone=(), geolocation=(), payment=()")
	v.SetDefault("security.cross_origin_opener_policy", "same-origin")

	v.SetDefault("spa.mode", SPAModeLocal)
	v.SetDefault("spa.index_document", "index.html")
	v.SetDefault("spa.cache_ttl", "60s")
	v.SetDefault("spa.local.dir", "dev/sample-spa")
	v.SetDefault("spa.s3.bucket", "")
	v.SetDefault("spa.s3.region", "us-east-1")
	v.SetDefault("spa.s3.endpoint", "")
	v.SetDefault("spa.s3.use_path_style", false)
	v.SetDefault("spa.gcs.bucket", "")
	v.SetDefault("spa.gcs.prefix", "")
	v.SetDefault("spa.gcs.endpoint", "")
	v.SetDefault("spa.gcs.credentials_file", "")
	v.SetDefault("spa.proxy.url", "")

	v.SetDefault("gateway.cors.allow_origins", []string{})
	v.SetDefault("gateway.cors.allow_headers", []string{"Authorization", "Content-Type", "X-Request-ID"})
	v.SetDefault("gateway.cors.expose_headers", []string{"X-Request-ID", "X-RateLimit-Limit", "X-RateLimit-Remaining", "Retry-After"})
	v.SetDefault("gateway.cors.allow_credentials", false)
	v.SetDefault("gateway.cors.max_age", "12h")
	v.SetDefault("gateway.routes", []map[string]any{})

	v.SetDefault("usage.strategy", UsageStrategyIP)
	v.SetDefault("usage.max_requests_per_window", 300)
	v.SetDefault("usage.window", "1m")
	v.SetDefault("usage.cookie_name", "gs_id")
	v.SetDefault("usage.cookie_secret", "")
	v.SetDefault("usage.cookie_ttl", "720h")
	v.SetDefault("usage.cookie_secure", true)
	v.SetDefault("usage.trusted_proxies", []string{})
	v.SetDefault("usage.client_ip_source", ClientIPSourceRemote)
}

// Validate returns an error when the resolved configuration cannot run. Rules
// are declared as validator tags on the config structs; cross-field rules
// (which backend fields a given spa.mode requires, how gateway routes relate
// to each other) live in the struct-level validators registered in init.
func (c Config) Validate() error {
	if err := validate.Engine.Struct(c); err != nil {
		return humanizeValidationErrors(err)
	}
	return nil
}

func init() {
	registerStructValidation(validateSPAConfig, SPAConfig{})
	registerStructValidation(validateGatewayConfig, GatewayConfig{})
	registerStructValidation(validateUsageConfig, UsageConfig{})
	registerStructValidation(validateSitesConfig, Config{})
	registerStructValidation(validateSiteSecurity, SiteSecurityConfig{})
}

// validateSitesConfig enforces unique site hostnames.
func validateSitesConfig(sl validator.StructLevel) {
	c := sl.Current().Interface().(Config)
	seen := make(map[string]struct{}, len(c.Sites))
	for i, s := range c.Sites {
		host := strings.ToLower(strings.TrimSuffix(s.Host, "."))
		if _, dup := seen[host]; dup {
			sl.ReportError(s.Host, "Host", "host", "unique", fmt.Sprintf("site %d duplicates host %q", i, host))
		}
		seen[host] = struct{}{}
	}
}

// validateSiteSecurity checks header names/values and the per-path rules of
// every site.
func validateSiteSecurity(sl validator.StructLevel) {
	s := sl.Current().Interface().(SiteSecurityConfig)
	report := func(field, msg string) {
		sl.ReportError(msg, field, field, "site_security", msg)
	}
	check := func(where string, set map[string]string) {
		for k, v := range set {
			if _, ok := SecurityHeaders[http.CanonicalHeaderKey(k)]; !ok {
				report("Headers", fmt.Sprintf("%s: unsupported header %q", where, k))
			}
			if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "\r\n") {
				report("Headers", fmt.Sprintf("%s: empty or multi-line value for %q", where, k))
			}
		}
	}
	check("security.headers", s.Headers)
	seen := map[string]bool{}
	for i, p := range s.Paths {
		where := fmt.Sprintf("security.paths[%d]", i)
		if (p.Path == "") == (p.Prefix == "") {
			report("Paths", where+": set exactly one of path or prefix")
			continue
		}
		key, val := "path", p.Path
		if p.Prefix != "" {
			key, val = "prefix", p.Prefix
		}
		if !strings.HasPrefix(val, "/") || strings.ContainsAny(val, "*?# \t") {
			report("Paths", fmt.Sprintf("%s.%s %q must start with / and contain no wildcards", where, key, val))
		}
		// Segment boundary: "/preview" would also match "/preview-x" (an SPA
		// fallback), exposing the shell to the override, e.g. framing.
		if p.Prefix != "" && !strings.HasSuffix(p.Prefix, "/") {
			report("Paths", fmt.Sprintf("%s.prefix %q must end with /", where, p.Prefix))
		}
		if seen[key+val] {
			report("Paths", fmt.Sprintf("%s: duplicate %s %q", where, key, val))
		}
		seen[key+val] = true
		check(where+".set", p.Set)
		if len(p.Set) == 0 && len(p.Remove) == 0 {
			report("Paths", where+": needs set or remove")
		}
		for _, h := range p.Remove {
			if removable, ok := SecurityHeaders[http.CanonicalHeaderKey(h)]; !ok || !removable {
				report("Paths", fmt.Sprintf("%s.remove: header %q cannot be removed", where, h))
			}
		}
	}
}

func registerStructValidation(fn validator.StructLevelFunc, typ any) {
	validate.Engine.RegisterStructValidation(fn, typ)
}

// validateSPAConfig enforces the backend-specific requirements of spa.mode.
func validateSPAConfig(sl validator.StructLevel) {
	spa := sl.Current().Interface().(SPAConfig)
	switch spa.Mode {
	case SPAModeLocal:
		if spa.Local.Dir == "" {
			sl.ReportError(spa.Local.Dir, "Local.Dir", "local.dir", "required", "spa.mode = local")
		}
	case SPAModeS3:
		if spa.S3.Bucket == "" {
			sl.ReportError(spa.S3.Bucket, "S3.Bucket", "s3.bucket", "required", "spa.mode = s3")
		}
	case SPAModeGCS:
		if spa.GCS.Bucket == "" {
			sl.ReportError(spa.GCS.Bucket, "GCS.Bucket", "gcs.bucket", "required", "spa.mode = gcs")
		}
	case SPAModeProxy:
		if spa.Proxy.URL == "" {
			sl.ReportError(spa.Proxy.URL, "Proxy.URL", "proxy.url", "required", "spa.mode = proxy")
		}
	}
}

// validateGatewayConfig enforces the rules that span routes: prefixes are
// unique, never nested (the router cannot register a catch-all below another
// one) and never shadow the health probe; a wildcard CORS origin cannot be
// combined with credentials or with explicit origins.
func validateGatewayConfig(sl validator.StructLevel) {
	g := sl.Current().Interface().(GatewayConfig)
	for i, r := range g.Routes {
		if r.Prefix == HealthPath || strings.HasPrefix(HealthPath, r.Prefix+"/") {
			sl.ReportError(r.Prefix, "prefix", fmt.Sprintf("Routes[%d].Prefix", i), "reserved_prefix", r.Prefix)
		}
		if r.CORS.Mode == CORSModePassthrough && r.ForwardCookies {
			sl.ReportError(r.ForwardCookies, "forward_cookies", fmt.Sprintf("Routes[%d].ForwardCookies", i), "cors_passthrough_cookies", "")
		}
		for j := range i {
			other := g.Routes[j].Prefix
			switch {
			case other == r.Prefix:
				sl.ReportError(r.Prefix, "prefix", fmt.Sprintf("Routes[%d].Prefix", i), "unique_prefix", r.Prefix)
			case strings.HasPrefix(r.Prefix, other+"/") || strings.HasPrefix(other, r.Prefix+"/"):
				sl.ReportError(r.Prefix, "prefix", fmt.Sprintf("Routes[%d].Prefix", i), "nested_prefix", other)
			}
		}
	}
	for _, o := range g.CORS.AllowOrigins {
		if o != "*" {
			continue
		}
		if g.CORS.AllowCredentials {
			sl.ReportError(o, "allow_origins", "CORS.AllowOrigins", "cors_wildcard_credentials", "")
		}
		if len(g.CORS.AllowOrigins) > 1 {
			sl.ReportError(o, "allow_origins", "CORS.AllowOrigins", "cors_wildcard_mixed", "")
		}
	}
}

// validateUsageConfig enforces the cross-field rules of usage strategy: any
// strategy that relies on cookies requires a signing secret.
func validateUsageConfig(sl validator.StructLevel) {
	u := sl.Current().Interface().(UsageConfig)
	if u.Strategy != UsageStrategyIP && u.CookieSecret == "" {
		sl.ReportError(u.CookieSecret, "CookieSecret", "cookie_secret", "required", "usage.strategy = cookie/ip-and-cookie")
	}
}

// humanizeValidationErrors turns validator errors into the actionable messages
// the rest of the codebase (and its logs) can make sense of.
func humanizeValidationErrors(err error) error {
	var verr validator.ValidationErrors
	if !errors.As(err, &verr) {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	errs := make([]error, 0, len(verr))
	for _, fe := range verr {
		errs = append(errs, humanizeFieldError(fe))
	}
	return errors.Join(errs...)
}

func humanizeFieldError(fe validator.FieldError) error {
	if strings.Contains(fe.StructNamespace(), ".Gateway.") {
		return humanizeGatewayError(fe)
	}
	if fe.Tag() == "site_security" {
		return errors.New("invalid sites[].security: " + fe.Param())
	}
	if strings.Contains(fe.StructNamespace(), ".Security.") {
		return fmt.Errorf("invalid security.%s %q", strings.ToLower(fe.Field()), fe.Value())
	}
	switch {
	case fe.Field() == "Mode":
		return fmt.Errorf("unknown spa.mode %q (supported: local, s3, gcs, proxy)", fe.Value())
	case fe.Field() == "Port":
		return fmt.Errorf("server.port must be in 1..65535, got %v", fe.Value())
	case fe.Field() == "Local.Dir":
		return errors.New("spa.local.dir is required when spa.mode = local")
	case fe.Field() == "S3.Bucket":
		return errors.New("spa.s3.bucket is required when spa.mode = s3")
	case fe.Field() == "GCS.Bucket":
		return errors.New("spa.gcs.bucket is required when spa.mode = gcs")
	case fe.Field() == "Proxy.URL":
		return errors.New("spa.proxy.url is required when spa.mode = proxy")
	case fe.Field() == "URL" && fe.Tag() == "url":
		return fmt.Errorf("spa.proxy.url must be a valid absolute URL, got %q", fe.Value())
	case fe.Field() == "MaxRequestsPerWindow":
		return fmt.Errorf("usage.max_requests_per_window must be positive, got %v", fe.Value())
	case fe.Field() == "Window":
		return fmt.Errorf("usage.window must be positive, got %v", fe.Value())
	case fe.Field() == "CookieName":
		return errors.New("usage.cookie_name must not be empty")
	case fe.Field() == "CookieSecret":
		return errors.New("usage.cookie_secret is required when usage.strategy uses cookies (cookie or ip-and-cookie)")
	case fe.Field() == "Strategy":
		return fmt.Errorf("unknown usage.strategy %q (supported: ip, cookie, ip-and-cookie)", fe.Value())
	case fe.Field() == "ClientIPSource":
		return fmt.Errorf("unknown usage.client_ip_source %q (supported: remote, x_forwarded_for)", fe.Value())
	case fe.Tag() == "hostname":
		return fmt.Errorf("invalid site hostname %q (use a lowercase DNS name, e.g. dge.ferroeacciaio.it)", fe.Value())
	case fe.Tag() == "unique":
		return fmt.Errorf("duplicate site hostname %q", fe.Value())
	case fe.Tag() == "ip_prefix":
		return errors.New("usage.trusted_proxies must contain only IP addresses or CIDR prefixes")
	default:
		return errors.New(fe.Error())
	}
}

// humanizeGatewayError describes a failed gateway rule, naming the offending
// route by its position (gateway.routes[i]) so the operator can find it.
func humanizeGatewayError(fe validator.FieldError) error {
	at := gatewayLocation(fe.StructNamespace())
	switch fe.Tag() {
	case "route_prefix":
		return fmt.Errorf("%s: prefix %q must start with \"/\", have no trailing \"/\" and contain only letters, digits and - . _ ~ segments", at, fe.Value())
	case "reserved_prefix":
		return fmt.Errorf("%s: prefix %q shadows the reserved %s path", at, fe.Value(), HealthPath)
	case "unique_prefix":
		return fmt.Errorf("%s: duplicate route prefix %q", at, fe.Value())
	case "nested_prefix":
		return fmt.Errorf("%s: route prefix %q is nested with %q (prefixes must not contain each other)", at, fe.Value(), fe.Param())
	case "http_url":
		if fe.Field() == "Audience" {
			return fmt.Errorf("%s: upstream_auth.audience must be an absolute http(s) URL, got %q", at, fe.Value())
		}
		return fmt.Errorf("%s: upstream must be an absolute http(s) URL, got %q", at, fe.Value())
	case "cors_origin":
		return fmt.Errorf("%s: invalid CORS origin %q (use \"*\" or scheme://host[:port])", at, fe.Value())
	case "cors_passthrough_cookies":
		return fmt.Errorf("%s: cors.mode passthrough cannot be combined with forward_cookies (no origin check at the gateway makes cookie auth a CSRF risk; authenticate with a bearer header)", at)
	case "cors_wildcard_credentials":
		return fmt.Errorf("%s: allow_origins \"*\" cannot be combined with allow_credentials", at)
	case "cors_wildcard_mixed":
		return fmt.Errorf("%s: allow_origins \"*\" cannot be combined with explicit origins", at)
	case "header_name":
		return fmt.Errorf("%s: invalid header name %q", at, fe.Value())
	}
	switch fe.Field() {
	case "Methods":
		return fmt.Errorf("%s: methods is required", at)
	case "Prefix", "Upstream":
		return fmt.Errorf("%s: %s is required", at, strings.ToLower(fe.Field()))
	case "StreamWriteTimeout":
		return fmt.Errorf("%s: stream_write_timeout must not be negative, got %v", at, fe.Value())
	case "Mode":
		if strings.Contains(fe.StructNamespace(), ".CORS.") {
			return fmt.Errorf("%s: unknown cors.mode %q (supported: site, passthrough)", at, fe.Value())
		}
		return fmt.Errorf("%s: unknown upstream_auth.mode %q (supported: none, google_id_token)", at, fe.Value())
	}
	if strings.Contains(fe.StructNamespace(), ".Methods[") {
		return fmt.Errorf("%s: unsupported method %q (supported: GET, HEAD, POST, PUT, PATCH, DELETE)", at, fe.Value())
	}
	return fmt.Errorf("%s: %s", at, fe.Error())
}

// gatewayLocation turns a validator namespace such as
// "Config.Sites[0].Gateway.Routes[2].Auth.Forward" into a config path such as
// "sites[0].gateway.routes[2]".
func gatewayLocation(ns string) string {
	_, rest, _ := strings.Cut(ns, ".")
	parts := strings.Split(rest, ".")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.ToLower(p))
		if strings.HasPrefix(p, "Routes[") || p == "CORS" {
			break
		}
	}
	return strings.Join(out, ".")
}

// DefaultConfigPath returns the conventional config file location.
func DefaultConfigPath() string { return defaultConfigDir }
