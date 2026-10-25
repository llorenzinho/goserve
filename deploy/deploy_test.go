package main

import (
	"strings"
	"testing"

	"goserve-deploy/config"
)

func TestRenderAppConfigSites(t *testing.T) {
	cfg := config.Config{
		Secrets: config.SecretsConfig{CookieSecret: "ck"},
		Usage:   config.UsageConfig{Strategy: "ip-and-cookie", ClientIPSource: config.ClientIPSourceXFF},
		Gateway: map[string]any{"routes": []any{map[string]any{"prefix": "/ignored"}}},
		Sites: []map[string]any{
			{
				"host":   "dge.ferroeacciaio.it",
				"domain": map[string]any{"enabled": true},
				"spa":    map[string]any{"mode": "gcs", "gcs": map[string]any{"bucket": "test"}},
				"gateway": map[string]any{
					"routes": []any{map[string]any{
						"prefix":   "/api/orders",
						"upstream": "https://orders.internal",
						"methods":  []any{"GET"},
						"auth":     map[string]any{"required": true},
					}},
				},
			},
		},
	}
	out, err := renderAppConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"host: dge.ferroeacciaio.it",
		"bucket: test",
		"prefix: /api/orders",
		"required: true",
		"cookie_secret: ck",
		"strategy: ip-and-cookie",
		"client_ip_source: x_forwarded_for",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered config missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "/ignored") {
		t.Errorf("single-site gateway rendered in sites mode:\n%s", out)
	}
	if strings.Contains(out, "domain:") {
		t.Errorf("deploy-only domain key rendered into the app config:\n%s", out)
	}
	if _, ok := cfg.Sites[0]["domain"]; !ok {
		t.Error("render mutated the input site")
	}
}

func TestRenderAppConfigSingleSiteGateway(t *testing.T) {
	cfg := config.Config{
		Usage:   config.UsageConfig{Strategy: "ip", ClientIPSource: config.ClientIPSourceXFF},
		Gateway: map[string]any{"routes": []any{map[string]any{"prefix": "/api/public"}}},
	}
	out, err := renderAppConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "prefix: /api/public") || strings.Contains(out, "sites:") {
		t.Errorf("rendered config:\n%s", out)
	}
	if strings.Contains(out, "cookie_secret") {
		t.Errorf("empty cookie secret rendered:\n%s", out)
	}
}

func TestSiteBuckets(t *testing.T) {
	cfg := config.Config{Sites: []map[string]any{
		{"host": "a.example.com", "spa": map[string]any{"mode": "gcs", "gcs": map[string]any{"bucket": "bucket-a"}}},
		{"host": "b.example.com", "spa": map[string]any{"mode": "gcs", "gcs": map[string]any{"bucket": "bucket-b"}}},
		{"host": "c.example.com", "spa": map[string]any{"mode": "gcs", "gcs": map[string]any{"bucket": "bucket-a"}}},
		{"host": "d.example.com", "spa": map[string]any{"mode": "proxy"}},
	}}
	got := siteBuckets(cfg)
	if len(got) != 2 || got[0] != "bucket-a" || got[1] != "bucket-b" {
		t.Errorf("siteBuckets = %v, want [bucket-a bucket-b]", got)
	}
}

func TestMappedHosts(t *testing.T) {
	on := map[string]any{"enabled": true}
	cfg := config.Config{Sites: []map[string]any{
		{"host": "a.example.com", "domain": on},
		{"host": "b.example.com"},
		{"host": "c.example.com", "domain": map[string]any{"enabled": false}},
		{"host": "d.example.com", "domain": on},
		{"domain": on, "spa": map[string]any{"mode": "proxy"}},
	}}
	got := mappedHosts(cfg)
	if len(got) != 2 || got[0] != "a.example.com" || got[1] != "d.example.com" {
		t.Errorf("mappedHosts = %v, want [a.example.com d.example.com]", got)
	}
}

func TestResourceName(t *testing.T) {
	if got := resourceName("dge.devskit.net"); got != "dge-devskit-net" {
		t.Errorf("resourceName = %q, want dge-devskit-net", got)
	}
}
