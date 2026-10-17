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
	// The default strategy is ip-and-cookie, which requires a cookie secret
	// (fail-fast). Tests opt into one explicitly.
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Notify.Channel != NotifyChannelLog {
		t.Errorf("default channel = %q, want %q", cfg.Notify.Channel, NotifyChannelLog)
	}
	if cfg.Notify.Email.Adapter != EmailAdapterLog {
		t.Errorf("default email adapter = %q, want %q", cfg.Notify.Email.Adapter, EmailAdapterLog)
	}
	if cfg.SPA.Mode != SPAModeLocal {
		t.Errorf("default spa mode = %q, want %q", cfg.SPA.Mode, SPAModeLocal)
	}
	if cfg.Server.Port != 8080 {
		t.Errorf("default port = %d, want 8080", cfg.Server.Port)
	}
	if cfg.Usage.MaxSendsPerWindow != 5 {
		t.Errorf("default max sends = %d, want 5", cfg.Usage.MaxSendsPerWindow)
	}
	if cfg.Usage.Window != time.Hour {
		t.Errorf("default window = %s, want 1h", cfg.Usage.Window)
	}
	if cfg.Usage.Strategy != UsageStrategyIPAndCookie {
		t.Errorf("default strategy = %q, want ip-and-cookie", cfg.Usage.Strategy)
	}
	if cfg.Usage.MaxRecipientsPerRequest != 10 {
		t.Errorf("default max recipients per request = %d, want 10", cfg.Usage.MaxRecipientsPerRequest)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	t.Setenv("GOSERVE_NOTIFY_CHANNEL", "email")
	t.Setenv("GOSERVE_NOTIFY_EMAIL_ADAPTER", "smtp")
	t.Setenv("GOSERVE_NOTIFY_EMAIL_SMTP_HOST", "mailpit")
	t.Setenv("GOSERVE_NOTIFY_EMAIL_SMTP_PORT", "2525")
	t.Setenv("GOSERVE_SPA_MODE", "s3")
	t.Setenv("GOSERVE_SPA_S3_BUCKET", "spa-assets")
	t.Setenv("GOSERVE_USAGE_MAX_SENDS_PER_WINDOW", "12")
	t.Setenv("GOSERVE_USAGE_WINDOW", "5m")
	t.Setenv("GOSERVE_USAGE_COOKIE_SECURE", "false")
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Notify.Channel != NotifyChannelEmail {
		t.Errorf("channel = %q, want email", cfg.Notify.Channel)
	}
	if cfg.Notify.Email.Adapter != EmailAdapterSMTP {
		t.Errorf("adapter = %q, want smtp", cfg.Notify.Email.Adapter)
	}
	if cfg.Notify.Email.SMTP.Host != "mailpit" {
		t.Errorf("smtp host = %q, want mailpit", cfg.Notify.Email.SMTP.Host)
	}
	if cfg.Notify.Email.SMTP.Port != 2525 {
		t.Errorf("smtp port = %d, want 2525", cfg.Notify.Email.SMTP.Port)
	}
	if cfg.SPA.Mode != SPAModeS3 || cfg.SPA.S3.Bucket != "spa-assets" {
		t.Errorf("spa = %+v, want s3/spa-assets", cfg.SPA)
	}
	if cfg.Usage.MaxSendsPerWindow != 12 {
		t.Errorf("max sends = %d, want 12", cfg.Usage.MaxSendsPerWindow)
	}
	if cfg.Usage.Window != 5*time.Minute {
		t.Errorf("window = %s, want 5m", cfg.Usage.Window)
	}
	if cfg.Usage.CookieSecure {
		t.Error("cookie_secure = true, want false")
	}
}

func TestLoadInvalidAdapter(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_NOTIFY_CHANNEL", "email")
	t.Setenv("GOSERVE_NOTIFY_EMAIL_ADAPTER", "smoke-signals")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error for unknown adapter")
	}
	if !strings.Contains(err.Error(), "unknown email.adapter") {
		t.Errorf("error = %q, want mention of unknown adapter", err)
	}
}

func TestLoadS3WithoutBucketFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_SPA_MODE", "s3")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when s3 bucket missing")
	}
}

func TestLoadProxyMode(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_SPA_MODE", "proxy")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when proxy url missing")
	}
	if !strings.Contains(err.Error(), "spa.proxy.url is required") {
		t.Errorf("error = %q, want proxy url required message", err)
	}
}

