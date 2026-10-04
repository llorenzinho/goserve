package email

import (
	"context"
	"log/slog"
	"strings"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, nil))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func TestLogSender(t *testing.T) {
	s := newLogSender("from@example.com", testLogger())
	id, err := s.Send(context.Background(), Message{
		To:      []string{"a@example.com"},
		Subject: "hi",
		Text:    "body",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if id == "" {
		t.Error("Send returned empty message id")
	}
	if !strings.HasPrefix(id, "00000000-") {
		// uuid v4 has a '4' in the version nibble; just assert non-empty here.
		t.Logf("id = %q (format not asserted)", id)
	}
}
