//go:build integration

// Package integration exercises the whole gateway end to end: the YAML config
// is loaded through config.Load, the full DI graph is built, and requests go
// over real TCP connections to a real gateway server that forwards to a real
// example-api service.
//
// Run with: go test -tags integration ./test/integration/  (task test:integration)
package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/samber/do/v2"

	"goserve/internal/app"
	"goserve/internal/config"
	"goserve/internal/exampleapi"
	"goserve/internal/sites"
)

const (
	// userToken is the only bearer token the example-api accepts.
	userToken = "integration-user-token"
	siteHost  = "shop.example.com"
	appOrigin = "https://app.example.com"
)

// stack is a running gateway in front of a running example-api.
type stack struct {
	gateway *httptest.Server
	client  *http.Client
}

// startStack writes the config file, loads it the way the server does and
// starts both servers.
func startStack(t *testing.T) *stack {
	t.Helper()
	upstream := httptest.NewServer(exampleapi.NewHandler(userToken))
	t.Cleanup(upstream.Close)

	// A port that refuses connections: an upstream that is down.
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()

	spaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(spaDir, "index.html"), []byte("<html>shop</html>"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfgFile := filepath.Join(t.TempDir(), "config.yaml")
	yaml := fmt.Sprintf(`
logger:
  level: error
usage:
  strategy: ip
  max_requests_per_window: 100
  window: 1m
sites:
  - host: %[1]s
    spa:
      mode: local
      local: { dir: %[2]q }
    gateway:
      cors:
        allow_origins: [%[3]q]
        allow_credentials: true
      routes:
        - prefix: /api/public
          upstream: %[4]s/v1/public
          strip_prefix: true
          methods: [GET]
          rate_limit: { enabled: true, max_requests_per_window: 3 }
        - prefix: /api/orders
          upstream: %[4]s/v1/orders
          strip_prefix: true
          methods: [GET, POST]
          max_body_bytes: 1024
          auth: { required: true }
        - prefix: /api/me
          upstream: %[4]s/v1/me
          strip_prefix: true
          methods: [GET]
          auth: { required: true }
        - prefix: /api/echo
          upstream: %[4]s/v1/echo
          strip_prefix: true
          methods: [GET, POST]
          forward_cookies: true
        - prefix: /api/down
          upstream: %[5]s
          methods: [GET]
`, siteHost, spaDir, appOrigin, upstream.URL, downURL)
	if err := os.WriteFile(cfgFile, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOSERVE_CONFIG", cfgFile)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	injector := do.New()
	app.ProvideAll(injector, cfg)
	engine := do.MustInvoke[*gin.Engine](injector)
	registry := do.MustInvoke[*sites.Registry](injector)
	t.Cleanup(func() { _ = registry.Close() })

	gw := httptest.NewServer(engine)
	t.Cleanup(gw.Close)
	return &stack{gateway: gw, client: gw.Client()}
}

type response struct {
	status int
	header http.Header
	body   string
}

func (r response) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.body), v); err != nil {
		t.Fatalf("decode %q: %v", r.body, err)
	}
}

func (s *stack) do(t *testing.T, method, path, body string, hdr map[string]string) response {
	t.Helper()
	req, err := http.NewRequest(method, s.gateway.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = siteHost
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, header: resp.Header, body: string(b)}
}

var bearer = map[string]string{"Authorization": "Bearer " + userToken}

