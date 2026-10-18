package spa

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goserve/internal/config"
)

func discardingLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discardWriter{}, nil))
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// fakeFetcher returns canned objects; keys missing from the map are reported
// as ErrNotFound unless they appear in fatalKeys, which yields a generic error.
type fakeFetcher struct {
	objects map[string]Object
	fatal   map[string]error
}

func (f *fakeFetcher) Fetch(_ context.Context, key string) (Object, error) {
	if err, ok := f.fatal[key]; ok {
		return Object{}, err
	}
	if obj, ok := f.objects[key]; ok {
		return obj, nil
	}
	return Object{}, fmt.Errorf("%w: %s", ErrNotFound, key)
}

func TestHandlerServesIndexAtRoot(t *testing.T) {
	h := NewHandler(&fakeFetcher{objects: map[string]Object{
		"index.html": {Body: []byte("<html>spa</html>"), ContentType: "text/html"},
	}}, "index.html", 0, discardingLogger())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "<html>spa</html>" {
		t.Errorf("body = %q", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html" {
		t.Errorf("content-type = %q", got)
	}
}

func TestHandlerFallsBackToIndexForClientRoute(t *testing.T) {
	h := NewHandler(&fakeFetcher{objects: map[string]Object{
		"index.html": {Body: []byte("<html>spa</html>"), ContentType: "text/html"},
	}}, "index.html", 0, discardingLogger())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "<html>spa</html>" {
		t.Errorf("body = %q, want index document", rec.Body.String())
	}
}

func TestHandlerServesAsset(t *testing.T) {
	h := NewHandler(&fakeFetcher{objects: map[string]Object{
		"index.html":    {Body: []byte("<html>spa</html>"), ContentType: "text/html"},
		"assets/app.js": {Body: []byte("console.log(1);"), ContentType: "application/javascript"},
	}}, "index.html", 0, discardingLogger())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "console.log(1);" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestHandlerMissingAssetIs404(t *testing.T) {
	h := NewHandler(&fakeFetcher{objects: map[string]Object{
		"index.html": {Body: []byte("<html>spa</html>"), ContentType: "text/html"},
	}}, "index.html", 0, discardingLogger())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestHandlerBackendErrorIs502(t *testing.T) {
	h := NewHandler(&fakeFetcher{
		objects: map[string]Object{"index.html": {Body: []byte("x"), ContentType: "text/html"}},
		fatal:   map[string]error{"boom": errors.New("backend down")},
	}, "index.html", 0, discardingLogger())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

func TestHandlerCacheHitsFetcher(t *testing.T) {
	var fetchCount int
	f := &countingFetcher{fake: &fakeFetcher{objects: map[string]Object{
		"assets/app.js": {Body: []byte("console.log(1);"), ContentType: "application/javascript"},
	}}, count: &fetchCount}
	h := NewHandler(f, "index.html", time.Minute, discardingLogger())

	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d", i, rec.Code)
		}
	}
	if fetchCount != 1 {
		t.Errorf("fetcher called %d times, want 1 (cached)", fetchCount)
	}
	if got := h.cache["assets/app.js"]; got.obj.ContentType != "application/javascript" {
		t.Errorf("cache entry = %+v", got)
	}
}

// TestHandlerNeverCachesIndexDocument pins that the index document is re-fetched
// on every request even with a cache TTL, so a deploy is served immediately.
func TestHandlerNeverCachesIndexDocument(t *testing.T) {
	var fetchCount int
	f := &countingFetcher{fake: &fakeFetcher{objects: map[string]Object{
		"index.html": {Body: []byte("<html>spa</html>"), ContentType: "text/html"},
	}}, count: &fetchCount}
	h := NewHandler(f, "index.html", time.Minute, discardingLogger())

	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d", i, rec.Code)
		}
	}
	if fetchCount != 3 {
		t.Errorf("fetcher called %d times, want 3 (index never cached)", fetchCount)
	}
}

func TestHandlerCacheControlPolicy(t *testing.T) {
	h := NewHandler(&fakeFetcher{objects: map[string]Object{
		"index.html":        {Body: []byte("<html>spa</html>"), ContentType: "text/html"},
		"privacy.html":      {Body: []byte("<html>privacy</html>"), ContentType: "text/html"},
		"assets/app.js":     {Body: []byte("js"), ContentType: "application/javascript"},
		"assets/hero.webp":  {Body: []byte("img"), ContentType: "image/webp"},
		"assets/font.woff2": {Body: []byte("font"), ContentType: "font/woff2"},
		"favicon.svg":       {Body: []byte("svg"), ContentType: "image/svg+xml"},
		"robots.txt":        {Body: []byte("robots"), ContentType: "text/plain"},
	}}, "index.html", 0, discardingLogger())

	tests := []struct {
		path string
		want string
	}{
		{"/", "no-cache"},
		{"/index.html", "no-cache"},
		{"/privacy.html", "no-cache"},
		{"/dashboard/settings", "no-cache"}, // extension-less route falls back to index.html
		{"/assets/app.js", "public, max-age=31536000, immutable"},
		{"/assets/hero.webp", "public, max-age=31536000, immutable"},
		{"/assets/font.woff2", "public, max-age=31536000, immutable"},
		{"/favicon.svg", "public, max-age=3600"},
		{"/robots.txt", "public, max-age=3600"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.want {
				t.Errorf("Cache-Control = %q, want %q", got, tt.want)
			}
		})
	}
}

type countingFetcher struct {
	fake  *fakeFetcher
	count *int
}

func (c *countingFetcher) Fetch(ctx context.Context, key string) (Object, error) {
	*c.count++
	return c.fake.Fetch(ctx, key)
}

func TestLocalFetcher(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>local</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "style.css"), []byte("body{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := newLocalFetcher(dir)
	if err != nil {
		t.Fatalf("newLocalFetcher: %v", err)
	}
	h := NewHandler(f, "index.html", 0, discardingLogger())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>local</html>" {
		t.Errorf("root: status=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/style.css", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("asset status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/css") {
		t.Errorf("asset content-type = %q", got)
	}
}

func TestLocalFetcherTraversalGuard(t *testing.T) {
	dir := t.TempDir()
	f, err := newLocalFetcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Fetch(context.Background(), "../../etc/passwd")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("traversal fetch error = %v, want ErrNotFound", err)
	}
}

func TestProxy(t *testing.T) {
	//nolint:gosec // test fixture echoes the path to assert proxying
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxied:" + r.URL.Path))
	}))
	defer backend.Close()

	h, err := newProxy(config.ProxyConfig{URL: backend.URL}, discardingLogger())
	if err != nil {
		t.Fatalf("newProxy: %v", err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/about", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "proxied:/about" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestProxyInvalidURL(t *testing.T) {
	if _, err := newProxy(config.ProxyConfig{URL: "not a url"}, discardingLogger()); err == nil {
		t.Fatal("expected error for invalid proxy url")
	}
}
