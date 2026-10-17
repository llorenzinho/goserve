package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"goserve/internal/config"
)

// ResendSender delivers messages through the Resend HTTP API.
type ResendSender struct {
	apiKey  string
	baseURL string
	from    string
	client  *http.Client
	logger  *slog.Logger
}

func newResendSender(cfg config.EmailConfig, logger *slog.Logger) (*ResendSender, error) {
	if cfg.Resend.APIKey == "" {
		return nil, fmt.Errorf("resend adapter requires notify.email.resend.api_key")
	}
	baseURL := cfg.Resend.BaseURL
	if baseURL == "" {
		baseURL = "https://api.resend.com"
	}
	return &ResendSender{
		apiKey:  cfg.Resend.APIKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		from:    cfg.From,
		client:  &http.Client{Timeout: 15 * time.Second},
		logger:  logger,
	}, nil
}

type resendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text,omitempty"`
	HTML    string   `json:"html,omitempty"`
}

type resendResponse struct {
	ID string `json:"id"`
}

// Send implements Sender.
func (s *ResendSender) Send(ctx context.Context, msg Message) (string, error) {
	payload, err := json.Marshal(resendRequest{
		From:    s.from,
		To:      msg.To,
		Subject: msg.Subject,
		Text:    msg.Text,
		HTML:    msg.HTML,
	})
	if err != nil {
		return "", fmt.Errorf("marshal resend request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/emails", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build resend request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.apiKey)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("resend api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("resend api returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	if readErr != nil {
		return "", fmt.Errorf("read resend response: %w", readErr)
	}

	var out resendResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode resend response: %w", err)
	}

	s.logger.Info("notification sent via resend",
		"message_id", out.ID,
		"from", s.from,
		"to", msg.To,
		"subject", msg.Subject,
	)
	return out.ID, nil
}
