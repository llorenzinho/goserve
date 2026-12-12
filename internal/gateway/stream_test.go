package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"goserve/internal/config"
)

// sseUpstream emits one event every 40ms for 10 events (~400ms).
func sseUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for range 10 {
			if _, err := io.WriteString(w, "data: x\n\n"); err != nil {
				return
			}
			_ = http.NewResponseController(w).Flush()
			select {
			case <-time.After(40 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestStreamWriteTimeout runs a stream longer than the server's (short) read
// and write timeouts: it is cut on a plain route and survives on a route with
// stream_write_timeout.
func TestStreamWriteTimeout(t *testing.T) {
	up := sseUpstream(t)
	gw, err := Build(config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/plain", Upstream: up.URL, Methods: []string{http.MethodPost}},
		{Prefix: "/stream", Upstream: up.URL, Methods: []string{http.MethodPost}, StreamWriteTimeout: 5 * time.Second},
	}}, testUsage(), testLogger())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })
	engine := gin.New()
	gw.Register(engine)
	srv := httptest.NewUnstartedServer(engine)
	srv.Config.ReadTimeout = 150 * time.Millisecond
	srv.Config.WriteTimeout = 150 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)

	events := func(path string) int {
		resp, err := http.Post(srv.URL+path, "text/plain", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body) // a cut stream ends with an error: keep what arrived
		return strings.Count(string(b), "data:")
	}
	if n := events("/stream"); n != 10 {
		t.Errorf("stream route delivered %d events, want 10", n)
	}
	if n := events("/plain"); n >= 10 {
		t.Errorf("plain route delivered %d events, want the stream cut by the server timeouts", n)
	}
}
