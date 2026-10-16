package app

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		SPA: config.SPAConfig{
			Mode:          config.SPAModeLocal,
			IndexDocument: "index.html",
			CacheTTL:      0,
			Local:         config.LocalConfig{Dir: dir},
		},
		Email: config.EmailConfig{
			Adapter: config.EmailAdapterLog,
			From:    "goserve <no-reply@example.com>",
		},
		Usage: config.UsageConfig{
			Strategy:                config.UsageStrategyIPAndCookie,
			MaxSendsPerWindow:       2,
			MaxRecipientsPerRequest: 10,
			Window:                  time.Hour,
			CookieName:              "gs_id",
			CookieSecret:            "test-secret-change-me",
			CookieTTL:               24 * time.Hour,
			CookieSecure:            false,
		},
	}
}

func newTestInjector(t *testing.T) *do.RootScope {
	t.Helper()
	cfg := testConfig(t)
	i := do.New()
	ProvideAll(i, cfg)
	return i
}

func TestEndToEndThroughRouter(t *testing.T) {
	t.Parallel()
	i := newTestInjector(t)
	mux := do.MustInvoke[*http.ServeMux](i)
	registry := do.MustInvoke[*sites.Registry](i)
	defer func() { _ = registry.Close() }()

	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := srv.Client()

	// Health.
	resp, err := client.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// SPA root serves the app.
	resp, err = client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "<html>di-spa</html>" {
		t.Errorf("index: status=%d body=%q", resp.StatusCode, body)
	}

	// First two emails succeed, the third is rate limited.
	send := func(c *http.Client, jar *cookieJar) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/email",
			bytes.NewBufferString(`{"to":["a@example.com"],"subject":"Hi","text":"body"}`))
		req.Header.Set("Content-Type", "application/json")
		for _, ck := range jar.cookies {
			req.AddCookie(ck)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		jar.cookies = append(jar.cookies, resp.Cookies()...)
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	jar := &cookieJar{}
	for i, want := range []int{http.StatusAccepted, http.StatusAccepted, http.StatusTooManyRequests} {
		if got := send(client, jar); got != want {
			t.Errorf("attempt %d status = %d, want %d", i+1, got, want)
		}
	}

	// Usage reflects the two successful sends.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/usage", nil)
	for _, ck := range jar.cookies {
		req.AddCookie(ck)
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	usageBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("usage status = %d", resp.StatusCode)
	}
	// Rate-limited attempts still count towards usage (they consumed budget),
	// so after two accepted sends and one blocked the usage shows 3 used.
	for _, want := range []string{`"used":3`, `"limit":2`, `"remaining":0`} {
		if !strings.Contains(string(usageBody), want) {
			t.Errorf("usage body missing %s: %s", want, usageBody)
		}
	}
}

type cookieJar struct {
	cookies []*http.Cookie
}

// TestMultiSiteRoutesByHost deploys two sites with separate SPA directories and
// rate-limit budgets, and verifies host-based routing plus per-site budgets.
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

	cfg := testConfig(t)
	cfg.Usage.CookieSecure = false
	cfg.Sites = []config.SiteConfig{
		{
			Host:  "a.example.com",
			SPA:   config.SPAConfig{Mode: config.SPAModeLocal, IndexDocument: "index.html", Local: config.LocalConfig{Dir: spaA}},
			Email: config.EmailConfig{Adapter: config.EmailAdapterLog, From: "a@example.com"},
			Usage: config.SiteUsageConfig{MaxSendsPerWindow: 1},
		},
		{
			Host:  "b.example.com",
			SPA:   config.SPAConfig{Mode: config.SPAModeLocal, IndexDocument: "index.html", Local: config.LocalConfig{Dir: spaB}},
			Email: config.EmailConfig{Adapter: config.EmailAdapterLog, From: "b@example.com"},
			Usage: config.SiteUsageConfig{MaxSendsPerWindow: 5},
		},
	}

	i := do.New()
	ProvideAll(i, cfg)
	mux := do.MustInvoke[*http.ServeMux](i)
	registry := do.MustInvoke[*sites.Registry](i)
	defer func() { _ = registry.Close() }()

	srv := httptest.NewServer(mux)
	defer srv.Close()

	get := func(host, path string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Host = host
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// Each host serves its own SPA.
	if code, body := get("a.example.com", "/"); code != http.StatusOK || body != "<html>site-a</html>" {
		t.Errorf("site a: status=%d body=%q", code, body)
	}
	if code, body := get("b.example.com", "/"); code != http.StatusOK || body != "<html>site-b</html>" {
		t.Errorf("site b: status=%d body=%q", code, body)
	}

	// Unknown host is rejected everywhere.
	if code, _ := get("unknown.example.com", "/"); code != http.StatusNotFound {
		t.Errorf("unknown host status = %d, want 404", code)
	}

	// Per-site rate limits: site a budget 1, site b budget 5. Same IP, same
	// cookie jar — budgets are independent per site.
	send := func(host string, jar *cookieJar) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/email",
			bytes.NewBufferString(`{"to":["x@example.com"],"subject":"Hi","text":"body"}`))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		for _, ck := range jar.cookies {
			req.AddCookie(ck)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		jar.cookies = append(jar.cookies, resp.Cookies()...)
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	jarA, jarB := &cookieJar{}, &cookieJar{}
	if code := send("a.example.com", jarA); code != http.StatusAccepted {
		t.Errorf("site a attempt 1 = %d, want 202", code)
	}
	if code := send("a.example.com", jarA); code != http.StatusTooManyRequests {
		t.Errorf("site a attempt 2 = %d, want 429 (budget 1)", code)
	}
	for i := 0; i < 4; i++ {
		if code := send("b.example.com", jarB); code != http.StatusAccepted {
			t.Errorf("site b attempt %d = %d, want 202 (budget 5)", i+1, code)
		}
	}
}
