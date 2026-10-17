// Package notify delivers notifications through pluggable channels selected by
// config: log, email (smtp/resend/log), telegram and whatsapp.
//
// The Sender interface is the only contract consumers see. A channel is chosen
// per site by notify.channel, so swapping the delivery backend is purely a
// configuration change.
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/mail"

	"goserve/internal/config"
)

// Message is a canonical, channel-agnostic notification.
//
// To holds channel-specific recipients: email addresses (email channel), chat
// ids (telegram) or E.164 phone numbers (whatsapp). For telegram/whatsapp the
// configured chat_ids/to act as the default targets when To is empty.
type Message struct {
	// To is one or more recipient identifiers for this notification.
	To []string
	// Subject of the message (email only; other channels may ignore it).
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

// New builds the sender for the configured channel.
func New(cfg config.NotifyConfig, logger *slog.Logger) (Sender, error) {
	switch cfg.Channel {
	case config.NotifyChannelLog:
		return newLogSender("log", logger), nil
	case config.NotifyChannelEmail:
		if _, err := mail.ParseAddress(cfg.Email.From); err != nil {
			return nil, fmt.Errorf("notify.email.from %q is not a valid address: %w", cfg.Email.From, err)
		}
		switch cfg.Email.Adapter {
		case config.EmailAdapterLog:
			return newLogSender(cfg.Email.From, logger), nil
		case config.EmailAdapterSMTP:
			return newSMTPSender(cfg.Email, logger)
		case config.EmailAdapterResend:
			return newResendSender(cfg.Email, logger)
		default:
			return nil, fmt.Errorf("unknown email adapter %q (supported: %s, %s, %s)",
				cfg.Email.Adapter, config.EmailAdapterLog, config.EmailAdapterSMTP, config.EmailAdapterResend)
		}
	case config.NotifyChannelTelegram:
		return newTelegramSender(cfg.Telegram, logger)
	case config.NotifyChannelWhatsApp:
		return newWhatsAppSender(cfg.WhatsApp, logger)
	default:
		return nil, fmt.Errorf("unknown notify channel %q (supported: log, email, telegram, whatsapp)", cfg.Channel)
	}
}