func TestGatewayIntegration(t *testing.T) {
	s := startStack(t)

	t.Run("health and security headers", func(t *testing.T) {
		r := s.do(t, http.MethodGet, "/healthz", "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("status = %d", r.status)
		}
		for _, h := range []string{"Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "X-Request-Id"} {
			if r.header.Get(h) == "" {
				t.Errorf("missing %s", h)
			}
		}
	})

	t.Run("spa fallback", func(t *testing.T) {
		if r := s.do(t, http.MethodGet, "/products/42", "", nil); r.status != http.StatusOK || r.body != "<html>shop</html>" {
			t.Errorf("status=%d body=%q", r.status, r.body)
		}
	})

	t.Run("unknown host", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, s.gateway.URL+"/api/public/ping", nil)
		req.Host = "other.example.com"
		resp, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
	})

	t.Run("orders with the caller's token", func(t *testing.T) {
		if r := s.do(t, http.MethodGet, "/api/orders", "", nil); r.status != http.StatusUnauthorized {
			t.Errorf("without token status = %d, want 401 from the gateway", r.status)
		}

		r := s.do(t, http.MethodPost, "/api/orders", `{"item":"rebar","quantity":12}`, bearer)
		if r.status != http.StatusCreated {
			t.Fatalf("create status = %d body=%s", r.status, r.body)
		}
		var created exampleapi.Order
		r.json(t, &created)
		if r.header.Get("Server") != "" {
			t.Errorf("upstream Server header leaked: %q", r.header.Get("Server"))
		}

		r = s.do(t, http.MethodGet, fmt.Sprintf("/api/orders/%d", created.ID), "", bearer)
		var got exampleapi.Order
		r.json(t, &got)
		if r.status != http.StatusOK || got != created {
			t.Errorf("get: status=%d order=%+v, want %+v", r.status, got, created)
		}

		r = s.do(t, http.MethodGet, "/api/orders", "", bearer)
		if r.status != http.StatusOK || !strings.Contains(r.body, `"item":"rebar"`) {
			t.Errorf("list: status=%d body=%s", r.status, r.body)
		}
	})

	t.Run("upstream validates the token", func(t *testing.T) {
		// The gateway only checks presence: an invalid token gets through it
		// and is rejected by the upstream.
		r := s.do(t, http.MethodGet, "/api/orders", "", map[string]string{"Authorization": "Bearer forged"})
		if r.status != http.StatusUnauthorized || !strings.Contains(r.body, "invalid bearer token") {
			t.Errorf("status=%d body=%s, want the upstream 401", r.status, r.body)
		}
	})

	t.Run("bearer passthrough", func(t *testing.T) {
		r := s.do(t, http.MethodGet, "/api/me", "", bearer)
		if r.status != http.StatusOK || !strings.Contains(r.body, `"authenticated":true`) {
			t.Errorf("status=%d body=%s", r.status, r.body)
		}
	})

	t.Run("method not allowed", func(t *testing.T) {
		if r := s.do(t, http.MethodDelete, "/api/orders/1", "", bearer); r.status != http.StatusMethodNotAllowed {
			t.Errorf("status = %d, want 405", r.status)
		}
	})

	t.Run("body too large", func(t *testing.T) {
		big := `{"item":"` + strings.Repeat("x", 4096) + `","quantity":1}`
		if r := s.do(t, http.MethodPost, "/api/orders", big, bearer); r.status != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d, want 413", r.status)
		}
	})

	t.Run("forwarding hygiene", func(t *testing.T) {
		r := s.do(t, http.MethodPost, "/api/echo/x?a=1", "payload", map[string]string{
			"Authorization":    "Bearer user-token",
			"X-Forwarded-For":  "6.6.6.6",
			"X-Forwarded-Host": "evil.example.com",
			"X-Real-IP":        "6.6.6.6",
			"X-Request-ID":     "trace-42",
			"Cookie":           "session=abc; gs_id=gateway",
		})
		if r.status != http.StatusOK {
			t.Fatalf("status = %d body=%s", r.status, r.body)
		}
		var e exampleapi.Echo
		r.json(t, &e)
		checks := map[string][2]string{
			"path":             {e.Path, "/v1/echo/x"},
			"query":            {e.Query, "a=1"},
			"authorization":    {e.Authorization, "Bearer user-token"},
			"x_forwarded_for":  {e.XForwardedFor, "127.0.0.1"},
			"x_forwarded_host": {e.XForwardedHost, siteHost},
			"x_real_ip":        {e.XRealIP, ""},
			"request_id":       {e.RequestID, "trace-42"},
			"cookie":           {e.Cookie, "session=abc"},
		}
		for name, c := range checks {
			if c[0] != c[1] {
				t.Errorf("%s = %q, want %q", name, c[0], c[1])
			}
		}
		if e.BodySize != int64(len("payload")) {
			t.Errorf("body size = %d", e.BodySize)
		}
	})

	t.Run("path traversal", func(t *testing.T) {
		if r := s.do(t, http.MethodGet, "/api/public/%2e%2e/orders", "", nil); r.status != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", r.status)
		}
	})

	t.Run("cors", func(t *testing.T) {
		r := s.do(t, http.MethodOptions, "/api/orders", "", map[string]string{
			"Origin":                         appOrigin,
			"Access-Control-Request-Method":  "POST",
			"Access-Control-Request-Headers": "authorization,content-type",
		})
		if r.status != http.StatusNoContent ||
			r.header.Get("Access-Control-Allow-Origin") != appOrigin ||
			r.header.Get("Access-Control-Allow-Credentials") != "true" {
			t.Errorf("preflight: status=%d headers=%v", r.status, r.header)
		}
		if r := s.do(t, http.MethodGet, "/api/me", "", map[string]string{"Origin": "https://evil.example.com", "Authorization": "Bearer x"}); r.status != http.StatusForbidden {
			t.Errorf("foreign origin status = %d, want 403", r.status)
		}
	})

	t.Run("upstream down", func(t *testing.T) {
		r := s.do(t, http.MethodGet, "/api/down", "", nil)
		if r.status != http.StatusBadGateway || strings.Contains(r.body, "127.0.0.1") {
			t.Errorf("status=%d body=%s", r.status, r.body)
		}
	})

	// Last: it exhausts the public route's budget.
	t.Run("rate limit", func(t *testing.T) {
		for i := range 3 {
			if r := s.do(t, http.MethodGet, "/api/public/ping", "", nil); r.status != http.StatusOK {
				t.Fatalf("call %d status = %d body=%s", i+1, r.status, r.body)
			}
		}
		r := s.do(t, http.MethodGet, "/api/public/ping", "", nil)
		if r.status != http.StatusTooManyRequests || r.header.Get("Retry-After") == "" || r.header.Get("X-Ratelimit-Remaining") != "0" {
			t.Errorf("4th call: status=%d headers=%v", r.status, r.header)
		}
	})
}
