package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"goserve/internal/config"
	"goserve/internal/limiter"
	"goserve/internal/ratelimit"
)

func init() { gin.SetMode(gin.TestMode) }

func testConfig() config.UsageConfig {
	return config.UsageConfig{
		Strategy:             config.UsageStrategyIPAndCookie,
		MaxRequestsPerWindow: 2,
		Window:               time.Hour,
		CookieName:           "gs_id",
		CookieSecret:         "test-secret-change-me",
		CookieTTL:            24 * time.Hour,
		CookieSecure:         false,
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, nil))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// serve runs one request through a gin engine built from mws plus a final
// handler answering 200.
func serve(req *http.Request, final gin.HandlerFunc, mws ...gin.HandlerFunc) *httptest.ResponseRecorder {
	r := gin.New()
	if final == nil {
		final = func(c *gin.Context) { c.Status(http.StatusOK) }
	}
	r.Any("/*path", append(mws, final)...)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestClientIDIssuesAndReusesCookie(t *testing.T) {
	cfg := testConfig()
	var seen []string
	final := func(c *gin.Context) {
		if id, ok := ClientIDFrom(c.Request.Context()); ok {
			seen = append(seen, id)
		}
		c.Status(http.StatusOK)
	}
	mw := ClientID(cfg, testLogger())

	// First request: a cookie is issued and the handler sees a client id.
	rec := serve(httptest.NewRequest(http.MethodGet, "/", nil), final, mw)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != cfg.CookieName {
		t.Fatalf("cookies = %+v, want one %q cookie", cookies, cfg.CookieName)
	}
	if len(seen) != 1 || len(seen[0]) < 8 {
		t.Fatalf("seen = %v", seen)
	}

	// Second request with the issued cookie reuses the same id.
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.AddCookie(cookies[0])
	serve(req2, final, mw)
	if len(seen) != 2 {
		t.Fatalf("seen = %v", seen)
	}
	if seen[0] != seen[1] {
		t.Errorf("ids differ across requests: %s vs %s", seen[0], seen[1])
	}
}

func TestClientIDRejectsBogusToken(t *testing.T) {
	cfg := testConfig()
	var got string
	final := func(c *gin.Context) {
		got, _ = ClientIDFrom(c.Request.Context())
		c.Status(http.StatusOK)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: "short", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	rec := serve(req, final, ClientID(cfg, testLogger()))
	if got == "short" {
		t.Error("bogus cookie value was accepted")
	}
	if len(rec.Result().Cookies()) != 1 {
		t.Error("expected a fresh cookie on the response")
	}
}

// stubStore satisfies ratelimit.Store and records the key it was called with.
type stubStore struct {
	key string
	res ratelimit.Result
	err error
}

func (s *stubStore) Allow(_ context.Context, key string) (ratelimit.Result, error) {
	s.key = key
	return s.res, s.err
}

func (s *stubStore) Usage(_ context.Context, key string) (ratelimit.Result, error) {
	s.key = key
	return s.res, s.err
}

func (s *stubStore) Close() error { return nil }

func TestRateLimitBlocksWhenExhausted(t *testing.T) {
	store := &stubStore{res: ratelimit.Result{
		Allowed: false, Count: 2, Limit: 2, RetryAfter: 90 * time.Second, Window: time.Hour,
	}}
	rec := serve(httptest.NewRequest(http.MethodPost, "/api/orders", nil), nil,
		RateLimit(limiter.New(store, testConfig()), testLogger()))

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "90" {
		t.Errorf("retry-after = %q, want 90", got)
	}
	if got := rec.Header().Get("X-RateLimit-Limit"); got != "2" {
		t.Errorf("x-ratelimit-limit = %q", got)
	}
	// Without a valid cookie the request anchors to the hashed IP key.
	if store.key != "ip:"+limiter.HashIP("192.0.2.1") {
		t.Errorf("key = %q, want the hashed ip key", store.key)
	}
}

func TestRateLimitAllowsWithinBudget(t *testing.T) {
	store := &stubStore{res: ratelimit.Result{Allowed: true, Count: 1, Limit: 2, Window: time.Hour}}
	var passed bool
	final := func(c *gin.Context) { passed = true; c.Status(http.StatusNoContent) }
	rec := serve(httptest.NewRequest(http.MethodPost, "/api/orders", nil), final,
		RateLimit(limiter.New(store, testConfig()), testLogger()))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if !passed {
		t.Error("next handler not called")
	}
	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "1" {
		t.Errorf("x-ratelimit-remaining = %q, want 1", got)
	}
}

func TestRateLimitStoreFailureFailsClosed(t *testing.T) {
	store := &stubStore{err: context.DeadlineExceeded}
	rec := serve(httptest.NewRequest(http.MethodPost, "/api/orders", nil), nil,
		RateLimit(limiter.New(store, testConfig()), testLogger()))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 on store failure", rec.Code)
	}
}

func TestRequestIDMiddleware(t *testing.T) {
	var servedID string
	final := func(c *gin.Context) {
		servedID, _ = RequestIDFrom(c)
		c.Status(http.StatusOK)
	}

	rec := serve(httptest.NewRequest(http.MethodGet, "/", nil), final, RequestID())
	if servedID == "" {
		t.Error("no request id generated")
	}
	if got := rec.Header().Get("X-Request-ID"); got != servedID {
		t.Errorf("response header = %q, want %q", got, servedID)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "inbound-42")
	serve(req, final, RequestID())
	if servedID != "inbound-42" {
		t.Errorf("served id = %q, want inbound-42", servedID)
	}

	// A malformed inbound id is replaced, never echoed.
	bad := httptest.NewRequest(http.MethodGet, "/", nil)
	bad.Header.Set("X-Request-ID", strings.Repeat("x", 200))
	serve(bad, final, RequestID())
	if len(servedID) == 200 || servedID == "" {
		t.Errorf("malformed inbound id kept: %q", servedID)
	}
}

func TestRecoverMiddleware(t *testing.T) {
	final := func(*gin.Context) { panic("kaboom") }
	rec := serve(httptest.NewRequest(http.MethodGet, "/", nil), final, Recover(testLogger()))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "internal server error") {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestSecurityHeaders(t *testing.T) {
	rec := serve(httptest.NewRequest(http.MethodGet, "/", nil), nil, Security(config.SecurityConfig{
		HSTSMaxAge:              time.Hour,
		HSTSIncludeSubdomains:   true,
		FrameOptions:            "DENY",
		ContentSecurityPolicy:   "default-src 'self'",
		ReferrerPolicy:          "no-referrer",
		PermissionsPolicy:       "camera=()",
		CrossOriginOpenerPolicy: "same-origin",
	}))
	for h, want := range map[string]string{
		"Strict-Transport-Security":  "max-age=3600; includeSubdomains",
		"X-Frame-Options":            "DENY",
		"X-Content-Type-Options":     "nosniff",
		"Content-Security-Policy":    "default-src 'self'",
		"Referrer-Policy":            "no-referrer",
		"Permissions-Policy":         "camera=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := rec.Header().Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
}

func TestCORS(t *testing.T) {
	if CORS(config.CORSConfig{}, []string{http.MethodGet}) != nil {
		t.Fatal("CORS without origins must be disabled")
	}
	mw := CORS(config.CORSConfig{
		AllowOrigins: []string{"https://app.example.com"},
		AllowHeaders: []string{"Authorization"},
		MaxAge:       time.Hour,
	}, []string{http.MethodGet})

	preflight := httptest.NewRequest(http.MethodOptions, "/api", nil)
	preflight.Header.Set("Origin", "https://app.example.com")
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	rec := serve(preflight, nil, mw)
	if rec.Code != http.StatusNoContent {
		t.Errorf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("allow-origin = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "GET") {
		t.Errorf("allow-methods = %q", got)
	}

	denied := httptest.NewRequest(http.MethodGet, "/api", nil)
	denied.Header.Set("Origin", "https://evil.example.com")
	if rec := serve(denied, nil, mw); rec.Code != http.StatusForbidden {
		t.Errorf("foreign origin status = %d, want 403", rec.Code)
	}
}

func TestPathGuard(t *testing.T) {
	for path, want := range map[string]int{
		"/api/orders/1":          http.StatusOK,
		"/api/orders/%2e%2e/etc": http.StatusBadRequest,
		"/api/orders/../etc":     http.StatusBadRequest,
		"/api/orders%2Fadmin":    http.StatusBadRequest,
		"/api/orders/%5cadmin":   http.StatusBadRequest,
		"/api/orders/%00":        http.StatusBadRequest,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		u, err := url.Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		req.URL = u
		if rec := serve(req, nil, PathGuard()); rec.Code != want {
			t.Errorf("%s status = %d, want %d", path, rec.Code, want)
		}
	}
}

func TestBodyLimit(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("0123456789"))
	if rec := serve(req, nil, BodyLimit(4)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body status = %d, want 413", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("012"))
	if rec := serve(req, nil, BodyLimit(4)); rec.Code != http.StatusOK {
		t.Errorf("small body status = %d, want 200", rec.Code)
	}
}

func TestRequireBearer(t *testing.T) {
	for hdr, want := range map[string]int{
		"":                 http.StatusUnauthorized,
		"Basic dXNlcjpwdw": http.StatusUnauthorized,
		"Bearer":           http.StatusUnauthorized,
		"Bearer   ":        http.StatusUnauthorized,
		"Bearer abc.def":   http.StatusOK,
		"bearer abc":       http.StatusOK,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		rec := serve(req, nil, RequireBearer())
		if rec.Code != want {
			t.Errorf("Authorization %q status = %d, want %d", hdr, rec.Code, want)
		}
		if want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("Authorization %q: missing WWW-Authenticate", hdr)
		}
	}
}

func TestSiteSecurityPrecedence(t *testing.T) {
	mw := SiteSecurity(config.SiteSecurityConfig{
		Headers: map[string]string{"Content-Security-Policy": "site"},
		Paths: []config.PathSecurityConfig{
			{Prefix: "/a/", Set: map[string]string{"Content-Security-Policy": "short"}},
			{Prefix: "/a/b/", Set: map[string]string{"Content-Security-Policy": "long"}},
			{Path: "/a/b/c", Remove: []string{"X-Frame-Options"}},
		},
	})
	for path, want := range map[string]string{"/": "site", "/a/x": "short", "/a/b/x": "long", "/a/b/c": "site"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := serve(req, func(c *gin.Context) { c.Header("X-Frame-Options", "DENY") }, mw)
		if got := rec.Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("%s: CSP = %q, want %q", path, got, want)
		}
	}
	if SiteSecurity(config.SiteSecurityConfig{}) != nil {
		t.Error("empty config must yield no middleware")
	}
}
