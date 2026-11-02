package gateway

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"goserve/internal/config"
	"goserve/internal/middleware"
)

func init() { gin.SetMode(gin.TestMode) }

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(discard{}, nil)) }

func testUsage() config.UsageConfig {
	return config.UsageConfig{
		Strategy:             config.UsageStrategyIP,
		MaxRequestsPerWindow: 100,
		Window:               time.Hour,
		CookieName:           "gs_id",
		ClientIPSource:       config.ClientIPSourceRemote,
	}
}

// recorder is an upstream that remembers the last request it received.
type recorder struct {
	mu   sync.Mutex
	last *http.Request
	body string
}

func (u *recorder) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.last, u.body = r.Clone(r.Context()), string(b)
	u.mu.Unlock()
	w.Header().Set("Server", "internal/1.0")
	w.Header().Set("X-Powered-By", "php")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("X-Upstream", "yes")
	_, _ = io.WriteString(w, "ok "+r.URL.Path) //nolint:gosec // test upstream echoes the path
}

func (u *recorder) request() *http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.last
}

// newServer builds a gateway engine (with the root middleware that matters
// here) in front of a real HTTP server, as in production.
func newServer(t *testing.T, cfg config.GatewayConfig, usage config.UsageConfig, opts ...Option) *httptest.Server {
	t.Helper()
	gw, err := Build(cfg, usage, testLogger(), opts...)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })
	engine := gin.New()
	engine.HandleMethodNotAllowed = true
	engine.Use(middleware.RequestID(), middleware.PathGuard())
	gw.Register(engine)
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	return srv
}

func newUpstream(t *testing.T) (*recorder, *httptest.Server) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	t.Cleanup(srv.Close)
	return rec, srv
}

func send(t *testing.T, srv *httptest.Server, method, path string, body io.Reader, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestPrefixMatchingAndStrip(t *testing.T) {
	up, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/api/orders", Upstream: upSrv.URL + "/v1", StripPrefix: true, Methods: []string{http.MethodGet}},
		{Prefix: "/api/users", Upstream: upSrv.URL, Methods: []string{http.MethodGet}},
	}}, testUsage())

	for path, want := range map[string]string{
		"/api/orders":      "ok /v1",
		"/api/orders/42":   "ok /v1/42",
		"/api/orders/42/x": "ok /v1/42/x",
		"/api/users/7":     "ok /api/users/7",
	} {
		resp, body := send(t, srv, http.MethodGet, path, nil, nil)
		if resp.StatusCode != http.StatusOK || body != want {
			t.Errorf("GET %s: status=%d body=%q, want %q", path, resp.StatusCode, body, want)
		}
	}
	send(t, srv, http.MethodGet, "/api/users?q=a%20b", nil, nil)
	if got := up.request().URL.RawQuery; got != "q=a%20b" {
		t.Errorf("query = %q, want it forwarded", got)
	}

	// A sibling path that merely shares the prefix string does not match.
	if resp, _ := send(t, srv, http.MethodGet, "/api/ordersx", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("/api/ordersx status = %d, want 404", resp.StatusCode)
	}
}

func TestJoinPath(t *testing.T) {
	for _, tc := range []struct{ base, path, want string }{
		{"", "", "/"},
		{"", "/x", "/x"},
		{"/", "", "/"},
		{"/v1", "", "/v1"},
		{"/v1/", "", "/v1"},
		{"/v1", "/x", "/v1/x"},
		{"/v1/", "/x/", "/v1/x/"},
	} {
		if got := joinPath(tc.base, tc.path); got != tc.want {
			t.Errorf("joinPath(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	_, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/api", Upstream: upSrv.URL, Methods: []string{http.MethodGet}},
	}}, testUsage())
	if resp, _ := send(t, srv, http.MethodDelete, "/api/x", nil, nil); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("DELETE status = %d, want 405", resp.StatusCode)
	}
	// OPTIONS is answered locally, never forwarded.
	if resp, body := send(t, srv, http.MethodOptions, "/api/x", nil, nil); resp.StatusCode != http.StatusNoContent || body != "" {
		t.Errorf("OPTIONS status = %d body=%q, want empty 204", resp.StatusCode, body)
	}
}

