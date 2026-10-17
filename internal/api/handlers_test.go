package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goserve/internal/config"
	"goserve/internal/limiter"
	"goserve/internal/middleware"
	"goserve/internal/notify"
	"goserve/internal/ratelimit"
	"goserve/internal/sites"
)

// newTestSite builds a site bundle with the sender and store, ready to be
// injected into a request context.
func newTestSite(sender notify.Sender, store ratelimit.Store) *sites.Site {
	cfg := config.UsageConfig{
		Strategy:                config.UsageStrategyIP,
		MaxSendsPerWindow:       5,
		MaxRecipientsPerRequest: 50,
		Window:                  time.Hour,
		CookieName:              "gs_id",
		CookieSecret:            "test-secret-change-me",
	}
	return &sites.Site{
		Host:    "test.example.com",
		Sender:  sender,
		Limiter: limiter.New(store, cfg),
	}
}

// siteRequest wraps a request with the site in its context.
func siteRequest(r *http.Request, site *sites.Site) *http.Request {
	return r.WithContext(middleware.WithSite(r.Context(), site))
}

func testHandlers() *Handlers {
	return NewHandlers(slog.New(slog.NewTextHandler(discard{}, nil)))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// fakeSender lets tests observe the message and control the outcome.
type fakeSender struct {
	id  string
	err error
	got notify.Message
}

func (f *fakeSender) Send(_ context.Context, msg notify.Message) (string, error) {
	f.got = msg
	if f.err != nil {
		return "", f.err
	}
	return f.id, nil
}

// fakeStore satisfies ratelimit.Store with canned results.
type fakeStore struct {
	res ratelimit.Result
}

func (f *fakeStore) Allow(context.Context, string) (ratelimit.Result, error) { return f.res, nil }
func (f *fakeStore) Usage(context.Context, string) (ratelimit.Result, error) { return f.res, nil }
func (f *fakeStore) Close() error                                            { return nil }

func TestHealth(t *testing.T) {
	h := testHandlers()
	rec := httptest.NewRecorder()
	h.Health(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body not json: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("status field = %v", body["status"])
	}
}

func TestSendNotifyHappyPath(t *testing.T) {
	sender := &fakeSender{id: "m-1"}
	h := testHandlers()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(
		`{"to":["a@example.com","Name <b@example.com>"],"subject":"Hi","text":"body"}`))
	req = siteRequest(req, newTestSite(sender, &fakeStore{}))
	rec := httptest.NewRecorder()
	h.SendNotify(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if len(sender.got.To) != 2 {
		t.Errorf("to = %v", sender.got.To)
	}
	if sender.got.Subject != "Hi" || sender.got.Text != "body" {
		t.Errorf("got message = %+v", sender.got)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["id"] != "m-1" || body["status"] != "queued" {
		t.Errorf("body = %v", body)
	}
}

func TestSendNotifySubjectOptional(t *testing.T) {
	sender := &fakeSender{id: "m-2"}
	h := testHandlers()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(
		`{"to":["a@example.com"],"text":"no subject here"}`))
	req = siteRequest(req, newTestSite(sender, &fakeStore{}))
	rec := httptest.NewRecorder()
	h.SendNotify(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (subject optional): %s", rec.Code, rec.Body.String())
	}
	if sender.got.Subject != "" {
		t.Errorf("subject = %q, want empty", sender.got.Subject)
	}
}

func TestSendNotifyWithoutSite(t *testing.T) {
	h := testHandlers()
	rec := httptest.NewRecorder()
	h.SendNotify(rec, httptest.NewRequest(http.MethodPost, "/api/v1/notify",
		strings.NewReader(`{"to":["a@example.com"],"subject":"x","text":"y"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 without a resolved site", rec.Code)
	}
}

func TestSendNotifyValidation(t *testing.T) {
	tt := []struct {
		name string
		json string
		want string
	}{
		{"missing to", `{"subject":"x","text":"y"}`, "to is required"},
		{"empty to", `{"to":[],"subject":"x","text":"y"}`, "to is required"},
		{"missing body", `{"to":["a@example.com"],"subject":"x"}`, "text or html"},
		{"bad json", `{`, "invalid JSON"},
		{"long subject", `{"to":["a@example.com"],"subject":"` + strings.Repeat("x", 513) + `","text":"y"}`, "subject is too long"},
		{"too many recipients", `{"to":["a@example.com","b@example.com","c@example.com","d@example.com","e@example.com","f@example.com","g@example.com","h@example.com","i@example.com","j@example.com","k@example.com","l@example.com","m@example.com","n@example.com","o@example.com","p@example.com","q@example.com","r@example.com","s@example.com","t@example.com","u@example.com","v@example.com","w@example.com","x@example.com","y@example.com","z@example.com","a1@example.com","b1@example.com","c1@example.com","d1@example.com","e1@example.com","f1@example.com","g1@example.com","h1@example.com","i1@example.com","j1@example.com","k1@example.com","l1@example.com","m1@example.com","n1@example.com","o1@example.com","p1@example.com","q1@example.com","r1@example.com","s1@example.com","t1@example.com","u1@example.com","v1@example.com","w1@example.com","x1@example.com","y1@example.com","z1@example.com"],"subject":"x","text":"y"}`, "too many"},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeSender{id: "m"}
			h := testHandlers()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(tc.json))
			req = siteRequest(req, newTestSite(sender, &fakeStore{}))
			rec := httptest.NewRecorder()
			h.SendNotify(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%s)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("body = %s, want mention of %q", rec.Body.String(), tc.want)
			}
			if len(sender.got.To) != 0 {
				t.Errorf("sender was called with %+v, want no call", sender.got)
			}
		})
	}
}

func TestSendNotifySenderError(t *testing.T) {
	h := testHandlers()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify",
		strings.NewReader(`{"to":["a@example.com"],"subject":"S","text":"T"}`))
	req = siteRequest(req, newTestSite(&fakeSender{err: errBoom}, &fakeStore{}))
	rec := httptest.NewRecorder()
	h.SendNotify(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

var errBoom = &boomError{}

type boomError struct{}

func (b *boomError) Error() string { return "smtp down" }

func TestUsageEndpoint(t *testing.T) {
	store := &fakeStore{res: ratelimit.Result{
		Count: 2, Limit: 5, Window: time.Hour,
	}}
	site := newTestSite(&fakeSender{}, store)
	h := testHandlers()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/usage", nil)
	req = siteRequest(req, site)
	rec := httptest.NewRecorder()
	h.Usage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		ClientID string `json:"client_id"`
		Usage    struct {
			Used      int    `json:"used"`
			Limit     int    `json:"limit"`
			Remaining int    `json:"remaining"`
			Window    string `json:"window"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.ClientID != site.Limiter.ClientID(req) {
		t.Errorf("client_id = %q, want the request's rate-limit key %q", body.ClientID, site.Limiter.ClientID(req))
	}
	if body.Usage.Used != 2 || body.Usage.Limit != 5 || body.Usage.Remaining != 3 || body.Usage.Window != "1h0m0s" {
		t.Errorf("usage = %+v", body.Usage)
	}
}

func TestUsageEndpointRemainingClamps(t *testing.T) {
	h := testHandlers()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/usage", nil)
	req = siteRequest(req, newTestSite(&fakeSender{}, &fakeStore{res: ratelimit.Result{Count: 9, Limit: 5}}))
	rec := httptest.NewRecorder()
	h.Usage(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	usage := body["usage"].(map[string]any)
	if usage["remaining"] != float64(0) {
		t.Errorf("remaining = %v, want 0", usage["remaining"])
	}
}
