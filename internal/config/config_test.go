package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Load uses a fresh viper instance per call, so env vars can be pointed at the
// test via t.Setenv without cross-test contamination.
func TestLoadDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.SPA.Mode != SPAModeLocal {
		t.Errorf("default spa mode = %q, want %q", cfg.SPA.Mode, SPAModeLocal)
	}
	if cfg.Server.Port != 8080 {
		t.Errorf("default port = %d, want 8080", cfg.Server.Port)
	}
	if cfg.Usage.MaxRequestsPerWindow != 300 {
		t.Errorf("default max requests = %d, want 300", cfg.Usage.MaxRequestsPerWindow)
	}
	if cfg.Usage.Window != time.Minute {
		t.Errorf("default window = %s, want 1m", cfg.Usage.Window)
	}
	if cfg.Usage.Strategy != UsageStrategyIP {
		t.Errorf("default strategy = %q, want ip", cfg.Usage.Strategy)
	}
	if len(cfg.Gateway.Routes) != 0 {
		t.Errorf("default routes = %+v, want none", cfg.Gateway.Routes)
	}
	if cfg.Security.FrameOptions != "DENY" || cfg.Security.HSTSMaxAge != 8760*time.Hour {
		t.Errorf("default security = %+v", cfg.Security)
	}
	if cfg.Gateway.CORS.MaxAge != 12*time.Hour || len(cfg.Gateway.CORS.AllowHeaders) == 0 {
		t.Errorf("default cors = %+v", cfg.Gateway.CORS)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	t.Setenv("GOSERVE_SECURITY_FRAME_OPTIONS", "SAMEORIGIN")
	t.Setenv("GOSERVE_SPA_MODE", "s3")
	t.Setenv("GOSERVE_SPA_S3_BUCKET", "spa-assets")
	t.Setenv("GOSERVE_USAGE_MAX_REQUESTS_PER_WINDOW", "12")
	t.Setenv("GOSERVE_USAGE_WINDOW", "5m")
	t.Setenv("GOSERVE_USAGE_COOKIE_SECURE", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Security.FrameOptions != "SAMEORIGIN" {
		t.Errorf("frame options = %q, want SAMEORIGIN", cfg.Security.FrameOptions)
	}
	if cfg.SPA.Mode != SPAModeS3 || cfg.SPA.S3.Bucket != "spa-assets" {
		t.Errorf("spa = %+v, want s3/spa-assets", cfg.SPA)
	}
	if cfg.Usage.MaxRequestsPerWindow != 12 {
		t.Errorf("max requests = %d, want 12", cfg.Usage.MaxRequestsPerWindow)
	}
	if cfg.Usage.Window != 5*time.Minute {
		t.Errorf("window = %s, want 5m", cfg.Usage.Window)
	}
	if cfg.Usage.CookieSecure {
		t.Error("cookie_secure = true, want false")
	}
}

func TestLoadS3WithoutBucketFails(t *testing.T) {
	t.Setenv("GOSERVE_SPA_MODE", "s3")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when s3 bucket missing")
	}
}

func TestLoadProxyMode(t *testing.T) {
	t.Setenv("GOSERVE_SPA_MODE", "proxy")
	t.Setenv("GOSERVE_SPA_PROXY_URL", "https://app.example.com")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.SPA.Proxy.URL != "https://app.example.com" {
		t.Errorf("proxy url = %q", cfg.SPA.Proxy.URL)
	}
}

func TestLoadProxyInvalidURL(t *testing.T) {
	t.Setenv("GOSERVE_SPA_MODE", "proxy")
	t.Setenv("GOSERVE_SPA_PROXY_URL", "not a url")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error for invalid proxy url")
	}
	if !strings.Contains(err.Error(), "valid absolute URL") {
		t.Errorf("error = %q, want mention of valid absolute URL", err)
	}
}

func TestLoadProxyEmptyURL(t *testing.T) {
	t.Setenv("GOSERVE_SPA_MODE", "proxy")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when proxy url missing")
	}
	if !strings.Contains(err.Error(), "spa.proxy.url is required") {
		t.Errorf("error = %q, want proxy url required message", err)
	}
}

