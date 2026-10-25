package exampleapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func call(h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOrdersRequireValidToken(t *testing.T) {
	h := NewHandler("t0k3n")
	if rec := call(h, http.MethodGet, "/v1/orders", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("without token status = %d, want 401", rec.Code)
	}
	if rec := call(h, http.MethodGet, "/v1/orders", "", map[string]string{"Authorization": "Bearer wrong"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token status = %d, want 401", rec.Code)
	}
	key := map[string]string{"Authorization": "Bearer t0k3n"}
	if rec := call(h, http.MethodPost, "/v1/orders", `{"item":"bolt","quantity":3}`, key); rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body)
	}
	if rec := call(h, http.MethodGet, "/v1/orders/1", "", key); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"item":"bolt"`) {
		t.Errorf("get status = %d body=%s", rec.Code, rec.Body)
	}
	if rec := call(h, http.MethodGet, "/v1/orders/9", "", key); rec.Code != http.StatusNotFound {
		t.Errorf("missing order status = %d, want 404", rec.Code)
	}
	if rec := call(h, http.MethodPost, "/v1/orders", `{"item":""}`, key); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid order status = %d, want 400", rec.Code)
	}
}

func TestMeAndEcho(t *testing.T) {
	h := NewHandler("")
	if rec := call(h, http.MethodGet, "/v1/me", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("me without token status = %d, want 401", rec.Code)
	}
	if rec := call(h, http.MethodGet, "/v1/me", "", map[string]string{"Authorization": "Bearer abc"}); rec.Code != http.StatusOK {
		t.Errorf("me with token status = %d, want 200", rec.Code)
	}
	rec := call(h, http.MethodPost, "/v1/echo/x?a=1", "hello", map[string]string{"X-Request-ID": "r1"})
	for _, want := range []string{`"method":"POST"`, `"path":"/v1/echo/x"`, `"query":"a=1"`, `"request_id":"r1"`, `"body_size":5`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("echo body missing %s: %s", want, rec.Body)
		}
	}
}
