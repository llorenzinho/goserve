package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/samber/do/v2"

	"goserve/internal/config"
	"goserve/internal/sites"
)

// testConfig builds a fully valid configuration with a temporary SPA dir.
func testConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>di-spa</html>"), 0o600); err != nil {
		t.Fatal(err)
	}

	return config.Config{
		Server: config.ServerConfig{Port: 8080, ShutdownTimeout: 5 * time.Second},
		Logger: config.LoggerConfig{Level: "error", Format: "json"},
		Security: config.SecurityConfig{
			HSTSMaxAge:              365 * 24 * time.Hour,
			FrameOptions:            "DENY",
			ReferrerPolicy:          "strict-origin-when-cross-origin",
			PermissionsPolicy:       "camera=()",
			CrossOriginOpenerPolicy: "same-origin",
		},
		SPA: config.SPAConfig{
			Mode:          config.SPAModeLocal,
			IndexDocument: "index.html",
			CacheTTL:      0,
			Local:         config.LocalConfig{Dir: dir},
		},
		Usage: config.UsageConfig{
			Strategy:             config.UsageStrategyIPAndCookie,
			MaxRequestsPerWindow: 2,
			Window:               time.Hour,
			CookieName:           "gs_id",
			CookieSecret:         "test-secret-change-me",
			CookieTTL:            24 * time.Hour,
			CookieSecure:         false,
		},
	}
}

