package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDeployConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "deploy.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const minimalYAML = `
project: my-gcp-project
region: europe-west1
image:
  ref: europe-west1-docker.pkg.dev/my-gcp-project/goserve/goserve@sha256:abcdef
notify:
  channel: email
  email:
    adapter: resend
    from: "no-reply@example.com"
secrets:
  cookie_secret: test-secret
  resend_api_key: re_123
`

func TestLoadMinimal(t *testing.T) {
	cfg, err := Load(writeDeployConfig(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Project != "my-gcp-project" || cfg.Region != "europe-west1" {
		t.Errorf("project/region = %q/%q", cfg.Project, cfg.Region)
	}
	// Defaults fill in the rest.
	if cfg.Image.Ref != "europe-west1-docker.pkg.dev/my-gcp-project/goserve/goserve@sha256:abcdef" {
		t.Errorf("image.ref = %q", cfg.Image.Ref)
	}
	if cfg.Service.MaxInstances != 5 || cfg.Service.MinInstances != 0 {
		t.Errorf("instances = %d/%d, want 0/5", cfg.Service.MinInstances, cfg.Service.MaxInstances)
	}
	if !cfg.Service.CPUIdle {
		t.Error("service.cpu_idle = false, want default true (CPU only during requests)")
	}
	if cfg.SPA.Mode != SPAModeGCS {
		t.Errorf("spa mode = %q, want gcs", cfg.SPA.Mode)
	}
	if cfg.Notify.Channel != NotifyChannelEmail {
		t.Errorf("channel = %q, want email", cfg.Notify.Channel)
	}
	if cfg.Notify.Email.Adapter != EmailAdapterResend {
		t.Errorf("email adapter = %q, want resend", cfg.Notify.Email.Adapter)
	}
	if cfg.Usage.ClientIPSource != ClientIPSourceXFF {
		t.Errorf("client_ip_source = %q, want x_forwarded_for", cfg.Usage.ClientIPSource)
	}
	if cfg.Secrets.CookieSecret != "test-secret" {
		t.Errorf("cookie secret = %q", cfg.Secrets.CookieSecret)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	t.Setenv("GOSERVE_DEPLOY_REGION", "us-central1")
	t.Setenv("GOSERVE_DEPLOY_SERVICE_NAME", "acme-web")
	t.Setenv("GOSERVE_DEPLOY_SPA_MODE", "proxy")
	t.Setenv("GOSERVE_DEPLOY_SPA_PROXY_URL", "https://app.example.com")
	t.Setenv("GOSERVE_DEPLOY_NOTIFY_EMAIL_ADAPTER", "log")
	t.Setenv("GOSERVE_DEPLOY_IMAGE_REF", "europe-west1-docker.pkg.dev/my-gcp-project/goserve/goserve@sha256:defabc")
	t.Setenv("GOSERVE_DEPLOY_SECRETS_COOKIE_SECRET", "env-secret")
	t.Setenv("GOSERVE_DEPLOY_SECRETS_RESEND_API_KEY", "")

	cfg, err := Load(writeDeployConfig(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Region != "us-central1" {
		t.Errorf("region = %q, want env override us-central1", cfg.Region)
	}
	if cfg.Service.Name != "acme-web" {
		t.Errorf("service name = %q, want acme-web", cfg.Service.Name)
	}
	if cfg.SPA.Mode != SPAModeProxy || cfg.SPA.ProxyURL != "https://app.example.com" {
		t.Errorf("spa = %+v", cfg.SPA)
	}
	if cfg.Notify.Email.Adapter != EmailAdapterLog {
		t.Errorf("email adapter = %q, want log", cfg.Notify.Email.Adapter)
	}
	if cfg.Image.Ref != "europe-west1-docker.pkg.dev/my-gcp-project/goserve/goserve@sha256:defabc" {
		t.Errorf("image ref = %q, want env override", cfg.Image.Ref)
	}
	if cfg.Secrets.CookieSecret != "env-secret" {
		t.Errorf("cookie secret = %q, want env-secret", cfg.Secrets.CookieSecret)
	}
}

func TestLoadNoPath(t *testing.T) {
	if _, err := Load(""); err == nil {
		t.Fatal("Load() with no path and no env succeeded")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("Load() with a missing file succeeded")
	}
}

func TestLoadSitesMode(t *testing.T) {
	body := `
project: my-gcp-project
region: europe-west1
image:
  ref: europe-west1-docker.pkg.dev/my-gcp-project/goserve/goserve@sha256:abc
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
    usage:
      max_sends_per_window: 50
secrets:
  cookie_secret: x
  resend_api_key: re_123
`
	// email.from at the top level is NOT required in sites mode.
	cfg, err := Load(writeDeployConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if len(cfg.Sites) != 1 {
		t.Fatalf("sites = %+v, want 1 site", cfg.Sites)
	}
	if host, _ := cfg.Sites[0]["host"].(string); host != "dge.ferroeacciaio.it" {
		t.Errorf("host = %q", host)
	}
}

func TestLoadSitesInvalidHostname(t *testing.T) {
	body := `
