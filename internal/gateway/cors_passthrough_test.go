package gateway

import (
	"net/http"
	"testing"

	"goserve/internal/config"
)

// TestCORSPassthrough checks a passthrough route next to a default one: the
// upstream (which sets Access-Control-Allow-Origin: *) owns CORS on /pass,
// the site policy still governs /site.
func TestCORSPassthrough(t *testing.T) {
	up, upSrv := newUpstream(t)
	methods := []string{http.MethodGet, http.MethodPost}
	srv := newServer(t, config.GatewayConfig{
		CORS: config.CORSConfig{AllowOrigins: []string{"https://app.example.com"}},
		Routes: []config.RouteConfig{
			{Prefix: "/pass", Upstream: upSrv.URL, Methods: methods, Auth: config.RouteAuthConfig{Required: true}, CORS: config.RouteCORSConfig{Mode: config.CORSModePassthrough}},
			{Prefix: "/site", Upstream: upSrv.URL, Methods: methods},
		},
	}, testUsage())
	foreign := map[string]string{"Origin": "https://other.example.com", "Access-Control-Request-Method": "POST"}

	t.Run("preflight is forwarded without a token", func(t *testing.T) {
		resp, _ := send(t, srv, http.MethodOptions, "/pass/x", nil, foreign)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status = %d, want the upstream's 200", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("allow-origin = %q, want the upstream's *", got)
		}
		if r := up.request(); r == nil || r.Method != http.MethodOptions || r.URL.Path != "/pass/x" {
			t.Errorf("upstream saw %v, want OPTIONS /pass/x", r)
		}
	})

	t.Run("actual response keeps upstream CORS headers", func(t *testing.T) {
		resp, _ := send(t, srv, http.MethodGet, "/pass/x", nil, map[string]string{"Origin": "https://other.example.com", "Authorization": "Bearer t"})
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("status=%d allow-origin=%q, want 200 and the upstream's *", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
		}
		if resp.Header.Get("Server") != "" {
			t.Error("other upstream headers are still stripped")
		}
	})

	t.Run("bearer is still required on real requests", func(t *testing.T) {
		resp, _ := send(t, srv, http.MethodGet, "/pass/x", nil, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("default route keeps the site policy", func(t *testing.T) {
		resp, _ := send(t, srv, http.MethodGet, "/site/x", nil, map[string]string{"Origin": "https://other.example.com"})
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("foreign origin status = %d, want 403", resp.StatusCode)
		}
		resp, _ = send(t, srv, http.MethodOptions, "/site/x", nil, map[string]string{"Origin": "https://app.example.com", "Access-Control-Request-Method": "POST"})
		if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "https://app.example.com" {
			t.Errorf("preflight status=%d allow-origin=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
		}
		resp, _ = send(t, srv, http.MethodGet, "/site/x", nil, map[string]string{"Origin": "https://app.example.com"})
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
			t.Errorf("allow-origin = %q, want the site policy's origin (upstream * stripped)", got)
		}
	})
}