func TestLoadCookieStrategyRequiresSecret(t *testing.T) {
	// Cookie strategies require a secret; without one Load must fail fast.
	t.Setenv("GOSERVE_USAGE_STRATEGY", "ip-and-cookie")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded without a cookie secret under ip-and-cookie")
	}
	if !strings.Contains(err.Error(), "cookie_secret is required") {
		t.Errorf("error = %q, want cookie secret required message", err)
	}

	// An ip-only strategy does not require a secret.
	t.Setenv("GOSERVE_USAGE_STRATEGY", "ip")
	if _, err := Load(); err != nil {
		t.Errorf("Load() with strategy=ip and no secret: %v", err)
	}
}

func TestLoadUnknownStrategyFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_STRATEGY", "carrier-pigeon")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with an unknown strategy")
	}
	if !strings.Contains(err.Error(), "unknown usage.strategy") {
		t.Errorf("error = %q, want unknown strategy message", err)
	}
}

func TestLoadInvalidTrustedProxyFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_TRUSTED_PROXIES", "10.0.0.0/8,not-an-ip")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with an invalid trusted proxy")
	}
	if !strings.Contains(err.Error(), "usage.trusted_proxies") {
		t.Errorf("error = %q, want trusted_proxies message", err)
	}
}

func TestLoadValidTrustedProxies(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_TRUSTED_PROXIES", "10.0.0.0/8,203.0.113.4")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if len(cfg.Usage.TrustedProxies) != 2 {
		t.Errorf("trusted proxies = %v, want 2 entries", cfg.Usage.TrustedProxies)
	}
}

func TestLoadZeroMaxRequestsFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_MAX_REQUESTS_PER_WINDOW", "0")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with max_requests_per_window = 0")
	}
	if !strings.Contains(err.Error(), "usage.max_requests_per_window must be positive") {
		t.Errorf("error = %q", err)
	}
}

func TestCloudRunPortEnv(t *testing.T) {
	// Cloud Run injects PORT; without an explicit GOSERVE_SERVER_PORT it wins.
	t.Setenv("PORT", "9090")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("port = %d, want PORT 9090", cfg.Server.Port)
	}
}

func TestPortEnvDoesNotOverrideExplicitConfig(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("GOSERVE_SERVER_PORT", "8081")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Server.Port != 8081 {
		t.Errorf("port = %d, want explicit GOSERVE_SERVER_PORT 8081", cfg.Server.Port)
	}
}

func TestLoadInvalidClientIPSourceFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_CLIENT_IP_SOURCE", "tcp")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with an unknown client_ip_source")
	}
	if !strings.Contains(err.Error(), "unknown usage.client_ip_source") {
		t.Errorf("error = %q, want unknown client_ip_source message", err)
	}
}

// writeConfigFile writes a deployment config to a temp file for GOSERVE_CONFIG.
func writeConfigFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadSites(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa:
      mode: gcs
      gcs:
        bucket: test
    gateway:
      cors:
        allow_origins: ["https://dge.ferroeacciaio.it"]
        allow_credentials: true
      routes:
        - prefix: /api/orders
          upstream: https://orders.internal.example.com/v1
          strip_prefix: true
          methods: [GET, POST]
          timeout: 5s
          auth:
            required: true
          upstream_auth:
            mode: google_id_token
          rate_limit:
            enabled: true
            max_requests_per_window: 20
        - prefix: /api/public
          upstream: http://catalog.internal:8080
          methods: [GET]
    usage:
      max_requests_per_window: 50
      window: 30m
`))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if len(cfg.Sites) != 1 {
		t.Fatalf("sites = %+v, want 1 site", cfg.Sites)
	}
	site := cfg.Sites[0]
	if site.Host != "dge.ferroeacciaio.it" {
		t.Errorf("host = %q", site.Host)
	}
	if site.SPA.Mode != SPAModeGCS || site.SPA.GCS.Bucket != "test" {
		t.Errorf("spa = %+v", site.SPA)
	}
	if site.Usage.MaxRequestsPerWindow != 50 || site.Usage.Window != 30*time.Minute {
		t.Errorf("usage = %+v", site.Usage)
	}
	if got := site.Gateway.CORS; len(got.AllowOrigins) != 1 || !got.AllowCredentials {
		t.Errorf("cors = %+v", got)
	}
	if len(site.Gateway.Routes) != 2 {
		t.Fatalf("routes = %+v, want 2", site.Gateway.Routes)
	}
	r := site.Gateway.Routes[0]
	if r.Prefix != "/api/orders" || r.Upstream != "https://orders.internal.example.com/v1" || !r.StripPrefix ||
		len(r.Methods) != 2 || r.Timeout != 5*time.Second {
		t.Errorf("route = %+v", r)
	}
	if !r.Auth.Required {
		t.Errorf("auth = %+v", r.Auth)
	}
	if r.UpstreamAuth.Mode != UpstreamAuthGoogleIDToken || r.UpstreamAuth.Audience != "" {
		t.Errorf("upstream auth = %+v", r.UpstreamAuth)
	}
	if !r.RateLimit.Enabled || r.RateLimit.MaxRequestsPerWindow != 20 {
		t.Errorf("rate limit = %+v", r.RateLimit)
	}
	if pub := site.Gateway.Routes[1]; pub.Auth.Required {
		t.Errorf("public route auth = %+v", pub.Auth)
	}
}

func TestLoadSitesInvalidHostname(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: "Not-A-Host!"
    spa: { mode: local, local: { dir: dev } }
`))
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with an invalid hostname")
	}
	if !strings.Contains(err.Error(), "hostname") {
		t.Errorf("error = %q, want hostname message", err)
	}
}

