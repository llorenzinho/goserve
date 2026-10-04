package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goserve/internal/config"
	"goserve/internal/limiter"
	"goserve/internal/ratelimit"
)

func testConfig() config.UsageConfig {
	return config.UsageConfig{
		Strategy:                config.UsageStrategyIPAndCookie,
		MaxSendsPerWindow:       2,
		MaxRecipientsPerRequest: 10,
		Window:                  time.Hour,
		CookieName:              "gs_id",
		CookieSecret:            "test-secret-change-me",
		CookieTTL:               24 * time.Hour,
		CookieSecure:            false,
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, nil))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func TestClientIDIssuesAndReusesCookie(t *testing.T) {
	cfg := testConfig()
	var seen []string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := ClientIDFrom(r.Context()); ok {
			seen = append(seen, id)
		}
		w.WriteHeader(http.StatusOK)
	})
	h := ClientID(cfg, testLogger())(next)

	// First request: a cookie is issued and the handler sees a client id.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	h.ServeHTTP(rec, req)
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
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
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
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = ClientIDFrom(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := ClientID(cfg, testLogger())(next)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: "short", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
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
}

func (s *stubStore) Allow(_ context.Context, key string) (ratelimit.Result, error) {
	s.key = key
	return s.res, nil
}

func (s *stubStore) Usage(_ context.Context, key string) (ratelimit.Result, error) {
	s.key = key
	return s.res, nil
}

func (s *stubStore) Close() error { return nil }

func TestRateLimitBlocksWhenExhausted(t *testing.T) {
	store := &stubStore{res: ratelimit.Result{
		Allowed: false, Count: 2, Limit: 2, RetryAfter: 90 * time.Second, Window: time.Hour,
	}}
	lm := limiter.New(store, testConfig())
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := RateLimit(lm, testLogger())(next)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/email", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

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
	if store.key != lm.ClientID(req) {
		t.Errorf("key = %q, want %q", store.key, lm.ClientID(req))
	}
	if !strings.HasPrefix(store.key, "ip:") {
		t.Errorf("key = %q, want an ip: prefixed key", store.key)
	}
}

func TestRateLimitAllowsWithinBudget(t *testing.T) {
	store := &stubStore{res: ratelimit.Result{Allowed: true, Count: 1, Limit: 2, Window: time.Hour}}
	var passed bool
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { passed = true; w.WriteHeader(http.StatusNoContent) })
	h := RateLimit(limiter.New(store, testConfig()), testLogger())(next)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/email", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if !passed {
		t.Error("next handler not called")
	}
}

func TestRequestIDMiddleware(t *testing.T) {
	var servedID string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		servedID, _ = RequestIDFrom(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := RequestID(next)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if servedID == "" {
		t.Error("no request id generated")
	}
	if got := rec.Header().Get("X-Request-ID"); got != servedID {
		t.Errorf("response header = %q, want %q", got, servedID)
	}

	rec2 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "inbound-42")
	h.ServeHTTP(rec2, req)
	if servedID != "inbound-42" {
		t.Errorf("served id = %q, want inbound-42", servedID)
	}
}

func TestRecoverMiddleware(t *testing.T) {
	panicHandler := http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		panic("kaboom")
	})
	h := Recover(testLogger())(panicHandler)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
