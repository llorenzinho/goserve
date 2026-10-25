package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func TestHealth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewHandlers(slog.New(slog.NewTextHandler(discard{}, nil)))
	r := gin.New()
	r.GET("/healthz", h.Health)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" {
		t.Errorf("body = %v", body)
	}
}
