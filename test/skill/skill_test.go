//go:build skill

// Package skill checks the goserve-spa skill templates against this gateway:
// the scaffold script renders them, and the generated gateway configurations
// (dev config and production site) must load with goserve's own config loader.
//
// Run with: go test -tags skill ./test/skill/  (task skill:smoke also builds the SPA)
package skill

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"goserve/internal/config"
)

func scaffoldScript(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "plugins", "goserve", "skills", "goserve-spa", "scripts", "scaffold.sh")
}

func scaffold(t *testing.T, args ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "app")
	cmd := exec.Command(scaffoldScript(t), append([]string{"--dir", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scaffold.sh %v: %v\n%s", args, err, out)
	}
	return dir
}

func load(t *testing.T, path string) config.Config {
	t.Helper()
	t.Setenv("GOSERVE_CONFIG", path)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load(%s): %v", path, err)
	}
	return cfg
}

// siteConfig wraps the production site snippet into a goserve config file.
func siteConfig(t *testing.T, dir string) string {
	t.Helper()
	snippet, err := os.ReadFile(filepath.Join(dir, "gateway", "site.prod.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, append([]byte("sites:\n"), snippet...), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func prefixes(routes []config.RouteConfig) []string {
	out := make([]string, 0, len(routes))
	for _, r := range routes {
		out = append(out, r.Prefix)
	}
	return out
}

func TestScaffoldWithBackend(t *testing.T) {
	dir := scaffold(t, "--name", "Shop", "--backend", "orders", "--site-host", "shop.example.com",
		"--guser-url", "https://guser-abc-ew.a.run.app", "--backend-url", "https://orders-abc-ew.a.run.app")

	dev := load(t, filepath.Join(dir, "gateway", "dev.yaml"))
	if got := strings.Join(prefixes(dev.Gateway.Routes), ","); got != "/api/guser,/api/orders" {
		t.Errorf("dev routes = %s", got)
	}
	if dev.SPA.Mode != config.SPAModeLocal || dev.SPA.Local.Dir != "/spa" || dev.SPA.CacheTTL != 0 {
		t.Errorf("dev spa = %+v, want local /spa without cache", dev.SPA)
	}
	for _, r := range dev.Gateway.Routes {
		if r.UpstreamAuth.Mode == config.UpstreamAuthGoogleIDToken {
			t.Errorf("dev route %s must not use upstream_auth (no IAM in compose)", r.Prefix)
		}
	}

	prod := load(t, siteConfig(t, dir))
	if len(prod.Sites) != 1 || prod.Sites[0].Host != "shop.example.com" {
		t.Fatalf("sites = %+v", prod.Sites)
	}
	site := prod.Sites[0]
	if site.SPA.Mode != config.SPAModeGCS || site.SPA.GCS.Prefix != "shop/latest/" {
		t.Errorf("prod spa = %+v", site.SPA)
	}
	if got := strings.Join(prefixes(site.Gateway.Routes), ","); got != "/api/guser,/api/orders" {
		t.Errorf("prod routes = %s, want the dev routes", got)
	}
	for _, r := range site.Gateway.Routes {
		if r.UpstreamAuth.Mode != config.UpstreamAuthGoogleIDToken || !r.Auth.Required {
			t.Errorf("prod route %s: upstream_auth=%q required=%v", r.Prefix, r.UpstreamAuth.Mode, r.Auth.Required)
		}
	}
	if site.Gateway.Routes[0].Upstream != "https://guser-abc-ew.a.run.app/guser/v1" {
		t.Errorf("guser upstream = %s", site.Gateway.Routes[0].Upstream)
	}

	if _, err := os.Stat(filepath.Join(dir, "src", "pages", "Items.tsx")); err != nil {
		t.Errorf("backend page missing: %v", err)
	}
}

func TestScaffoldWithoutBackend(t *testing.T) {
	dir := scaffold(t, "--name", "Plain App")

	dev := load(t, filepath.Join(dir, "gateway", "dev.yaml"))
	if got := strings.Join(prefixes(dev.Gateway.Routes), ","); got != "/api/guser" {
		t.Errorf("dev routes = %s", got)
	}
	prod := load(t, siteConfig(t, dir))
	if got := strings.Join(prefixes(prod.Sites[0].Gateway.Routes), ","); got != "/api/guser" {
		t.Errorf("prod routes = %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "src", "pages", "Items.tsx")); !os.IsNotExist(err) {
		t.Errorf("Items.tsx rendered without a backend (err=%v)", err)
	}
	for _, f := range []string{"docker-compose.yml", "Taskfile.yml", "src/App.tsx", "README.md"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "@backend") {
			t.Errorf("%s keeps @backend markers", f)
		}
		if f == "docker-compose.yml" && strings.Contains(string(b), "backend:") {
			t.Errorf("%s keeps the backend service without --backend", f)
		}
	}
}

func TestScaffoldRejectsBadInput(t *testing.T) {
	for _, args := range [][]string{
		{"--name", "Shop", "--slug", "Bad_Slug"},
		{"--name", "Shop", "--backend", "guser"},
		{"--name", "Shop", "--guser-url", "guser.internal"},
		{"--name", "Shop", "--site-host", "not a host"},
	} {
		cmd := exec.Command(scaffoldScript(t), append([]string{"--dir", filepath.Join(t.TempDir(), "x")}, args...)...)
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("scaffold.sh %v succeeded:\n%s", args, out)
		}
	}
}
