package notify

import (
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactRecipients(t *testing.T) {
	tests := []struct {
		name string
		in   string
		to   []string
		want string
	}{
		{
			name: "bare email echoed by the provider",
			in:   "resend api returned 422: invalid to: a@example.com",
			to:   []string{"a@example.com"},
			want: "resend api returned 422: invalid to: #1",
		},
		{
			name: "mailbox display name and address",
			in:   `parse recipient "Mario Rossi <mario@example.com>": bad address`,
			to:   []string{"Mario Rossi <mario@example.com>"},
			want: `parse recipient "#1": bad address`,
		},
		{
			name: "phone number",
			in:   `whatsapp recipient "+393406981064" is not a valid E.164 number`,
			to:   []string{"+393406981064"},
			want: `whatsapp recipient "#1" is not a valid E.164 number`,
		},
		{
			name: "positions are preserved with several recipients",
			in:   "failed for b@example.com after a@example.com",
			to:   []string{"a@example.com", "b@example.com"},
			want: "failed for #2 after #1",
		},
		{
			name: "unrelated error is left alone",
			in:   "telegram api error: chat not found",
			to:   []string{"12345"},
			want: "telegram api error: chat not found",
		},
		{
			name: "empty recipient is ignored",
			in:   "some error",
			to:   []string{""},
			want: "some error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactRecipients(tt.in, tt.to); got != tt.want {
				t.Errorf("RedactRecipients() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestLogSenderKeepsPersonalDataOutOfLogs pins the guarantee that the default
// channel logs the shape of a notification (how many recipients, how long the
// bodies are) but never a recipient identifier nor the subject, which routinely
// carries the sender's name.
func TestLogSenderKeepsPersonalDataOutOfLogs(t *testing.T) {
	var buf strings.Builder
	s := newLogSender("dge <no-reply@example.com>", slog.New(slog.NewJSONHandler(&buf, nil)))

	if _, err := s.Send(context.Background(), Message{
		To:      []string{"Mario Rossi <mario@example.com>"},
		Subject: "Richiesta di contatto da Mario Rossi",
		Text:    "body",
		HTML:    "<p>body</p>",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	out := buf.String()
	if out == "" {
		t.Fatal("Send logged nothing")
	}
	for _, leak := range []string{"mario@example.com", "Mario Rossi", "contatto"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaked %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, `"recipients":1`) {
		t.Errorf("log should report the recipient count: %s", out)
	}
}
