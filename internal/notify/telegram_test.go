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

func TestTelegramSender(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42}}`))
	}))
	defer srv.Close()

	orig := telegramBaseURL
	telegramBaseURL = srv.URL
	defer func() { telegramBaseURL = orig }()

	sender, err := newTelegramSender(config.TelegramConfig{
		BotToken: "tok",
		ChatIDs:  []string{"-100123"},
	}, testLogger())
	if err != nil {
		t.Fatalf("newTelegramSender: %v", err)
	}

	id, err := sender.Send(context.Background(), Message{
		To:   []string{"-100999"},
		Text: "hello",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if id != "42" {
		t.Errorf("id = %q, want 42", id)
	}
	if gotPath != "/bottok/sendMessage" {
		t.Errorf("path = %q", gotPath)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("payload not json: %v", err)
	}
	if payload["chat_id"] != "-100999" || payload["text"] != "hello" {
		t.Errorf("payload = %v", payload)
	}
}

func TestTelegramSenderUsesConfiguredChatIDs(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer srv.Close()

	orig := telegramBaseURL
	telegramBaseURL = srv.URL
	defer func() { telegramBaseURL = orig }()

	sender, err := newTelegramSender(config.TelegramConfig{BotToken: "tok", ChatIDs: []string{"-100", "-200"}}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	_, err = sender.Send(context.Background(), Message{Text: "hi"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(gotBody), &payload)
	if payload["chat_id"] != "-200" { // last configured chat id wins as the returned id
		t.Errorf("payload = %v", payload)
	}
}

func TestTelegramSenderAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"description":"chat not found"}`))
	}))
	defer srv.Close()

	orig := telegramBaseURL
	telegramBaseURL = srv.URL
	defer func() { telegramBaseURL = orig }()

	sender, _ := newTelegramSender(config.TelegramConfig{BotToken: "tok", ChatIDs: []string{"-100"}}, testLogger())
	_, err := sender.Send(context.Background(), Message{To: []string{"-100"}, Text: "hi"})
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("err = %v, want chat not found", err)
	}
}

func TestTelegramSenderRequiredToken(t *testing.T) {
	if _, err := newTelegramSender(config.TelegramConfig{}, testLogger()); err == nil {
		t.Fatal("expected error for empty bot token")
	}
}
