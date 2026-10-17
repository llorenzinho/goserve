package notify

import (
	"testing"

	"goserve/internal/config"
)

func TestNewUnknownChannel(t *testing.T) {
	_, err := New(config.NotifyConfig{Channel: "carrier-pigeon"}, testLogger())
	if err == nil {
		t.Fatal("expected error for unknown channel")
	}
}

func TestNewEmailInvalidFrom(t *testing.T) {
	_, err := New(config.NotifyConfig{
		Channel: config.NotifyChannelEmail,
		Email:   config.EmailConfig{Adapter: config.EmailAdapterLog, From: "not-an-address"},
	}, testLogger())
	if err == nil {
		t.Fatal("expected error for invalid from address")
	}
}

func TestNewEmailLog(t *testing.T) {
	s, err := New(config.NotifyConfig{
		Channel: config.NotifyChannelEmail,
		Email:   config.EmailConfig{Adapter: config.EmailAdapterLog, From: "goserve <no-reply@example.com>"},
	}, testLogger())
	if err != nil {
		t.Fatalf("New(email/log): %v", err)
	}
	if _, ok := s.(*LogSender); !ok {
		t.Errorf("got %T, want *LogSender", s)
	}
}

func TestNewTelegram(t *testing.T) {
	s, err := New(config.NotifyConfig{
		Channel:  config.NotifyChannelTelegram,
		Telegram: config.TelegramConfig{BotToken: "123:abc"},
	}, testLogger())
	if err != nil {
		t.Fatalf("New(telegram): %v", err)
	}
	if _, ok := s.(*TelegramSender); !ok {
		t.Errorf("got %T, want *TelegramSender", s)
	}
}

func TestNewWhatsApp(t *testing.T) {
	s, err := New(config.NotifyConfig{
		Channel:  config.NotifyChannelWhatsApp,
		WhatsApp: config.WhatsAppConfig{PhoneNumberID: "123", Token: "tok"},
	}, testLogger())
	if err != nil {
		t.Fatalf("New(whatsapp): %v", err)
	}
	if _, ok := s.(*WhatsAppSender); !ok {
		t.Errorf("got %T, want *WhatsAppSender", s)
	}
}
