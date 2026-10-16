// Package validate provides the application-wide go-playground/validator
// engine and the custom tag validators shared by configuration and API
// validation. It is a single source of truth so every package uses the same
// validator configuration.
package validate

import (
	"net/mail"
	"net/netip"
	"reflect"
	"regexp"
	"strings"

	"github.com/go-playground/validator/v10"
)

// Engine is the configured validator instance. It is built once at package
// initialization and reused everywhere; package-level state is safe here
// because the engine is immutable after setup.
var Engine = newEngine()

func newEngine() *validator.Validate {
	v := validator.New()
	if err := v.RegisterValidation("address", isEmailAddress); err != nil {
		panic(err)
	}
	if err := v.RegisterValidation("ip_prefix", isIPPrefix); err != nil {
		panic(err)
	}
	if err := v.RegisterValidation("hostname", isHostname); err != nil {
		panic(err)
	}
	return v
}

// isEmailAddress validates a single email address. Unlike the built-in "email"
// tag it also accepts the display-name form ("Name <a@example.com>"), matching
// the standard library's mail.ParseAddress.
func isEmailAddress(fl validator.FieldLevel) bool {
	f := fl.Field()
	if f.Kind() != reflect.String {
		return false
	}
	_, err := mail.ParseAddress(f.String())
	return err == nil
}

// isIPPrefix validates a single IP address or CIDR prefix, e.g. "192.168.1.5"
// or "10.0.0.0/8". Used for usage.trusted_proxies.
func isIPPrefix(fl validator.FieldLevel) bool {
	f := fl.Field()
	if f.Kind() != reflect.String {
		return false
	}
	s := f.String()
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	return false
}

// hostnameLabel matches a single DNS label: lowercase letters, digits and
// hyphens, starting and ending alphanumeric.
var hostnameLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// isHostname validates a lowercase DNS hostname (no port, no protocol), e.g.
// "dge.ferroeacciaio.it". Used for the sites map keys.
func isHostname(fl validator.FieldLevel) bool {
	f := fl.Field()
	if f.Kind() != reflect.String {
		return false
	}
	s := strings.TrimSuffix(f.String(), ".")
	if s == "" || len(s) > 253 || s != strings.ToLower(s) {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !hostnameLabel.MatchString(label) {
			return false
		}
	}
	return true
}