func TestLoadSitesDuplicateHost(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa: { mode: local, local: { dir: dev } }
  - host: dge.ferroeacciaio.it
    spa: { mode: local, local: { dir: dev } }
`))
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with duplicate site hosts")
	}
	if !strings.Contains(err.Error(), "duplicate site hostname") {
		t.Errorf("error = %q, want duplicate hostname message", err)
	}
}

func TestLoadSitesGCSRequiresBucket(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa: { mode: gcs }
`))
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with a gcs site without a bucket")
	}
	if !strings.Contains(err.Error(), "gcs.bucket") {
		t.Errorf("error = %q, want gcs bucket message", err)
	}
}

func TestLoadRouteStreamAndCORSOptions(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
gateway:
  routes:
    - prefix: /api/chat
      upstream: http://a
      methods: [POST]
      stream_write_timeout: 10m
      cors: {mode: passthrough}
`))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	r := cfg.Gateway.Routes[0]
	if r.StreamWriteTimeout != 10*time.Minute || r.CORS.Mode != CORSModePassthrough {
		t.Errorf("route = %+v, want stream_write_timeout 10m and cors passthrough", r)
	}
}

func TestLoadGatewayValidation(t *testing.T) {
	tt := []struct {
		name   string
		routes string
		cors   string
		want   string
	}{
		{
			name:   "nested prefixes",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET]}, {prefix: /api/orders, upstream: http://b, methods: [GET]}]",
			want:   "gateway.routes[1]: route prefix \"/api/orders\" is nested with \"/api\"",
		},
		{
			name:   "duplicate prefixes",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET]}, {prefix: /api, upstream: http://b, methods: [GET]}]",
			want:   "duplicate route prefix",
		},
		{
			name:   "invalid prefix",
			routes: "[{prefix: /api/, upstream: http://a, methods: [GET]}]",
			want:   "gateway.routes[0]: prefix \"/api/\" must start",
		},
		{
			name:   "reserved prefix",
			routes: "[{prefix: /healthz, upstream: http://a, methods: [GET]}]",
			want:   "reserved /healthz",
		},
		{
			name:   "relative upstream",
			routes: "[{prefix: /api, upstream: orders.internal, methods: [GET]}]",
			want:   "upstream must be an absolute http(s) URL",
		},
		{
			name:   "missing methods",
			routes: "[{prefix: /api, upstream: http://a}]",
			want:   "methods is required",
		},
		{
			name:   "unknown upstream auth mode",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET], upstream_auth: {mode: magic}}]",
			want:   "unknown upstream_auth.mode \"magic\"",
		},
		{
			name:   "invalid upstream auth audience",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET], upstream_auth: {mode: google_id_token, audience: svc}}]",
			want:   "upstream_auth.audience must be an absolute http(s) URL",
		},
		{
			name:   "negative stream write timeout",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET], stream_write_timeout: -1s}]",
			want:   "gateway.routes[0]: stream_write_timeout must not be negative",
		},
		{
			name:   "unknown route cors mode",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET], cors: {mode: magic}}]",
			want:   "gateway.routes[0]: unknown cors.mode \"magic\"",
		},
		{
			name:   "passthrough with forwarded cookies",
			routes: "[{prefix: /api, upstream: http://a, methods: [GET], forward_cookies: true, cors: {mode: passthrough}}]",
			want:   "gateway.routes[0]: cors.mode passthrough cannot be combined with forward_cookies",
		},
		{
			name:   "unsupported method",
			routes: "[{prefix: /api, upstream: http://a, methods: [get]}]",
			want:   "unsupported method \"get\"",
		},
		{
			name: "wildcard origin with credentials",
			cors: "{allow_origins: [\"*\"], allow_credentials: true}",
			want: "cannot be combined with allow_credentials",
		},
		{
			name: "invalid origin",
			cors: "{allow_origins: [\"https://app.example.com/path\"]}",
			want: "invalid CORS origin",
		},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			body := "gateway:\n"
			if tc.routes != "" {
				body += "  routes: " + tc.routes + "\n"
			}
			if tc.cors != "" {
				body += "  cors: " + tc.cors + "\n"
			}
			t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, body))
			_, err := Load()
			if err == nil {
				t.Fatal("Load() succeeded, want a validation error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadSiteGatewayValidationNamesTheSite(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa: { mode: local, local: { dir: dev } }
    gateway:
      routes:
        - { prefix: /api, upstream: "not a url", methods: [GET] }
`))
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with an invalid site route")
	}
	if !strings.Contains(err.Error(), "sites[0].gateway.routes[0]") {
		t.Errorf("error = %q, want the site route location", err)
	}
}

