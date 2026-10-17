package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"goserve/internal/config"
)

func TestWhatsAppSender(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.abc"}]}`))
	}))
	defer srv.Close()

	orig := whatsAppBaseURL
	whatsAppBaseURL = srv.URL
	defer func() { whatsAppBaseURL = orig }()

	sender, err := newWhatsAppSender(config.WhatsAppConfig{
		PhoneNumberID: "123456789",
		Token:         "tok",
	}, testLogger())
	if err != nil {
		t.Fatalf("newWhatsAppSender: %v", err)
	}

	id, err := sender.Send(context.Background(), Message{To: []string{"+393331234567"}, Text: "hello"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if id != "wamid.abc" {
		t.Errorf("id = %q, want wamid.abc", id)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("payload not json: %v", err)
	}
	if payload["to"] != "+393331234567" || payload["messaging_product"] != "whatsapp" || payload["type"] != "text" {
		t.Errorf("payload = %v", payload)
	}
}

func TestWhatsAppSenderInvalidRecipient(t *testing.T) {
	sender, err := newWhatsAppSender(config.WhatsAppConfig{PhoneNumberID: "123", Token: "tok"}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	_, err = sender.Send(context.Background(), Message{To: []string{"not-a-phone"}, Text: "hi"})
	if err == nil {
		t.Fatal("Send succeeded with invalid recipient, want error")
	}
}

func TestWhatsAppSenderAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid OAuth access token"}}`))
	}))
	defer srv.Close()

	orig := whatsAppBaseURL
	whatsAppBaseURL = srv.URL
	defer func() { whatsAppBaseURL = orig }()

	sender, _ := newWhatsAppSender(config.WhatsAppConfig{PhoneNumberID: "123", Token: "tok"}, testLogger())
	_, err := sender.Send(context.Background(), Message{To: []string{"+393331234567"}, Text: "hi"})
	if err == nil {
		t.Fatal("Send succeeded, want error")
	}
}

func TestWhatsAppSenderRequiredConfig(t *testing.T) {
	if _, err := newWhatsAppSender(config.WhatsAppConfig{}, testLogger()); err == nil {
		t.Fatal("expected error for missing phone number id/token")
	}
}
