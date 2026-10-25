// Package validate provides the application-wide go-playground/validator
// engine and the custom tag validators shared by configuration and API
// validation. It is a single source of truth so every package uses the same
// validator configuration.
package validate

import (
	"net/netip"
	"net/url"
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
	if err := v.RegisterValidation("ip_prefix", isIPPrefix); err != nil {
		panic(err)
	}
	if err := v.RegisterValidation("hostname", isHostname); err != nil {
		panic(err)
	}
	if err := v.RegisterValidation("route_prefix", isRoutePrefix); err != nil {
		panic(err)
	}
	if err := v.RegisterValidation("cors_origin", isCORSOrigin); err != nil {
		panic(err)
	}
	if err := v.RegisterValidation("header_name", isHeaderName); err != nil {
		panic(err)
	}
	return v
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

// routePrefix matches one or more "/segment" parts made of unreserved URL
// characters, so a prefix can never carry router wildcards (":" or "*"),
// dot-segments, encoded bytes or a trailing slash.
var routePrefix = regexp.MustCompile(`^(/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)+$`)

// isRoutePrefix validates a gateway route prefix, e.g. "/api/orders".
func isRoutePrefix(fl validator.FieldLevel) bool {
	f := fl.Field()
	if f.Kind() != reflect.String {
		return false
	}
	s := f.String()
	if !routePrefix.MatchString(s) {
		return false
	}
	for _, seg := range strings.Split(s[1:], "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// isCORSOrigin validates a CORS origin: "*" or a bare scheme://host[:port]
// with an http(s) scheme and no path, query or credentials.
func isCORSOrigin(fl validator.FieldLevel) bool {
	f := fl.Field()
	if f.Kind() != reflect.String {
		return false
	}
	s := f.String()
	if s == "*" {
		return true
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

// headerToken matches an RFC 9110 field-name token.
var headerToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// isHeaderName validates an HTTP header field name, e.g. "X-Request-ID".
func isHeaderName(fl validator.FieldLevel) bool {
	f := fl.Field()
	return f.Kind() == reflect.String && headerToken.MatchString(f.String())
}
