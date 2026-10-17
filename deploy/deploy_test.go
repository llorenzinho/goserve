package main

import (
	"strings"
	"testing"

	"goserve-deploy/config"
)

func TestRenderAppConfigInjectsSecrets(t *testing.T) {
	cfg := config.Config{
		Secrets: config.SecretsConfig{CookieSecret: "ck", ResendAPIKey: "rk"},
		Usage:   config.UsageConfig{ClientIPSource: config.ClientIPSourceXFF},
		Sites: []map[string]any{
			{
				"host": "dge.ferroeacciaio.it",
				"spa":  map[string]any{"mode": "gcs", "gcs": map[string]any{"bucket": "test"}},
				"notify": map[string]any{
					"channel": "email",
					"email": map[string]any{
						"adapter": "resend",
						"from":    "dge <no-reply@dge.ferroeacciaio.it>",
					},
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
		"api_key: rk",
		"cookie_secret: ck",
		"strategy: ip-and-cookie",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered config missing %q:\n%s", want, out)
		}
	}
	// Rendering must not mutate the loaded config.
	notify := cfg.Sites[0]["notify"].(map[string]any)
	email := notify["email"].(map[string]any)
	if _, ok := email["resend"]; ok {
		t.Errorf("input site mutated by render: %+v", email)
	}
}

func TestRenderAppConfigTelegram(t *testing.T) {
	cfg := config.Config{
		Secrets: config.SecretsConfig{CookieSecret: "ck", TelegramBotToken: "bot123"},
		Usage:   config.UsageConfig{ClientIPSource: config.ClientIPSourceXFF},
		Sites: []map[string]any{
			{
				"host":   "dge.ferroeacciaio.it",
				"spa":    map[string]any{"mode": "gcs", "gcs": map[string]any{"bucket": "test"}},
				"notify": map[string]any{"channel": "telegram", "telegram": map[string]any{"chat_ids": []string{"-100"}}},
			},
		},
	}
	out, err := renderAppConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "bot_token: bot123") {
		t.Errorf("rendered config missing telegram token:\n%s", out)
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

func TestSiteHosts(t *testing.T) {
	cfg := config.Config{Sites: []map[string]any{
		{"host": "a.example.com"},
		{"host": "b.example.com"},
		{"spa": map[string]any{"mode": "proxy"}},
	}}
	got := siteHosts(cfg)
	if len(got) != 2 || got[0] != "a.example.com" || got[1] != "b.example.com" {
		t.Errorf("siteHosts = %v, want [a.example.com b.example.com]", got)
	}
}

func TestResourceName(t *testing.T) {
	if got := resourceName("dge.devskit.net"); got != "dge-devskit-net" {
		t.Errorf("resourceName = %q, want dge-devskit-net", got)
	}
}
