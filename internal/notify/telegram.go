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

// telegramBaseURL is the Telegram Bot API base URL (var for test override).
var telegramBaseURL = "https://api.telegram.org"

// TelegramSender delivers messages through the Telegram Bot API. The bot can
// only message chats it is a member of; recipients are chat ids supplied in
// the request (or the configured notify.telegram.chat_ids as a default).
type TelegramSender struct {
	botToken string
	chatIDs  []string
	client   *http.Client
	logger   *slog.Logger
}

func newTelegramSender(cfg config.TelegramConfig, logger *slog.Logger) (*TelegramSender, error) {
	if cfg.BotToken == "" {
		return nil, fmt.Errorf("telegram channel requires notify.telegram.bot_token")
	}
	return &TelegramSender{
		botToken: cfg.BotToken,
		chatIDs:  cfg.ChatIDs,
		client:   &http.Client{Timeout: 15 * time.Second},
		logger:   logger,
	}, nil
}

type telegramMessage struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode,omitempty"`
}

type telegramResponse struct {
	OK     bool `json:"ok"`
	Result struct {
		MessageID int64 `json:"message_id"`
	} `json:"result"`
	Description string `json:"description"`
}

// Send delivers the text (or HTML) body to every recipient.
func (s *TelegramSender) Send(ctx context.Context, msg Message) (string, error) {
	text := msg.Text
	parseMode := ""
	if text == "" {
		text = msg.HTML
		parseMode = "HTML"
	}
	if text == "" {
		return "", fmt.Errorf("telegram message requires text or html")
	}

	recipients := msg.To
	if len(recipients) == 0 {
		recipients = s.chatIDs
	}
	if len(recipients) == 0 {
		return "", fmt.Errorf("telegram message has no recipients (to or notify.telegram.chat_ids)")
	}

	lastID := ""
	for i, chatID := range recipients {
		id, err := s.sendOne(ctx, chatID, text, parseMode)
		if err != nil {
			return "", err
		}
		// Recipients are identified by position: chat ids are personal data.
		s.logger.Info("notification sent via telegram",
			"recipient", i+1, "recipients", len(recipients), "message_id", id)
		lastID = id
	}
	return lastID, nil
}

func (s *TelegramSender) sendOne(ctx context.Context, chatID, text, parseMode string) (string, error) {
	payload, err := json.Marshal(telegramMessage{ChatID: chatID, Text: text, ParseMode: parseMode})
	if err != nil {
		return "", fmt.Errorf("marshal telegram request: %w", err)
	}
	url := fmt.Sprintf("%s/bot%s/sendMessage", telegramBaseURL, s.botToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build telegram request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("telegram api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read telegram response: %w", err)
	}
	var out telegramResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode telegram response: %w", err)
	}
	if !out.OK {
		return "", fmt.Errorf("telegram api error: %s", strings.TrimSpace(out.Description))
	}

	id := fmt.Sprintf("%d", out.Result.MessageID)
	return id, nil
}
