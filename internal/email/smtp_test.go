package email

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"goserve/internal/config"
)

func TestSMTPSender(t *testing.T) {
	received := make(chan string, 1)
	serverErr := make(chan error, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go serveOneSMTP(ln, received, serverErr)

	port := ln.Addr().(*net.TCPAddr).Port
	cfg := config.EmailConfig{
		Adapter: config.EmailAdapterSMTP,
		From:    "sender@example.com",
		SMTP: config.SMTPConfig{
			Host: "127.0.0.1",
			Port: port,
		},
	}
	sender, err := newSMTPSender(cfg, testLogger())
	if err != nil {
		t.Fatalf("newSMTPSender: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := sender.Send(ctx, Message{
		To:      []string{"receiver@example.com"},
		Subject: "Hello",
		Text:    "Plain body",
		HTML:    "<p>Rich body</p>",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if id == "" {
		t.Error("Send returned empty id")
	}

	select {
	case msg := <-received:
		assertContains(t, msg, "From: sender@example.com")
		assertContains(t, msg, "To: receiver@example.com")
		assertContains(t, msg, "Subject: Hello")
		assertContains(t, msg, "Content-Type: multipart/alternative")
		assertContains(t, msg, "Plain body")
		assertContains(t, msg, "<p>Rich body</p>")
	case err := <-serverErr:
		t.Fatalf("fake smtp server: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for message")
	}
}

func TestSMTPSenderPlainText(t *testing.T) {
	received := make(chan string, 1)
	serverErr := make(chan error, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go serveOneSMTP(ln, received, serverErr)

	port := ln.Addr().(*net.TCPAddr).Port
	sender, err := newSMTPSender(config.EmailConfig{
		Adapter: config.EmailAdapterSMTP,
		From:    "sender@example.com",
		SMTP:    config.SMTPConfig{Host: "127.0.0.1", Port: port},
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}

	_, err = sender.Send(context.Background(), Message{
		To:      []string{"receiver@example.com"},
		Subject: "Plain only",
		Text:    "just text",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case msg := <-received:
		assertContains(t, msg, "Content-Type: text/plain; charset=utf-8")
		assertContains(t, msg, "just text")
	case err := <-serverErr:
		t.Fatalf("fake smtp server: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for message")
	}
}

func assertContains(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("message does not contain %q:\n%s", needle, haystack)
	}
}

// serveOneSMTP accepts a single connection and answers a minimal SMTP dialogue
// without STARTTLS, capturing the DATA payload.
func serveOneSMTP(ln net.Listener, received chan<- string, errCh chan<- error) {
	conn, err := ln.Accept()
	if err != nil {
		errCh <- err
		return
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		errCh <- err
		return
	}

	r := bufio.NewReader(conn)
	reply := func(line string) {
		if _, err := io.WriteString(conn, line); err != nil {
			errCh <- err
		}
	}
	reply("220 fake ESMTP\r\n")

	var data strings.Builder
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			errCh <- err
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		switch {
		case inData:
			if line == ".\r\n" {
				inData = false
				reply("250 OK queued\r\n")
			} else {
				data.WriteString(line)
			}
		case strings.HasPrefix(cmd, "EHLO"):
			reply("250-fake\r\n250 OK\r\n")
		case strings.HasPrefix(cmd, "MAIL FROM"):
			reply("250 OK\r\n")
		case strings.HasPrefix(cmd, "RCPT TO"):
			reply("250 OK\r\n")
		case cmd == "DATA":
			inData = true
			reply("354 End data with <CR><LF>.<CR><LF>\r\n")
		case cmd == "QUIT":
			reply("221 Bye\r\n")
			received <- data.String()
			return
		default:
			reply("250 OK\r\n")
		}
	}
}