func TestPublicAndProtectedRoutes(t *testing.T) {
	_, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/public", Upstream: upSrv.URL, Methods: []string{http.MethodGet}},
		{Prefix: "/private", Upstream: upSrv.URL, Methods: []string{http.MethodGet}, Auth: config.RouteAuthConfig{Required: true}},
	}}, testUsage())

	if resp, _ := send(t, srv, http.MethodGet, "/public/x", nil, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("public route status = %d, want 200", resp.StatusCode)
	}
	if resp, _ := send(t, srv, http.MethodGet, "/private/x", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("protected route without token status = %d, want 401", resp.StatusCode)
	}
	if resp, _ := send(t, srv, http.MethodGet, "/private/x", nil, map[string]string{"Authorization": "Bearer abc"}); resp.StatusCode != http.StatusOK {
		t.Errorf("protected route with token status = %d, want 200", resp.StatusCode)
	}
}

func TestAuthorizationIsPassedThrough(t *testing.T) {
	up, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/public", Upstream: upSrv.URL, Methods: []string{http.MethodGet}},
		{Prefix: "/private", Upstream: upSrv.URL, Methods: []string{http.MethodGet}, Auth: config.RouteAuthConfig{Required: true}},
	}}, testUsage())

	// Public and protected routes alike forward the caller's own token
	// unchanged: the upstream is the one that validates it.
	for _, path := range []string{"/public/x", "/private/x"} {
		send(t, srv, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer user-token"})
		if got := up.request().Header.Get("Authorization"); got != "Bearer user-token" {
			t.Errorf("%s: upstream Authorization = %q, want the client's token", path, got)
		}
	}

	// A public route called anonymously reaches the upstream without
	// credentials: the gateway never adds any of its own.
	send(t, srv, http.MethodGet, "/public/x", nil, nil)
	if got := up.request().Header.Get("Authorization"); got != "" {
		t.Errorf("anonymous call: upstream Authorization = %q, want none", got)
	}
}

func TestForwardingHeadersAndCookies(t *testing.T) {
	up, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/nocookie", Upstream: upSrv.URL, Methods: []string{http.MethodGet}},
		{Prefix: "/cookie", Upstream: upSrv.URL, Methods: []string{http.MethodGet}, ForwardCookies: true},
	}}, testUsage())
	hdr := map[string]string{
		"X-Forwarded-For":  "6.6.6.6",
		"X-Forwarded-Host": "evil.example.com",
		"X-Real-IP":        "6.6.6.6",
		"Forwarded":        "for=6.6.6.6",
		"X-Request-ID":     "req-123",
		"Cookie":           "session=abc; gs_id=gateway-token",
	}

	resp, _ := send(t, srv, http.MethodGet, "/nocookie/x", nil, hdr)
	got := up.request()
	if xff := got.Header.Get("X-Forwarded-For"); xff != "127.0.0.1" {
		t.Errorf("X-Forwarded-For = %q, want the real peer only", xff)
	}
	if h := got.Header.Get("X-Forwarded-Host"); h == "evil.example.com" {
		t.Errorf("spoofed X-Forwarded-Host forwarded: %q", h)
	}
	for _, h := range []string{"X-Real-Ip", "Forwarded", "Cookie"} {
		if v := got.Header.Get(h); v != "" {
			t.Errorf("%s forwarded: %q", h, v)
		}
	}
	if id := got.Header.Get("X-Request-ID"); id != "req-123" {
		t.Errorf("X-Request-ID = %q, want req-123", id)
	}
	if got.Host == "" || strings.Contains(got.Host, "evil") {
		t.Errorf("upstream Host = %q", got.Host)
	}
	// Upstream implementation details and CORS headers are stripped.
	for _, h := range []string{"Server", "X-Powered-By", "Access-Control-Allow-Origin"} {
		if v := resp.Header.Get(h); v != "" {
			t.Errorf("response header %s leaked: %q", h, v)
		}
	}
	if resp.Header.Get("X-Upstream") != "yes" {
		t.Error("regular upstream headers must pass through")
	}

	send(t, srv, http.MethodGet, "/cookie/x", nil, hdr)
	if c := up.request().Header.Get("Cookie"); c != "session=abc" {
		t.Errorf("forwarded Cookie = %q, want only the client's own cookies", c)
	}
}

