package config

import (
	"net/mail"
	"reflect"
	"regexp"
	"strings"

	"github.com/go-playground/validator/v10"
)

// engine is the deployment-config validator. It is shared within this package
// and configured once at initialization.
var engine = newEngine()

func newEngine() *validator.Validate {
	v := validator.New()
	// Surface mapstructure names (e.g. "proxy_url") in validation messages
	// instead of Go field names ("ProxyURL").
	v.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name, _, _ := strings.Cut(fld.Tag.Get("mapstructure"), ",")
		if name == "" {
			return fld.Name
		}
		return name
	})
	mustRegister(v, "address", isEmailAddress)
	mustRegister(v, "service_name", isServiceName)
	mustRegister(v, "hostname", isHostname)
	return v
}

func mustRegister(v *validator.Validate, tag string, fn validator.Func) {
	if err := v.RegisterValidation(tag, fn); err != nil {
		panic(err)
	}
}

// isEmailAddress accepts a plain address or a display-name form, mirroring the
// application's "address" validator.
func isEmailAddress(fl validator.FieldLevel) bool {
	f := fl.Field()
	if f.Kind() != reflect.String {
		return false
	}
	_, err := mail.ParseAddress(f.String())
	return err == nil
}

// serviceNameRegex mirrors the Cloud Run service-name constraint: lowercase
// letters, digits and hyphens, starting with a letter and ending alphanumeric.
var serviceNameRegex = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

// isServiceName validates a Cloud Run service name.
func isServiceName(fl validator.FieldLevel) bool {
	return serviceNameRegex.MatchString(fl.Field().String())
}

// hostnameLabel matches a single DNS label.
var hostnameLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// isHostname validates a lowercase DNS hostname (no port, no protocol).
func isHostname(fl validator.FieldLevel) bool {
	if fl.Field().Kind() != reflect.String {
		return false
	}
	s := strings.TrimSuffix(fl.Field().String(), ".")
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
