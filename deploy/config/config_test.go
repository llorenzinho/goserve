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
email:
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
	if cfg.SPA.Mode != SPAModeGCS {
		t.Errorf("spa mode = %q, want gcs", cfg.SPA.Mode)
	}
	if cfg.Email.Adapter != EmailAdapterResend {
		t.Errorf("email adapter = %q, want resend", cfg.Email.Adapter)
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
	t.Setenv("GOSERVE_DEPLOY_EMAIL_ADAPTER", "log")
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
	if cfg.Email.Adapter != EmailAdapterLog {
		t.Errorf("email adapter = %q, want log", cfg.Email.Adapter)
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

func TestLoadValidation(t *testing.T) {
	tt := []struct {
		name string
		body string
		want string
	}{
		{"missing project", "region: europe-west1\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "project is required"},
		{"missing from", "project: p\nregion: r\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "from is required"},
		{"missing region", "project: p\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "region is required"},
		{"bad spa mode", "project: p\nregion: r\nspa:\n  mode: ftp\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "failed oneof"},
		{"proxy without url", "project: p\nregion: r\nspa:\n  mode: proxy\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "spa.proxy_url is required"},
		{"bad email adapter", "project: p\nregion: r\nemail:\n  adapter: pigeon\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "failed oneof"},
		{"invalid email from", "project: p\nregion: r\nemail:\n  from: not-an-email\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "failed address"},
		{"resend without key", "project: p\nregion: r\nemail:\n  adapter: resend\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n", "secrets.resend_api_key is required"},
		{"missing cookie secret", "project: p\nregion: r\nemail:\n  from: no-reply@example.com\nsecrets:\n  resend_api_key: y\n", "secrets.cookie_secret is required"},
		{"invalid service name", "project: p\nregion: r\nservice:\n  name: UPPER_case\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "failed service_name"},
		{"max below min", "project: p\nregion: r\nservice:\n  min_instances: 3\n  max_instances: 2\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "failed gtefield"},
		{"invalid client ip source", "project: p\nregion: r\nusage:\n  client_ip_source: tcp\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "failed oneof"},
		{"missing image ref", "project: p\nregion: r\nimage:\n  ref: \"\"\nemail:\n  from: no-reply@example.com\nsecrets:\n  cookie_secret: x\n  resend_api_key: y\n", "image.ref is required"},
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