project: p
region: r
image:
  ref: europe-west1-docker.pkg.dev/p/r/goserve@sha256:abc
sites:
  - host: "Not-A-Host!"
secrets:
  cookie_secret: x
  resend_api_key: y
`
	_, err := Load(writeDeployConfig(t, body))
	if err == nil {
		t.Fatal("Load() succeeded with an invalid site hostname")
	}
	if !strings.Contains(err.Error(), "hostname") {
		t.Errorf("error = %q, want hostname message", err)
	}
}

func TestLoadSitesResendNeedsKey(t *testing.T) {
	body := `
project: p
region: r
image:
  ref: europe-west1-docker.pkg.dev/p/r/goserve@sha256:abc
sites:
  - host: dge.ferroeacciaio.it
    notify: { channel: email, email: { adapter: resend } }
secrets:
  cookie_secret: x
`
	_, err := Load(writeDeployConfig(t, body))
	if err == nil {
		t.Fatal("Load() succeeded with a resend site but no api key")
	}
	if !strings.Contains(err.Error(), "secrets.resend_api_key is required") {
		t.Errorf("error = %q, want resend key message", err)
	}
}

func TestLoadCpuIdleAllows256Mi(t *testing.T) {
	body := "project: p\nregion: r\nimage: { ref: r/p/i@sha256:x }\nservice: { memory: 256Mi, cpu_idle: true }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n"
	cfg, err := Load(writeDeployConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !cfg.Service.CPUIdle || cfg.Service.Memory != "256Mi" {
		t.Errorf("cpu_idle/memory = %v/%q, want true/256Mi", cfg.Service.CPUIdle, cfg.Service.Memory)
	}
}

func TestLoadDomains(t *testing.T) {
	body := `
project: p
region: r
image: { ref: r/p/i@sha256:x }
domains: { enabled: true }
sites:
  - host: dge.devskit.net
    notify: { channel: log }
secrets: { cookie_secret: x }
`
	cfg, err := Load(writeDeployConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !cfg.Domains.Enabled {
		t.Error("domains.enabled = false, want true")
	}
}

func TestLoadDomainsNeedsSites(t *testing.T) {
	body := "project: p\nregion: r\nimage: { ref: r/p/i@sha256:x }\ndomains: { enabled: true }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n"
	_, err := Load(writeDeployConfig(t, body))
	if err == nil {
		t.Fatal("Load() succeeded with domains.enabled and no sites")
	}
	if !strings.Contains(err.Error(), "domains.enabled") {
		t.Errorf("error = %q, want mention of domains.enabled", err)
	}
}

func TestLoadValidation(t *testing.T) {
	tt := []struct {
		name string
		body string
		want string
	}{
		{"missing project", "region: europe-west1\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "project is required"},
		{"missing region", "project: p\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "region is required"},
		{"missing from", "project: p\nregion: r\nnotify: { channel: email, email: { adapter: resend } }\nsecrets: { cookie_secret: x, resend_api_key: y }\n", "from is required"},
		{"bad spa mode", "project: p\nregion: r\nspa: { mode: ftp }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "failed oneof"},
		{"proxy without url", "project: p\nregion: r\nspa: { mode: proxy }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "spa.proxy_url is required"},
		{"bad email adapter", "project: p\nregion: r\nnotify: { channel: email, email: { adapter: pigeon, from: a@b.c } }\nsecrets: { cookie_secret: x, resend_api_key: y }\n", "failed oneof"},
		{"invalid email from", "project: p\nregion: r\nnotify: { channel: email, email: { adapter: log, from: not-an-email } }\nsecrets: { cookie_secret: x }\n", "failed address"},
		{"resend without key", "project: p\nregion: r\nnotify: { channel: email, email: { adapter: resend, from: a@b.c } }\nsecrets: { cookie_secret: x }\n", "secrets.resend_api_key is required"},
		{"missing cookie secret", "project: p\nregion: r\nnotify: { channel: log }\nsecrets: { resend_api_key: y }\n", "secrets.cookie_secret is required"},
		{"invalid service name", "project: p\nregion: r\nservice: { name: UPPER_case }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "failed service_name"},
		{"max below min", "project: p\nregion: r\nservice: { min_instances: 3, max_instances: 2 }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "failed gtefield"},
		{"memory below 512Mi with always-on cpu", "project: p\nregion: r\nservice: { memory: 256Mi, cpu_idle: false }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "must be at least 512Mi"},
		{"invalid client ip source", "project: p\nregion: r\nusage: { client_ip_source: tcp }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "failed oneof"},
		{"missing image ref", "project: p\nregion: r\nimage: { ref: \"\" }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "image.ref is required"},
		{"domains without sites", "project: p\nregion: r\ndomains: { enabled: true }\nnotify: { channel: log }\nsecrets: { cookie_secret: x }\n", "domains.enabled requires a non-empty sites list"},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeDeployConfig(t, tc.body))
			if err == nil {
				t.Fatalf("Load() succeeded, want validation error (%s)", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want mention of %q", err, tc.want)
			}
		})
	}
}
