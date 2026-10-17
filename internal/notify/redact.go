package notify

import (
	"fmt"
	"net/mail"
	"strings"
)

// RedactRecipients rewrites every occurrence of a recipient identifier in s to
// a positional placeholder (#1, #2, ...).
//
// Providers echo the offending recipient back in their error responses ("invalid
// to: a@example.com") and those errors are logged. Logs are not a place for
// personal data, so the identifier is scrubbed before it gets there: the
// placeholder keeps the message debuggable (which recipient failed) without
// leaking the address, phone number or chat id.
func RedactRecipients(s string, recipients []string) string {
	for i, r := range recipients {
		ph := fmt.Sprintf("#%d", i+1)
		for _, form := range recipientForms(r) {
			s = strings.ReplaceAll(s, form, ph)
		}
	}
	return s
}

// recipientForms lists the spellings a recipient can take in an error message:
// the raw configured value, plus the bare address and the display name of an
// RFC 5322 mailbox, because "Name <a@b>" is usually reported as just one of them.
func recipientForms(r string) []string {
	r = strings.TrimSpace(r)
	if r == "" {
		return nil
	}
	forms := []string{r}
	addr, err := mail.ParseAddress(r)
	if err != nil {
		return forms
	}
	if addr.Address != "" && addr.Address != r {
		forms = append(forms, addr.Address)
	}
	if addr.Name != "" && addr.Name != r {
		forms = append(forms, addr.Name)
	}
	return forms
}
