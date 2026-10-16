// Package api implements the HTTP handlers exposed by the server: health,
// email sending and per-client usage.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-playground/validator/v10"

	"goserve/internal/email"
	"goserve/internal/middleware"
	"goserve/internal/validate"
)

const maxEmailBody = 1 << 20 // 1 MiB

// Handlers bundles the dependencies of every API route. Sender and usage
// budget come from the site resolved by the middleware chain.
type Handlers struct {
	logger *slog.Logger
}

// NewHandlers wires the API surface.
func NewHandlers(logger *slog.Logger) *Handlers {
	return &Handlers{logger: logger}
}

// sendEmailRequest is the accepted JSON payload for POST /api/v1/email. Its
// validation rules are declared as validator tags; at least one of text/html
// is enforced with required_without. The recipient cap is enforced separately
// from configuration so the limit stays operator-tunable.
type sendEmailRequest struct {
	To      []string `json:"to" validate:"required,min=1,dive,address"`
	Subject string   `json:"subject" validate:"required,max=512"`
	Text    string   `json:"text,omitempty" validate:"required_without=HTML"`
	HTML    string   `json:"html,omitempty" validate:"required_without=Text"`
}

// Health reports process liveness.
func (h *Handlers) Health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// SendEmail validates and dispatches an email through the resolved site's
// sender, enforcing the site's per-request recipient cap.
func (h *Handlers) SendEmail(w http.ResponseWriter, r *http.Request) {
	site, ok := middleware.SiteFrom(r.Context())
	if !ok || site == nil {
		http.Error(w, "site not resolved", http.StatusServiceUnavailable)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxEmailBody))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req sendEmailRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if n := site.Limiter.MaxRecipientsPerRequest(); len(req.To) > n {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("to: too many recipients (max %d)", n))
		return
	}
	if err := validateSendRequest(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	msg := email.Message{
		To:      req.To,
		Subject: req.Subject,
		Text:    req.Text,
		HTML:    req.HTML,
	}
	id, err := site.Sender.Send(ctx, msg)
	if err != nil {
		h.logger.Error("email send failed", "error", err, "to", msg.To)
		writeJSONError(w, http.StatusBadGateway, "failed to send email")
		return
	}

	h.logger.Info("email accepted", "message_id", id, "to", msg.To, "subject", msg.Subject)
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "queued", "id": id})
}

// Usage reports the current email usage for the resolved site and client.
func (h *Handlers) Usage(w http.ResponseWriter, r *http.Request) {
	site, ok := middleware.SiteFrom(r.Context())
	if !ok || site == nil {
		http.Error(w, "site not resolved", http.StatusServiceUnavailable)
		return
	}
	clientID := site.Limiter.ClientID(r)
	res, err := site.Limiter.Usage(r.Context(), r)
	if err != nil {
		h.logger.Error("usage query failed", "error", err, "client_id", clientID)
		writeJSONError(w, http.StatusServiceUnavailable, "usage store unavailable")
		return
	}
	remaining := res.Remaining()
	writeJSON(w, http.StatusOK, map[string]any{
		"client_id": clientID,
		"usage": map[string]any{
			"used":      res.Count,
			"limit":     res.Limit,
			"remaining": remaining,
			"window":    res.Window.String(),
		},
	})
}

// validateSendRequest runs the request through the shared validator and maps the
// failing tags to concise, user-facing messages.
func validateSendRequest(req *sendEmailRequest) error {
	if err := validate.Engine.Struct(req); err != nil {
		return describeValidationErrors(err)
	}
	return nil
}

func describeValidationErrors(err error) error {
	var verr validator.ValidationErrors
	if !errors.As(err, &verr) {
		return err
	}
	seen := make(map[string]struct{}, len(verr))
	msgs := make([]string, 0, len(verr))
	for _, fe := range verr {
		m := describeFieldError(fe)
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		msgs = append(msgs, m)
	}
	return errors.New(strings.Join(msgs, "; "))
}

func describeFieldError(fe validator.FieldError) string {
	switch {
	case fe.Tag() == "required_without":
		return "text or html body is required"
	case fe.Field() == "To" && (fe.Tag() == "required" || fe.Tag() == "min"):
		return "to is required"
	case fe.Tag() == "address":
		return fmt.Sprintf("to: %q is not a valid email address", fe.Value())
	case fe.Field() == "Subject" && fe.Tag() == "required":
		return "subject is required"
	case fe.Field() == "Subject" && fe.Tag() == "max":
		return "subject is too long (max 512 chars)"
	default:
		return fe.Error()
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
