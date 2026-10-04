package email

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
)

// LogSender "delivers" by logging the message. It is the default adapter and is
// ideal for development, where no SMTP server is available.
type LogSender struct {
	from   string
	logger *slog.Logger
}

func newLogSender(from string, logger *slog.Logger) *LogSender {
	return &LogSender{from: from, logger: logger}
}

// Send implements Sender.
func (s *LogSender) Send(ctx context.Context, msg Message) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id := uuid.NewString()
	s.logger.Info("email sent via log adapter",
		"message_id", id,
		"from", s.from,
		"to", msg.To,
		"subject", msg.Subject,
		"text_length", len(msg.Text),
		"html_length", len(msg.HTML),
	)
	return id, nil
}
