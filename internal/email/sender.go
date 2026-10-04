// Package email sends messages through pluggable adapters selected by config.
//
// The Sender interface is the only contract consumers see. Adapters are chosen
// at the composition root by email.adapter (log | smtp | resend) so changing the
// delivery backend is purely a configuration change.
package email

import (
	"context"
	"fmt"
	"log/slog"
	"net/mail"

	"goserve/internal/config"
)

// Message is a canonical, adapter-agnostic email.
type Message struct {
	// To is one or more recipient addresses.
	To []string
	// Subject of the message.
	Subject string
	// Text is the plain-text body (optional when HTML is set).
	Text string
	// HTML is the rich body (optional when Text is set).
	HTML string
}

// Sender delivers messages and returns a provider-specific message ID.
type Sender interface {
	Send(ctx context.Context, msg Message) (string, error)
}

// NewSender builds the adapter selected in the configuration.
func NewSender(cfg config.EmailConfig, logger *slog.Logger) (Sender, error) {
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		return nil, fmt.Errorf("email.from %q is not a valid address: %w", cfg.From, err)
	}
	switch cfg.Adapter {
	case config.EmailAdapterLog:
		return newLogSender(cfg.From, logger), nil
	case config.EmailAdapterSMTP:
		return newSMTPSender(cfg, logger)
	case config.EmailAdapterResend:
		return newResendSender(cfg, logger)
	default:
		return nil, fmt.Errorf("unknown email adapter %q (supported: %s, %s, %s)",
			cfg.Adapter, config.EmailAdapterLog, config.EmailAdapterSMTP, config.EmailAdapterResend)
	}
}
