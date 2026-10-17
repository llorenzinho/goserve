package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"goserve/internal/config"
)

// SMTPSender delivers messages through a net/smtp server, opportunistically
// upgrading to STARTTLS and authenticating when the server supports it.
type SMTPSender struct {
	cfg    config.EmailConfig
	logger *slog.Logger
}

func newSMTPSender(cfg config.EmailConfig, logger *slog.Logger) (*SMTPSender, error) {
	if cfg.SMTP.Host == "" {
		return nil, fmt.Errorf("smtp adapter requires notify.email.smtp.host")
	}
	return &SMTPSender{cfg: cfg, logger: logger}, nil
}

// Send implements Sender.
func (s *SMTPSender) Send(ctx context.Context, msg Message) (string, error) {
	// The envelope uses bare addresses; display names only belong in headers.
	from, err := mail.ParseAddress(s.cfg.From)
	if err != nil {
		return "", fmt.Errorf("parse from address: %w", err)
	}
	recips := make([]string, 0, len(msg.To))
	for _, to := range msg.To {
		addr, perr := mail.ParseAddress(to)
		if perr != nil {
			return "", fmt.Errorf("parse recipient %q: %w", to, perr)
		}
		recips = append(recips, addr.Address)
	}

	addr := net.JoinHostPort(s.cfg.SMTP.Host, strconv.Itoa(s.cfg.SMTP.Port))

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("dial smtp %s: %w", addr, err)
	}

	client, err := smtp.NewClient(conn, s.cfg.SMTP.Host)
	if err != nil {
		_ = conn.Close()
		return "", fmt.Errorf("smtp handshake: %w", err)
	}
	defer func() { _ = client.Close() }()

	if err := s.tryUpgradeTLS(client); err != nil {
		return "", err
	}

	if s.cfg.SMTP.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.SMTP.Username, s.cfg.SMTP.Password, s.cfg.SMTP.Host)
		if err := client.Auth(auth); err != nil {
			return "", fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(from.Address); err != nil {
		return "", fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	for _, to := range recips {
		if err := client.Rcpt(to); err != nil {
			return "", fmt.Errorf("smtp RCPT TO %s: %w", to, err)
		}
	}

	writer, err := client.Data()
	if err != nil {
		return "", fmt.Errorf("smtp DATA: %w", err)
	}
	body := buildMIME(s.cfg.From, msg)
	if _, err := writer.Write(body); err != nil {
		_ = writer.Close()
		return "", fmt.Errorf("write message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("finish DATA: %w", err)
	}
	if err := client.Quit(); err != nil {
		return "", fmt.Errorf("smtp QUIT: %w", err)
	}

	id := uuid.NewString()
	s.logger.Info("notification sent via smtp",
		"message_id", id,
		"from", s.cfg.From,
		"to", msg.To,
		"subject", msg.Subject,
		"server", s.cfg.SMTP.Host,
	)
	return id, nil
}

func (s *SMTPSender) tryUpgradeTLS(client *smtp.Client) error {
	if ok, _ := client.Extension("STARTTLS"); !ok {
		return nil
	}
	tlsCfg := &tls.Config{
		ServerName: s.cfg.SMTP.Host,
		// InsecureSkipVerify is opt-in via config for local/dev SMTP servers.
		InsecureSkipVerify: s.cfg.SMTP.InsecureSkipVerify, //nolint:gosec
	}
	if err := client.StartTLS(tlsCfg); err != nil {
		return fmt.Errorf("smtp STARTTLS: %w", err)
	}
	return nil
}

// buildMIME renders the RFC 5322 message with correct headers. When both text
// and HTML bodies are present they are packaged as a multipart/alternative.
func buildMIME(from string, msg Message) []byte {
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	tw := textproto.NewWriter(bw)

	// Header writes go into an in-memory buffer; errors are not actionable.
	header := func(format string, args ...any) { _ = tw.PrintfLine(format, args...) }

	header("From: %s", from)
	header("To: %s", strings.Join(msg.To, ", "))
	header("Subject: %s", encodeHeader(msg.Subject))
	header("Date: %s", time.Now().Format(time.RFC1123Z))
	header("MIME-Version: 1.0")

	if msg.Text != "" && msg.HTML != "" {
		mw := multipart.NewWriter(&buf)
		header("Content-Type: multipart/alternative; boundary=%q", mw.Boundary())
		header("")
		_ = bw.Flush()

		writePart := func(contentType, body string) {
			h := make(textproto.MIMEHeader)
			h.Set("Content-Type", contentType)
			pw, _ := mw.CreatePart(h)
			_, _ = pw.Write([]byte(body))
		}
		writePart("text/plain; charset=utf-8", msg.Text)
		writePart("text/html; charset=utf-8", msg.HTML)
		_ = mw.Close()
	} else {
		contentType, body := "text/plain; charset=utf-8", msg.Text
		if msg.Text == "" {
			contentType, body = "text/html; charset=utf-8", msg.HTML
		}
		header("Content-Type: %s", contentType)
		header("")
		_, _ = bw.WriteString(body)
	}
	_ = bw.Flush()
	return buf.Bytes()
}

func encodeHeader(s string) string {
	return mime.QEncoding.Encode("utf-8", sanitizeHeaderValue(s))
}

// sanitizeHeaderValue strips CR/LF so user input cannot inject headers.
func sanitizeHeaderValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
}
