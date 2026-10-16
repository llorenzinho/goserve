package sites

import (
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"goserve/internal/config"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, nil))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func testConfig(t *testing.T) config.Config {
	t.Helper()
	spa := config.SPAConfig{
		Mode:          config.SPAModeLocal,
		IndexDocument: "index.html",
		Local:         config.LocalConfig{Dir: t.TempDir()},
	}
	emailCfg := config.EmailConfig{Adapter: config.EmailAdapterLog, From: "a@example.com"}
	usage := config.UsageConfig{
		Strategy:                config.UsageStrategyIP,
		MaxSendsPerWindow:       10,
		MaxRecipientsPerRequest: 20,
		Window:                  time.Hour,
		CookieName:              "gs_id",
		CookieSecret:            "test-secret",
	}
	return config.Config{SPA: spa, Email: emailCfg, Usage: usage}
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
		{Host: "dge.ferroeacciaio.it", SPA: cfg.SPA, Email: cfg.Email},
		{Host: "b.example.com", SPA: cfg.SPA, Email: cfg.Email},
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
	cfg := testConfig(t)
	cfg.Sites = []config.SiteConfig{
		{
			Host:  "dge.ferroeacciaio.it",
			SPA:   cfg.SPA,
			Email: cfg.Email,
			Usage: config.SiteUsageConfig{
				MaxSendsPerWindow:       5,
				MaxRecipientsPerRequest: 3,
				Window:                  30 * time.Minute,
			},
		},
	}
	reg, err := Build(cfg, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reg.Close() }()

	site := reg.Resolve("dge.ferroeacciaio.it")
	if site == nil {
		t.Fatal("site not resolved")
	}
	res, err := site.Limiter.Usage(t.Context(), httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.Limit != 5 || res.Window != 30*time.Minute {
		t.Errorf("site usage = limit %d window %s, want 5/30m0s", res.Limit, res.Window)
	}
	if site.Limiter.MaxRecipientsPerRequest() != 3 {
		t.Errorf("max recipients = %d, want 3", site.Limiter.MaxRecipientsPerRequest())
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
