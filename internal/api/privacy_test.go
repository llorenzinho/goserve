package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSendNotifyKeepsPersonalDataOutOfLogs pins the guarantee that neither an
// accepted nor a failed notification writes a recipient identifier or the
// subject to the log — including provider errors that echo the address back.
func TestSendNotifyKeepsPersonalDataOutOfLogs(t *testing.T) {
	const (
		addr    = "mario@example.com"
		name    = "Mario Rossi"
		subject = "Richiesta di contatto da Mario Rossi"
		body    = `{"to":["Mario Rossi <mario@example.com>"],"subject":"` + subject + `","text":"ciao"}`
	)

	tests := []struct {
		name string
		err  error
	}{
		{name: "accepted"},
		{name: "provider error echoing the recipient", err: errors.New("resend api returned 422: invalid to: " + addr)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf strings.Builder
			h := NewHandlers(slog.New(slog.NewJSONHandler(&buf, nil)))

			req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(body))
			req = siteRequest(req, newTestSite(&fakeSender{id: "msg-1", err: tt.err}, &fakeStore{}))
			h.SendNotify(httptest.NewRecorder(), req)

			out := buf.String()
			if out == "" {
				t.Fatal("SendNotify logged nothing")
			}
			for _, leak := range []string{addr, name, "contatto"} {
				if strings.Contains(out, leak) {
					t.Errorf("log leaked %q: %s", leak, out)
				}
			}
			if !strings.Contains(out, `"recipients":1`) {
				t.Errorf("log should carry the recipient count: %s", out)
			}
		})
	}
}
