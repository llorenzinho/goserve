package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"goserve/internal/config"
)

func TestResendSender(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"re_123abc"}`))
	}))
	defer srv.Close()

	sender, err := newResendSender(config.EmailConfig{
		Adapter: config.EmailAdapterResend,
		From:    "sender@example.com",
		Resend:  config.ResendConfig{APIKey: "re_test", BaseURL: srv.URL},
	}, testLogger())
	if err != nil {
		t.Fatalf("newResendSender: %v", err)
	}

	id, err := sender.Send(context.Background(), Message{
		To:      []string{"a@example.com", "b@example.com"},
		Subject: "S",
		Text:    "T",
		HTML:    "<p>H</p>",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if id != "re_123abc" {
		t.Errorf("id = %q, want re_123abc", id)
	}
	if gotAuth != "Bearer re_test" {
		t.Errorf("Authorization = %q", gotAuth)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("payload not json: %v", err)
	}
	if payload["from"] != "sender@example.com" {
		t.Errorf("payload from = %v", payload["from"])
	}
	if len(payload["to"].([]any)) != 2 {
		t.Errorf("payload to = %v, want 2 recipients", payload["to"])
	}
	if payload["subject"] != "S" || payload["html"] != "<p>H</p>" {
		t.Errorf("payload = %v", payload)
	}
}

func TestResendSenderAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"missing from"}`))
	}))
	defer srv.Close()

	sender, err := newResendSender(config.EmailConfig{
		Adapter: config.EmailAdapterResend,
		From:    "sender@example.com",
		Resend:  config.ResendConfig{APIKey: "re_test", BaseURL: srv.URL},
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}

	_, err = sender.Send(context.Background(), Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"})
	if err == nil {
		t.Fatal("Send succeeded, want error")
	}
	if !strings.Contains(err.Error(), "422") {
		t.Errorf("error = %q, want status mention", err)
	}
}

func TestResendSenderRequiredKey(t *testing.T) {
	_, err := newResendSender(config.EmailConfig{
		Adapter: config.EmailAdapterResend,
		Resend:  config.ResendConfig{APIKey: ""},
	}, testLogger())
	if err == nil {
		t.Fatal("expected error for empty api key")
	}
}