// TestCommittedConfigsLoad keeps config/config.yaml and config/dev.yaml valid.
func TestCommittedConfigsLoad(t *testing.T) {
	paths, err := filepath.Glob("../../config/*.yaml")
	if err != nil || len(paths) < 2 {
		t.Fatalf("committed configs not found: %v %v", paths, err)
	}
	for _, p := range paths {
		t.Setenv("GOSERVE_CONFIG", p)
		if _, err := Load(); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestLoadSiteSecurity(t *testing.T) {
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: cdn.example.com
    spa: { mode: local, local: { dir: dev } }
    security:
      headers: { Referrer-Policy: no-referrer }
      paths:
        - path: /preview.html
          set: { Content-Security-Policy: "frame-ancestors https://app.example.com" }
          remove: [X-Frame-Options]
`))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	p := cfg.Sites[0].Security.Paths[0]
	if p.Path != "/preview.html" || len(p.Remove) != 1 || len(p.Set) != 1 {
		t.Errorf("paths = %+v", cfg.Sites[0].Security.Paths)
	}
}

func TestLoadSiteSecurityInvalid(t *testing.T) {
	for name, sec := range map[string]string{
		"unknown header":       `headers: { Set-Cookie: x }`,
		"empty value":          `headers: { Referrer-Policy: "" }`,
		"empty path":           `paths: [{ set: { X-Frame-Options: DENY } }]`,
		"path and prefix":      `paths: [{ path: /a, prefix: /b, remove: [X-Frame-Options] }]`,
		"relative path":        `paths: [{ path: a, remove: [X-Frame-Options] }]`,
		"wildcard":             `paths: [{ prefix: "/a/*", remove: [X-Frame-Options] }]`,
		"prefix without slash": `paths: [{ prefix: /a, remove: [X-Frame-Options] }]`,
		"noop rule":            `paths: [{ path: /a }]`,
		"duplicate":            `paths: [{ path: /a, remove: [X-Frame-Options] }, { path: /a, remove: [Referrer-Policy] }]`,
		"unremovable header":   `paths: [{ path: /a, remove: [X-Content-Type-Options] }]`,
		"unsupported removal":  `paths: [{ path: /a, remove: [Set-Cookie] }]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, "sites:\n  - host: cdn.example.com\n    spa: { mode: local, local: { dir: dev } }\n    security: { "+sec+" }\n"))
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "sites[].security") {
				t.Errorf("Load() error = %v, want security validation error", err)
			}
		})
	}
}