func TestLoadResendRequiresAPIKey(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_NOTIFY_CHANNEL", "email")
	t.Setenv("GOSERVE_NOTIFY_EMAIL_ADAPTER", "resend")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when resend api key missing")
	}
	if !strings.Contains(err.Error(), "email.resend.api_key is required") {
		t.Errorf("error = %q, want resend api key required message", err)
	}
}

func TestLoadTelegramRequiresToken(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_NOTIFY_CHANNEL", "telegram")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when telegram bot_token missing")
	}
	if !strings.Contains(err.Error(), "telegram.bot_token is required") {
		t.Errorf("error = %q, want telegram token message", err)
	}
}

func TestLoadWhatsAppRequiresToken(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_NOTIFY_CHANNEL", "whatsapp")
	t.Setenv("GOSERVE_NOTIFY_WHATSAPP_PHONE_NUMBER_ID", "123")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded, want error when whatsapp token missing")
	}
	if !strings.Contains(err.Error(), "whatsapp.token is required") {
		t.Errorf("error = %q, want whatsapp token message", err)
	}
}

func TestLoadCookieStrategyRequiresSecret(t *testing.T) {
	// Default strategy is ip-and-cookie; without a secret Load must fail fast.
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with an unknown strategy")
	}
	if !strings.Contains(err.Error(), "unknown usage.strategy") {
		t.Errorf("error = %q, want unknown strategy message", err)
	}
}

func TestLoadInvalidTrustedProxyFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_USAGE_TRUSTED_PROXIES", "10.0.0.0/8,203.0.113.4")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if len(cfg.Usage.TrustedProxies) != 2 {
		t.Errorf("trusted proxies = %v, want 2 entries", cfg.Usage.TrustedProxies)
	}
}

func TestLoadZeroMaxRecipientsFails(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_USAGE_MAX_RECIPIENTS_PER_REQUEST", "0")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with max_recipients_per_request = 0")
	}
}

func TestCloudRunPortEnv(t *testing.T) {
	// Cloud Run injects PORT; without an explicit GOSERVE_SERVER_PORT it wins.
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa:
      mode: gcs
      gcs:
        bucket: test
    notify:
      channel: email
      email:
        adapter: resend
        from: "dge <no-reply@dge.ferroeacciaio.it>"
        resend:
          api_key: re_123
    usage:
      max_sends_per_window: 50
      max_recipients_per_request: 10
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
	if site.Notify.Channel != NotifyChannelEmail {
		t.Errorf("channel = %q", site.Notify.Channel)
	}
	if site.Notify.Email.From != "dge <no-reply@dge.ferroeacciaio.it>" || site.Notify.Email.Resend.APIKey != "re_123" {
		t.Errorf("email = %+v", site.Notify.Email)
	}
	if site.Usage.MaxSendsPerWindow != 50 || site.Usage.MaxRecipientsPerRequest != 10 || site.Usage.Window != 30*time.Minute {
		t.Errorf("usage = %+v", site.Usage)
	}
}

func TestLoadSitesInvalidHostname(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: "Not-A-Host!"
    spa: { mode: local, local: { dir: dev } }
    notify: { channel: log }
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa: { mode: local, local: { dir: dev } }
    notify: { channel: log }
  - host: dge.ferroeacciaio.it
    spa: { mode: local, local: { dir: dev } }
    notify: { channel: log }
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
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa: { mode: gcs }
    notify: { channel: log }
`))
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with a gcs site without a bucket")
	}
	if !strings.Contains(err.Error(), "gcs.bucket") {
		t.Errorf("error = %q, want gcs bucket message", err)
	}
}

func TestLoadSitesResendRequiresKey(t *testing.T) {
	t.Setenv("GOSERVE_USAGE_COOKIE_SECRET", "test-secret")
	t.Setenv("GOSERVE_CONFIG", writeConfigFile(t, `
sites:
  - host: dge.ferroeacciaio.it
    spa: { mode: gcs, gcs: { bucket: test } }
    notify: { channel: email, email: { adapter: resend, from: "a@b.c" } }
`))
	_, err := Load()
	if err == nil {
		t.Fatal("Load() succeeded with a resend site without an api key")
	}
	if !strings.Contains(err.Error(), "resend.api_key") {
		t.Errorf("error = %q, want resend api key message", err)
	}
}
