package sites

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"goserve/internal/config"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, nil))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func testConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>spa</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	spa := config.SPAConfig{
		Mode:          config.SPAModeLocal,
		IndexDocument: "index.html",
		Local:         config.LocalConfig{Dir: dir},
	}
	usage := config.UsageConfig{
		Strategy:             config.UsageStrategyIP,
		MaxRequestsPerWindow: 10,
		Window:               time.Hour,
		CookieName:           "gs_id",
		CookieSecret:         "test-secret",
	}
	return config.Config{SPA: spa, Usage: usage}
}

func TestBuildFallbackMatchesAnyHost(t *testing.T) {
	cfg := testConfig(t)
	reg, err := Build(cfg, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()

	for _, host := range []string{"", "anything.example.com", "dge.ferroeacciaio.it:8080"} {
		if reg.Resolve(host) == nil {
			t.Errorf("Resolve(%q) = nil, want fallback site", host)
		}
	}
}

func TestBuildSitesResolveAndRejectUnknown(t *testing.T) {
	cfg := testConfig(t)
	cfg.Sites = []config.SiteConfig{
		{Host: "dge.ferroeacciaio.it", SPA: cfg.SPA},
		{Host: "b.example.com", SPA: cfg.SPA},
	}
	reg, err := Build(cfg, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()

	if site := reg.Resolve("dge.ferroeacciaio.it"); site == nil || site.Host != "dge.ferroeacciaio.it" {
		t.Errorf("Resolve(dge...) = %+v", site)
	}
	if site := reg.Resolve("DGE.FERROEACCIAIO.IT:8080"); site == nil || site.Host != "dge.ferroeacciaio.it" {
		t.Errorf("Resolve with case+port = %+v", site)
	}
	if site := reg.Resolve("unknown.example.com"); site != nil {
		t.Errorf("Resolve(unknown) = %+v, want nil", site)
	}
}

func TestSiteEffectiveUsage(t *testing.T) {
	global := testConfig(t).Usage
	got := effectiveUsage(global, config.SiteUsageConfig{
		MaxRequestsPerWindow: 5,
		Window:               30 * time.Minute,
		ClientIPSource:       config.ClientIPSourceXFF,
	})
	if got.MaxRequestsPerWindow != 5 || got.Window != 30*time.Minute || got.ClientIPSource != config.ClientIPSourceXFF {
		t.Errorf("effective usage = %+v", got)
	}
	if got.CookieSecret != global.CookieSecret || got.Strategy != global.Strategy {
		t.Errorf("identity settings must stay global: %+v", got)
	}
	if same := effectiveUsage(global, config.SiteUsageConfig{}); same.MaxRequestsPerWindow != 10 || same.Window != time.Hour {
		t.Errorf("zero overrides changed usage: %+v", same)
	}
}

func TestSiteEngineRoutesGatewayAndFallsBackToSPA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "upstream "+r.URL.Path) //nolint:gosec // test upstream echoes the path
	}))
	defer upstream.Close()

	cfg := testConfig(t)
	cfg.Sites = []config.SiteConfig{{
		Host: "dge.ferroeacciaio.it",
		SPA:  cfg.SPA,
		Gateway: config.GatewayConfig{Routes: []config.RouteConfig{{
			Prefix:      "/api/orders",
			Upstream:    upstream.URL,
			StripPrefix: true,
			Methods:     []string{http.MethodGet},
		}}},
	}}
	reg, err := Build(cfg, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()
	if reg.Routes() != 1 {
		t.Errorf("Routes() = %d, want 1", reg.Routes())
	}

	root := gin.New()
	root.NoRoute(reg.Dispatch(testLogger()))

	do := func(method, host, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Host = host
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodGet, "dge.ferroeacciaio.it", "/api/orders/42"); rec.Code != http.StatusOK || rec.Body.String() != "upstream /42" {
		t.Errorf("gateway route: status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodDelete, "dge.ferroeacciaio.it", "/api/orders/42"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("disallowed method status = %d, want 405", rec.Code)
	}
	if rec := do(http.MethodGet, "dge.ferroeacciaio.it", "/dashboard"); rec.Code != http.StatusOK || rec.Body.String() != "<html>spa</html>" {
		t.Errorf("spa fallback: status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "unknown.example.com", "/"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown host status = %d, want 404", rec.Code)
	}
}

func TestBuildFailsOnInvalidGatewayRoute(t *testing.T) {
	cfg := testConfig(t)
	cfg.Gateway = config.GatewayConfig{Routes: []config.RouteConfig{{
		Prefix:   "/api",
		Upstream: "ftp://files.internal",
		Methods:  []string{http.MethodGet},
	}}}
	if _, err := Build(cfg, testLogger()); err == nil {
		t.Fatal("Build() succeeded with a non-http upstream")
	}
}

func TestHostFrom(t *testing.T) {
	tt := []struct {
		host string
		want string
	}{
		{"dge.ferroeacciaio.it", "dge.ferroeacciaio.it"},
		{"DGE.FERROEACCIAIO.IT.", "dge.ferroeacciaio.it"},
		{"dge.ferroeacciaio.it:8080", "dge.ferroeacciaio.it"},
		{"[::1]:8080", "[::1]"},
	}
	for _, tc := range tt {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = tc.host
		if got := HostFrom(r); got != tc.want {
			t.Errorf("HostFrom(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestSitePerPathSecurityHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()

	cfg := testConfig(t)
	cfg.Sites = []config.SiteConfig{{
		Host: "cdn.example.com",
		SPA:  cfg.SPA,
		Gateway: config.GatewayConfig{Routes: []config.RouteConfig{{
			Prefix: "/api", Upstream: upstream.URL, Methods: []string{http.MethodGet},
		}}},
		Security: config.SiteSecurityConfig{
			Headers: map[string]string{"Referrer-Policy": "no-referrer"},
			Paths: []config.PathSecurityConfig{{
				Path:   "/preview.html",
				Set:    map[string]string{"Content-Security-Policy": "frame-ancestors https://app.example.com"},
				Remove: []string{"X-Frame-Options"},
			}},
		},
	}}
	reg, err := Build(cfg, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()

	root := gin.New()
	// Stand-in for the global middleware.Security: DENY on every response.
	root.Use(func(c *gin.Context) { c.Header("X-Frame-Options", "DENY") })
	root.NoRoute(reg.Dispatch(testLogger()))

	for _, tc := range []struct {
		path    string
		xfo     string
		csp     string
		wantRef string
	}{
		{"/preview.html", "", "frame-ancestors https://app.example.com", "no-referrer"},
		{"/", "DENY", "", "no-referrer"},               // SPA index
		{"/deep/spa/route", "DENY", "", "no-referrer"}, // SPA fallback
		{"/api/x", "DENY", "", "no-referrer"},          // proxied route
		{"/preview.html/x", "DENY", "", "no-referrer"}, // exact match only
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Host = "cdn.example.com"
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		if got := rec.Header().Get("X-Frame-Options"); got != tc.xfo {
			t.Errorf("%s: X-Frame-Options = %q, want %q", tc.path, got, tc.xfo)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != tc.csp {
			t.Errorf("%s: CSP = %q, want %q", tc.path, got, tc.csp)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != tc.wantRef {
			t.Errorf("%s: Referrer-Policy = %q, want %q", tc.path, got, tc.wantRef)
		}
	}
}