func TestBodyLimitAndRateLimit(t *testing.T) {
	_, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/small", Upstream: upSrv.URL, Methods: []string{http.MethodPost}, MaxBodyBytes: 8},
		{Prefix: "/limited", Upstream: upSrv.URL, Methods: []string{http.MethodGet},
			RateLimit: config.RouteRateLimitConfig{Enabled: true, MaxRequestsPerWindow: 1, Window: time.Minute}},
	}}, testUsage())

	if resp, _ := send(t, srv, http.MethodPost, "/small", strings.NewReader(strings.Repeat("x", 64)), nil); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body status = %d, want 413", resp.StatusCode)
	}
	if resp, _ := send(t, srv, http.MethodPost, "/small", strings.NewReader("tiny"), nil); resp.StatusCode != http.StatusOK {
		t.Errorf("small body status = %d, want 200", resp.StatusCode)
	}

	if resp, _ := send(t, srv, http.MethodGet, "/limited", nil, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("first call status = %d, want 200", resp.StatusCode)
	}
	resp, _ := send(t, srv, http.MethodGet, "/limited", nil, nil)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Errorf("second call status = %d retry-after=%q, want 429", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

func TestUpstreamFailures(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()

	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/slow", Upstream: slow.URL, Methods: []string{http.MethodGet}, Timeout: 50 * time.Millisecond},
		{Prefix: "/down", Upstream: downURL, Methods: []string{http.MethodGet}},
	}}, testUsage())

	if resp, body := send(t, srv, http.MethodGet, "/slow", nil, nil); resp.StatusCode != http.StatusGatewayTimeout || !strings.Contains(body, "upstream timeout") {
		t.Errorf("slow upstream: status=%d body=%q, want 504", resp.StatusCode, body)
	}
	resp, body := send(t, srv, http.MethodGet, "/down", nil, nil)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "upstream unavailable") {
		t.Errorf("down upstream: status=%d body=%q, want 502", resp.StatusCode, body)
	}
	if strings.Contains(body, "127.0.0.1") {
		t.Errorf("error body leaks upstream address: %q", body)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	up, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/api", Upstream: upSrv.URL, StripPrefix: true, Methods: []string{http.MethodGet}},
	}}, testUsage())
	for _, p := range []string{"/api/%2e%2e/admin", "/api/a%2Fb"} {
		if resp, _ := send(t, srv, http.MethodGet, p, nil, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", p, resp.StatusCode)
		}
	}
	if up.request() != nil {
		t.Error("a rejected path reached the upstream")
	}
}

func TestCORSOnRoutes(t *testing.T) {
	_, upSrv := newUpstream(t)
	srv := newServer(t, config.GatewayConfig{
		CORS: config.CORSConfig{
			AllowOrigins:  []string{"https://app.example.com"},
			AllowHeaders:  []string{"Authorization", "Content-Type"},
			ExposeHeaders: []string{"X-Request-ID"},
		},
		Routes: []config.RouteConfig{
			{Prefix: "/api", Upstream: upSrv.URL, Methods: []string{http.MethodGet, http.MethodPost}, Auth: config.RouteAuthConfig{Required: true}},
		},
	}, testUsage())

	// The preflight succeeds without a token even on a protected route.
	resp, _ := send(t, srv, http.MethodOptions, "/api/x", nil, map[string]string{
		"Origin":                         "https://app.example.com",
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "authorization,content-type",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("preflight status = %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Errorf("allow-methods = %q", got)
	}

	resp, _ = send(t, srv, http.MethodGet, "/api/x", nil, map[string]string{
		"Origin":        "https://app.example.com",
		"Authorization": "Bearer t",
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Errorf("simple request: status=%d allow-origin=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}

	resp, _ = send(t, srv, http.MethodGet, "/api/x", nil, map[string]string{"Origin": "https://evil.example.com"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign origin status = %d, want 403", resp.StatusCode)
	}
}

func TestBuildRejectsRelativeUpstream(t *testing.T) {
	_, err := Build(config.GatewayConfig{Routes: []config.RouteConfig{{
		Prefix: "/api", Upstream: "orders.internal", Methods: []string{http.MethodGet},
	}}}, testUsage(), testLogger())
	if err == nil || !strings.Contains(err.Error(), "absolute http(s) URL") {
		t.Fatalf("Build() error = %v, want an upstream URL error", err)
	}
}