// newUpstream records the last request it received and echoes its path.
func newUpstream(t *testing.T) (*httptest.Server, *http.Request) {
	t.Helper()
	var last http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = *r.Clone(r.Context())
		w.Header().Set("Server", "internal/1.0")
		_, _ = io.WriteString(w, "upstream "+r.URL.Path) //nolint:gosec // test upstream echoes the path
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

type cookieJar struct {
	cookies []*http.Cookie
}

func TestEndToEndThroughRouter(t *testing.T) {
	t.Parallel()
	upstream, _ := newUpstream(t)

	cfg := testConfig(t)
	cfg.Gateway = config.GatewayConfig{
		CORS: config.CORSConfig{AllowOrigins: []string{"https://app.example.com"}, AllowHeaders: []string{"Authorization"}},
		Routes: []config.RouteConfig{{
			Prefix:      "/api/orders",
			Upstream:    upstream.URL,
			StripPrefix: true,
			Methods:     []string{http.MethodGet, http.MethodPost},
			Auth:        config.RouteAuthConfig{Required: true},
			RateLimit:   config.RouteRateLimitConfig{Enabled: true},
		}},
	}
	i := do.New()
	ProvideAll(i, cfg)
	engine := do.MustInvoke[*gin.Engine](i)
	registry := do.MustInvoke[*sites.Registry](i)
	defer func() { _ = registry.Close() }()

	srv := httptest.NewServer(engine)
	defer srv.Close()
	client := srv.Client()

	do := func(method, path string, hdr map[string]string, jar *cookieJar) (*http.Response, string) {
		req, _ := http.NewRequest(method, srv.URL+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		if jar != nil {
			for _, ck := range jar.cookies {
				req.AddCookie(ck)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if jar != nil {
			jar.cookies = append(jar.cookies, resp.Cookies()...)
		}
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}

	// Health.
	if resp, _ := do(http.MethodGet, "/healthz", nil, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("healthz = %d", resp.StatusCode)
	}

	// SPA root serves the app, with the security headers.
	resp, body := do(http.MethodGet, "/", nil, nil)
	if resp.StatusCode != http.StatusOK || body != "<html>di-spa</html>" {
		t.Errorf("index: status=%d body=%q", resp.StatusCode, body)
	}
	for h, want := range map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"X-Frame-Options":            "DENY",
		"Referrer-Policy":            "strict-origin-when-cross-origin",
		"Permissions-Policy":         "camera=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := resp.Header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Error("missing X-Request-ID")
	}

	// Protected route without a token.
	if resp, _ := do(http.MethodGet, "/api/orders/1", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token status = %d, want 401", resp.StatusCode)
	}

	// CORS preflight answered locally.
	resp, _ = do(http.MethodOptions, "/api/orders/1", map[string]string{
		"Origin":                        "https://app.example.com",
		"Access-Control-Request-Method": "POST",
	}, nil)
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Errorf("preflight: status=%d allow-origin=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}

	// Path traversal rejected before routing.
	if resp, _ := do(http.MethodGet, "/api/orders/%2e%2e/admin", nil, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("traversal status = %d, want 400", resp.StatusCode)
	}

	// Budget 2: two forwarded calls, the third is rate limited.
	jar := &cookieJar{}
	auth := map[string]string{"Authorization": "Bearer t0k"}
	for n, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		resp, body := do(http.MethodGet, "/api/orders/42", auth, jar)
		if resp.StatusCode != want {
			t.Errorf("attempt %d status = %d, want %d", n+1, resp.StatusCode, want)
		}
		if want == http.StatusOK {
			if body != "upstream /42" {
				t.Errorf("attempt %d body = %q", n+1, body)
			}
			if resp.Header.Get("Server") != "" {
				t.Errorf("upstream Server header leaked: %q", resp.Header.Get("Server"))
			}
		}
	}
}

// TestMultiSiteRoutesByHost deploys two sites with separate SPA directories,
// gateway routes and rate-limit budgets, and verifies host-based routing plus
// per-site budgets.
func TestMultiSiteRoutesByHost(t *testing.T) {
	t.Parallel()
	spaA := t.TempDir()
	spaB := t.TempDir()
	if err := os.WriteFile(filepath.Join(spaA, "index.html"), []byte("<html>site-a</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spaB, "index.html"), []byte("<html>site-b</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	upstream, _ := newUpstream(t)
	route := func() config.GatewayConfig {
		return config.GatewayConfig{Routes: []config.RouteConfig{{
			Prefix:    "/api",
			Upstream:  upstream.URL,
			Methods:   []string{http.MethodPost},
			RateLimit: config.RouteRateLimitConfig{Enabled: true},
		}}}
	}

	cfg := testConfig(t)
	cfg.Usage.Strategy = config.UsageStrategyIP
	cfg.Sites = []config.SiteConfig{
		{
			Host:    "a.example.com",
			SPA:     config.SPAConfig{Mode: config.SPAModeLocal, IndexDocument: "index.html", Local: config.LocalConfig{Dir: spaA}},
			Gateway: route(),
			Usage:   config.SiteUsageConfig{MaxRequestsPerWindow: 1},
		},
		{
			Host:    "b.example.com",
			SPA:     config.SPAConfig{Mode: config.SPAModeLocal, IndexDocument: "index.html", Local: config.LocalConfig{Dir: spaB}},
			Gateway: route(),
			Usage:   config.SiteUsageConfig{MaxRequestsPerWindow: 5},
		},
	}

	i := do.New()
	ProvideAll(i, cfg)
	engine := do.MustInvoke[*gin.Engine](i)
	registry := do.MustInvoke[*sites.Registry](i)
	defer func() { _ = registry.Close() }()

	srv := httptest.NewServer(engine)
	defer srv.Close()

	call := func(method, host, path string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader("{}"))
		req.Host = host
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// Each host serves its own SPA.
	if code, body := call(http.MethodGet, "a.example.com", "/"); code != http.StatusOK || body != "<html>site-a</html>" {
		t.Errorf("site a: status=%d body=%q", code, body)
	}
	if code, body := call(http.MethodGet, "b.example.com", "/"); code != http.StatusOK || body != "<html>site-b</html>" {
		t.Errorf("site b: status=%d body=%q", code, body)
	}

	// Unknown host is rejected everywhere.
	if code, _ := call(http.MethodGet, "unknown.example.com", "/"); code != http.StatusNotFound {
		t.Errorf("unknown host status = %d, want 404", code)
	}

	// Per-site rate limits: site a budget 1, site b budget 5. Same IP —
	// budgets are independent per site.
	if code, _ := call(http.MethodPost, "a.example.com", "/api/x"); code != http.StatusOK {
		t.Errorf("site a attempt 1 = %d, want 200", code)
	}
	if code, _ := call(http.MethodPost, "a.example.com", "/api/x"); code != http.StatusTooManyRequests {
		t.Errorf("site a attempt 2 = %d, want 429 (budget 1)", code)
	}
	for n := range 4 {
		if code, _ := call(http.MethodPost, "b.example.com", "/api/x"); code != http.StatusOK {
			t.Errorf("site b attempt %d = %d, want 200 (budget 5)", n+1, code)
		}
	}
}
