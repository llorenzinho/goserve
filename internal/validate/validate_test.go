package validate

import (
	"testing"
)

func TestIPPrefixValidator(t *testing.T) {
	tt := []struct {
		value string
		ok    bool
	}{
		{"192.168.1.5", true},
		{"10.0.0.0/8", true},
		{"::1", true},
		{"2001:db8::/32", true},
		{"", false},
		{"not-an-ip", false},
		{"10.0.0.0/33", false},
		{"300.1.1.1", false},
	}
	for _, tc := range tt {
		err := Engine.Var(tc.value, "ip_prefix")
		if tc.ok && err != nil {
			t.Errorf("Var(%q, ip_prefix) = %v, want ok", tc.value, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("Var(%q, ip_prefix) = nil, want error", tc.value)
		}
	}
}

func TestHostnameValidator(t *testing.T) {
	tt := []struct {
		value string
		ok    bool
	}{
		{"dge.ferroeacciaio.it", true},
		{"a.example.co.uk", true},
		{"dge.ferroeacciaio.it.", true},
		{"sub-1.example.com", true},
		{"", false},
		{"UPPER.example.com", false},
		{"Not-A-Host!", false},
		{"-bad.example.com", false},
		{"bad-.example.com", false},
		{"https://example.com", false},
		{"example.com:8080", false},
	}
	for _, tc := range tt {
		err := Engine.Var(tc.value, "hostname")
		if tc.ok && err != nil {
			t.Errorf("Var(%q, hostname) = %v, want ok", tc.value, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("Var(%q, hostname) = nil, want error", tc.value)
		}
	}
}

func TestRoutePrefixValidator(t *testing.T) {
	tt := []struct {
		value string
		ok    bool
	}{
		{"/api", true},
		{"/api/orders", true},
		{"/api/v1.2/orders_x~y", true},
		{"", false},
		{"/", false},
		{"api", false},
		{"/api/", false},
		{"/api//orders", false},
		{"/api/:id", false},
		{"/api/*path", false},
		{"/api/..", false},
		{"/api/./x", false},
		{"/api/%2e%2e", false},
	}
	for _, tc := range tt {
		err := Engine.Var(tc.value, "route_prefix")
		if tc.ok && err != nil {
			t.Errorf("Var(%q, route_prefix) = %v, want ok", tc.value, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("Var(%q, route_prefix) = nil, want error", tc.value)
		}
	}
}

func TestCORSOriginValidator(t *testing.T) {
	tt := []struct {
		value string
		ok    bool
	}{
		{"*", true},
		{"https://app.example.com", true},
		{"http://localhost:5173", true},
		{"", false},
		{"app.example.com", false},
		{"https://app.example.com/", false},
		{"https://app.example.com/path", false},
		{"ftp://example.com", false},
		{"https://user@example.com", false},
	}
	for _, tc := range tt {
		err := Engine.Var(tc.value, "cors_origin")
		if tc.ok && err != nil {
			t.Errorf("Var(%q, cors_origin) = %v, want ok", tc.value, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("Var(%q, cors_origin) = nil, want error", tc.value)
		}
	}
}

func TestHeaderNameValidator(t *testing.T) {
	for _, h := range []string{"X-Request-ID", "Authorization", "x_custom"} {
		if err := Engine.Var(h, "header_name"); err != nil {
			t.Errorf("Var(%q, header_name) = %v, want ok", h, err)
		}
	}
	for _, h := range []string{"", "Bad Header", "X-Key:", "X\nY"} {
		if err := Engine.Var(h, "header_name"); err == nil {
			t.Errorf("Var(%q, header_name) = nil, want error", h)
		}
	}
}
