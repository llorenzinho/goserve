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
secrets:
  cookie_secret: test-secret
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
	if cfg.Usage.Strategy != UsageStrategyIP {
		t.Errorf("strategy = %q, want ip", cfg.Usage.Strategy)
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
	t.Setenv("GOSERVE_DEPLOY_IMAGE_REF", "europe-west1-docker.pkg.dev/my-gcp-project/goserve/goserve@sha256:defabc")
	t.Setenv("GOSERVE_DEPLOY_SECRETS_COOKIE_SECRET", "env-secret")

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
    gateway:
      routes:
        - prefix: /api/orders
          upstream: https://orders.internal
          methods: [GET]
          auth: { required: true }
    usage:
      max_requests_per_window: 50
`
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
	gw, _ := cfg.Sites[0]["gateway"].(map[string]any)
	if routes, _ := gw["routes"].([]any); len(routes) != 1 {
		t.Errorf("site gateway = %v, want 1 route", gw)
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
`
	_, err := Load(writeDeployConfig(t, body))
	if err == nil {
		t.Fatal("Load() succeeded with an invalid site hostname")
	}
	if !strings.Contains(err.Error(), "hostname") {
		t.Errorf("error = %q, want hostname message", err)
	}
}

func TestLoadSingleSiteGateway(t *testing.T) {
	body := `
project: p
region: r
image: { ref: r/p/i@sha256:x }
gateway:
  routes:
    - prefix: /api
      upstream: https://svc.internal
      methods: [GET]
      auth: { required: true }
`
	cfg, err := Load(writeDeployConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if routes, _ := cfg.Gateway["routes"].([]any); len(routes) != 1 {
		t.Errorf("gateway = %v, want 1 route", cfg.Gateway)
	}
}

func TestLoadCpuIdleAllows256Mi(t *testing.T) {
	body := "project: p\nregion: r\nimage: { ref: r/p/i@sha256:x }\nservice: { memory: 256Mi, cpu_idle: true }\nsecrets: { cookie_secret: x }\n"
	cfg, err := Load(writeDeployConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !cfg.Service.CPUIdle || cfg.Service.Memory != "256Mi" {
		t.Errorf("cpu_idle/memory = %v/%q, want true/256Mi", cfg.Service.CPUIdle, cfg.Service.Memory)
	}
}

func TestLoadPerSiteDomains(t *testing.T) {
	body := `
project: p
region: r
image: { ref: r/p/i@sha256:x }
sites:
  - host: dge.devskit.net
    domain: { enabled: true }
  - host: other.devskit.net
  - host: off.devskit.net
    domain: { enabled: false }
`
	cfg, err := Load(writeDeployConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	for i, want := range []bool{true, false, false} {
		if got := SiteDomainMapping(cfg.Sites[i]); got != want {
			t.Errorf("site %d domain mapping = %v, want %v", i, got, want)
		}
	}
}

func TestLoadRejectsGlobalDomains(t *testing.T) {
	body := "project: p\nregion: r\nimage: { ref: r/p/i@sha256:x }\ndomains: { enabled: true }\nsites:\n  - host: a.example.com\n"
	_, err := Load(writeDeployConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "sites[].domain.enabled") {
		t.Fatalf("Load() error = %v, want the migration hint", err)
	}
}

func TestLoadInvalidSiteDomain(t *testing.T) {
	for _, domain := range []string{"domain: true", "domain: { enabled: \"yes\" }"} {
		body := "project: p\nregion: r\nimage: { ref: r/p/i@sha256:x }\nsites:\n  - host: a.example.com\n    " + domain + "\n"
		_, err := Load(writeDeployConfig(t, body))
		if err == nil || !strings.Contains(err.Error(), "must be a block like { enabled: true }") {
			t.Errorf("%s: error = %v, want a site domain error", domain, err)
		}
	}
}

func TestLoadValidation(t *testing.T) {
	tt := []struct {
		name string
		body string
		want string
	}{
		{"missing project", "region: europe-west1\nsecrets: { cookie_secret: x }\n", "project is required"},
		{"missing region", "project: p\nsecrets: { cookie_secret: x }\n", "region is required"},
		{"bad spa mode", "project: p\nregion: r\nspa: { mode: ftp }\nsecrets: { cookie_secret: x }\n", "failed oneof"},
		{"proxy without url", "project: p\nregion: r\nspa: { mode: proxy }\nsecrets: { cookie_secret: x }\n", "spa.proxy_url is required"},
		{"missing cookie secret", "project: p\nregion: r\nusage: { strategy: ip-and-cookie }\n", "secrets.cookie_secret is required"},
		{"bad strategy", "project: p\nregion: r\nusage: { strategy: pigeon }\n", "failed oneof"},
		{"invalid service name", "project: p\nregion: r\nservice: { name: UPPER_case }\nsecrets: { cookie_secret: x }\n", "failed service_name"},
		{"max below min", "project: p\nregion: r\nservice: { min_instances: 3, max_instances: 2 }\nsecrets: { cookie_secret: x }\n", "failed gtefield"},
		{"memory below 512Mi with always-on cpu", "project: p\nregion: r\nservice: { memory: 256Mi, cpu_idle: false }\nsecrets: { cookie_secret: x }\n", "must be at least 512Mi"},
		{"invalid client ip source", "project: p\nregion: r\nusage: { client_ip_source: tcp }\nsecrets: { cookie_secret: x }\n", "failed oneof"},
		{"missing image ref", "project: p\nregion: r\nimage: { ref: \"\" }\nsecrets: { cookie_secret: x }\n", "image.ref is required"},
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

// TestCommittedConfigsLoad keeps the committed deployment configs valid.
func TestCommittedConfigsLoad(t *testing.T) {
	t.Setenv("GOSERVE_DEPLOY_IMAGE_REF", "r/p/i@sha256:x")
	paths, err := filepath.Glob("../configs/*.yaml")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no committed configs found (%v)", err)
	}
	for _, p := range paths {
		if _, err := Load(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}
