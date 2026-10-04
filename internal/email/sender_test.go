package email

import (
	"testing"

	"goserve/internal/config"
)

func TestNewSenderUnknownAdapter(t *testing.T) {
	_, err := NewSender(config.EmailConfig{Adapter: "carrier-pigeon"}, testLogger())
	if err == nil {
		t.Fatal("expected error for unknown adapter")
	}
}

func TestNewSenderInvalidFrom(t *testing.T) {
	_, err := NewSender(config.EmailConfig{Adapter: config.EmailAdapterLog, From: "not-an-address"}, testLogger())
	if err == nil {
		t.Fatal("expected error for invalid from address")
	}
}

func TestNewSenderLog(t *testing.T) {
	s, err := NewSender(config.EmailConfig{
		Adapter: config.EmailAdapterLog,
		From:    "goserve <no-reply@example.com>",
	}, testLogger())
	if err != nil {
		t.Fatalf("NewSender(log): %v", err)
	}
	if _, ok := s.(*LogSender); !ok {
		t.Errorf("got %T, want *LogSender", s)
	}
}
