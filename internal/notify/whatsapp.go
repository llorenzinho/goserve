package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"goserve/internal/config"
)

// whatsAppBaseURL is the WhatsApp Cloud API base URL (var for test override).
var whatsAppBaseURL = "https://graph.facebook.com/v19.0"

// e164Regex validates an international phone number (digits, optional leading +).
var e164Regex = regexp.MustCompile(`^\+?[1-9]\d{6,14}$`)

// WhatsAppSender delivers messages through the WhatsApp Business Cloud API.
// Recipients are E.164 phone numbers supplied in the request (or the
// configured notify.whatsapp.to as a default).
type WhatsAppSender struct {
	phoneNumberID string
	token         string
	to            []string
	client        *http.Client
	logger        *slog.Logger
}

func newWhatsAppSender(cfg config.WhatsAppConfig, logger *slog.Logger) (*WhatsAppSender, error) {
	if cfg.PhoneNumberID == "" {
		return nil, fmt.Errorf("whatsapp channel requires notify.whatsapp.phone_number_id")
	}
	if cfg.Token == "" {
		return nil, fmt.Errorf("whatsapp channel requires notify.whatsapp.token")
	}
	return &WhatsAppSender{
		phoneNumberID: cfg.PhoneNumberID,
		token:         cfg.Token,
		to:            cfg.To,
		client:        &http.Client{Timeout: 15 * time.Second},
		logger:        logger,
	}, nil
}

type whatsAppText struct {
	Body string `json:"body"`
}

type whatsAppMessage struct {
	MessagingProduct string       `json:"messaging_product"`
	To               string       `json:"to"`
	Type             string       `json:"type"`
	Text             whatsAppText `json:"text,omitempty"`
}

type whatsAppResponse struct {
	Messages []struct {
		ID string `json:"id"`
	} `json:"messages"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Send delivers a text message to every recipient. WhatsApp only supports free
// text inside an open (24h) session window; template messages are out of scope.
func (s *WhatsAppSender) Send(ctx context.Context, msg Message) (string, error) {
	body := msg.Text
	if body == "" {
		body = msg.HTML
	}
	if body == "" {
		return "", fmt.Errorf("whatsapp message requires text or html")
	}

	recipients := msg.To
	if len(recipients) == 0 {
		recipients = s.to
	}
	if len(recipients) == 0 {
		return "", fmt.Errorf("whatsapp message has no recipients (to or notify.whatsapp.to)")
	}
	for _, r := range recipients {
		if !e164Regex.MatchString(r) {
			return "", fmt.Errorf("whatsapp recipient %q is not a valid E.164 number", r)
		}
	}

	lastID := ""
	for i, to := range recipients {
		id, err := s.sendOne(ctx, to, body)
		if err != nil {
			return "", err
		}
		// Recipients are identified by position: phone numbers are personal data.
		s.logger.Info("notification sent via whatsapp",
			"recipient", i+1, "recipients", len(recipients), "message_id", id)
		lastID = id
	}
	return lastID, nil
}

func (s *WhatsAppSender) sendOne(ctx context.Context, to, body string) (string, error) {
	payload, err := json.Marshal(whatsAppMessage{
		MessagingProduct: "whatsapp",
		To:               to,
		Type:             "text",
		Text:             whatsAppText{Body: body},
	})
	if err != nil {
		return "", fmt.Errorf("marshal whatsapp request: %w", err)
	}
	url := fmt.Sprintf("%s/%s/messages", whatsAppBaseURL, s.phoneNumberID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build whatsapp request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("whatsapp api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read whatsapp response: %w", err)
	}
	var out whatsAppResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("decode whatsapp response: %w", err)
	}
	if out.Error != nil {
		return "", fmt.Errorf("whatsapp api error: %s", strings.TrimSpace(out.Error.Message))
	}
	if len(out.Messages) == 0 {
		return "", fmt.Errorf("whatsapp api returned no message id: %s", strings.TrimSpace(string(respBody)))
	}

	id := out.Messages[0].ID
	return id, nil
}
