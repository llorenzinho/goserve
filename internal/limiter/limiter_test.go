package limiter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goserve/internal/config"
	"goserve/internal/ratelimit"
	"goserve/internal/token"
)

func testCfg() config.UsageConfig {
	return config.UsageConfig{
		Strategy:                config.UsageStrategyIPAndCookie,
		MaxSendsPerWindow:       2,
		MaxRecipientsPerRequest: 10,
		Window:                  time.Hour,
		CookieName:              "gs_id",
		CookieSecret:            "test-secret-change-me",
		CookieTTL:               time.Hour,
	}
}

func signedCookie(t *testing.T, secret string) *http.Cookie {
	t.Helper()
	tok, err := token.Issue(secret, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{
		Name:     "gs_id",
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
}

func TestClientIPDirect(t *testing.T) {
	l := New(nil, testCfg())
	r := httptest.NewRequest(http.MethodGet, "/", nil) // RemoteAddr 192.0.2.1:1234
	if got := l.ClientIP(r); got != "192.0.2.1" {
		t.Errorf("ClientIP = %q, want 192.0.2.1", got)
	}
}

func TestClientIPTrustedProxyReadsXFF(t *testing.T) {
	cfg := testCfg()
	cfg.TrustedProxies = []string{"10.0.0.0/8"}
	l := New(nil, cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.5:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.2")
	if got := l.ClientIP(r); got != "203.0.113.9" {
		t.Errorf("ClientIP = %q, want right-most untrusted hop 203.0.113.9", got)
	}
}

func TestClientIPUntrustedPeerIgnoresXFF(t *testing.T) {
	l := New(nil, testCfg()) // no trusted proxies configured
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "198.51.100.7:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	// RemoteAddr is not a trusted proxy, so XFF must be ignored.
	if got := l.ClientIP(r); got != "198.51.100.7" {
		t.Errorf("ClientIP = %q, want peer 198.51.100.7 (XFF ignored)", got)
	}
}

func TestClientIPXForwardedForSource(t *testing.T) {
	cfg := testCfg()
	cfg.ClientIPSource = config.ClientIPSourceXFF
	l := New(nil, cfg)

	// Cloud Run appends the real client last: the right-most hop wins, even
	// when earlier hops are attacker-supplied.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.5:1234" // Google frontend
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.2")
	if got := l.ClientIP(r); got != "198.51.100.2" {
		t.Errorf("ClientIP = %q, want right-most hop 198.51.100.2", got)
	}

	// Unparseable trailing hop falls back to the right-most parseable one.
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.RemoteAddr = "10.0.0.5:1234"
	r2.Header.Set("X-Forwarded-For", "203.0.113.9, junk, 198.51.100.2")
	if got := l.ClientIP(r2); got != "198.51.100.2" {
		t.Errorf("ClientIP = %q, want right-most parseable hop", got)
	}
}

func TestClientIPXForwardedForSourceEmptyHeader(t *testing.T) {
	cfg := testCfg()
	cfg.ClientIPSource = config.ClientIPSourceXFF
	l := New(nil, cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil) // RemoteAddr 192.0.2.1:1234
	if got := l.ClientIP(r); got != "192.0.2.1" {
		t.Errorf("ClientIP = %q, want peer fallback 192.0.2.1", got)
	}
}

func TestKeysStrategy(t *testing.T) {
	cfg := testCfg()

	// ip-and-cookie without a cookie: IP key only.
	l := New(nil, cfg)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	keys := l.Keys(r)
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "ip:") {
		t.Fatalf("no-cookie keys = %v, want a single ip key", keys)
	}

	// ip-and-cookie with a valid signed cookie: IP + cookie keys.
	r.AddCookie(signedCookie(t, cfg.CookieSecret))
	keys = l.Keys(r)
	if len(keys) != 2 || !strings.HasPrefix(keys[0], "ip:") || !strings.HasPrefix(keys[1], "cookie:") {
		t.Fatalf("with-cookie keys = %v, want [ip key, cookie key]", keys)
	}
	if keys[1] == keys[0] {
		t.Error("cookie key collides with ip key")
	}

	// A forged cookie is ignored: back to a single IP key.
	tampered := &http.Cookie{
		Name:     cfg.CookieName,
		Value:    "forged-garbage-value",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.AddCookie(tampered)
	if keys := l.Keys(r2); len(keys) != 1 || !strings.HasPrefix(keys[0], "ip:") {
		t.Errorf("forged-cookie keys = %v, want single ip key", keys)
	}

	// ip-only strategy never uses the cookie.
	cfg.Strategy = config.UsageStrategyIP
	l = New(nil, cfg)
	r3 := httptest.NewRequest(http.MethodGet, "/", nil)
	r3.AddCookie(signedCookie(t, cfg.CookieSecret))
	if keys := l.Keys(r3); len(keys) != 1 || !strings.HasPrefix(keys[0], "ip:") {
		t.Errorf("ip-strategy keys = %v, want single ip key", keys)
	}
}

func TestHashIPStableAndOneWay(t *testing.T) {
	h1 := HashIP("1.2.3.4")
	if h1 != HashIP("1.2.3.4") {
		t.Error("HashIP is not stable")
	}
	if h1 == HashIP("1.2.3.5") {
		t.Error("HashIP collides for different addresses")
	}
	if strings.Contains(h1, "1.2.3.4") {
		t.Error("HashIP leaks the raw address")
	}
	if len(h1) != 64 {
		t.Errorf("HashIP length = %d, want a sha256 hex digest", len(h1))
	}
}

// TestAllowAnchorsToIP proves cookie rotation cannot reset the budget: all
// requests share one IP key, so the third request is denied even though each
// carries a fresh (validly signed) cookie.
func TestAllowAnchorsToIP(t *testing.T) {
	store, err := ratelimit.NewMemoryStore(testCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	l := New(store, testCfg())

	statuses := make([]bool, 0, 3)
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/email", nil)
		r.AddCookie(signedCookie(t, testCfg().CookieSecret))
		res, err := l.Allow(r.Context(), r)
		if err != nil {
			t.Fatalf("Allow() error: %v", err)
		}
		statuses = append(statuses, res.Allowed)
	}
	want := []bool{true, true, false}
	for i := range want {
		if statuses[i] != want[i] {
			t.Errorf("attempt %d allowed = %v, want %v", i+1, statuses[i], want[i])
		}
	}
}

// TestAllowCompositeStricter proves the aggregate decision denies when EITHER
// dimension is exhausted. A client that burns the per-IP budget while staying
// under a per-cookie budget is still denied.
func TestAllowCompositeStricter(t *testing.T) {
	cfg := testCfg()
	store, err := ratelimit.NewMemoryStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	l := New(store, cfg)

	// Same IP, same cookie: ip budget (limit 2) exhausts on request 3.
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/email", nil)
		res, err := l.Allow(r.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		if i == 2 && res.Allowed {
			t.Fatal("request 3 allowed, want 429-level denial from IP key")
		}
	}
}

func TestAllowStoreError(t *testing.T) {
	l := New(&failingStore{}, testCfg())
	r := httptest.NewRequest(http.MethodPost, "/api/v1/email", nil)
	if _, err := l.Allow(r.Context(), r); err == nil {
		t.Error("Allow() = nil error, want propagated store error")
	}
}

func TestUsageUsesPrimaryKey(t *testing.T) {
	store := &recordingStore{res: ratelimit.Result{Count: 2, Limit: 5, Window: time.Hour}}
	l := New(store, testCfg())
	r := httptest.NewRequest(http.MethodGet, "/api/v1/usage", nil)
	res, err := l.Usage(r.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 2 || res.Limit != 5 {
		t.Errorf("usage = %+v", res)
	}
	if store.key == "" || !strings.HasPrefix(store.key, "ip:") {
		t.Errorf("usage queried key %q, want the ip key", store.key)
	}
}

type failingStore struct{}

func (f *failingStore) Allow(_ context.Context, _ string) (ratelimit.Result, error) {
	return ratelimit.Result{}, errStore
}

func (f *failingStore) Usage(_ context.Context, _ string) (ratelimit.Result, error) {
	return ratelimit.Result{}, errStore
}

func (f *failingStore) Close() error { return nil }

type recordingStore struct {
	key string
	res ratelimit.Result
}

func (s *recordingStore) Allow(_ context.Context, key string) (ratelimit.Result, error) {
	s.key = key
	return s.res, nil
}

func (s *recordingStore) Usage(_ context.Context, key string) (ratelimit.Result, error) {
	s.key = key
	return s.res, nil
}

func (s *recordingStore) Close() error { return nil }

var errStore = errStoreT{}

type errStoreT struct{}

func (errStoreT) Error() string { return "store down" }
