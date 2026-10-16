package validate

import (
	"testing"
)

func TestAddressValidator(t *testing.T) {
	tt := []struct {
		name  string
		value string
		ok    bool
	}{
		{"plain", "a@example.com", true},
		{"with display name", "Jane Doe <jane@example.com>", true},
		{"subdomain", "x@mail.example.co.uk", true},
		{"empty", "", false},
		{"no at", "not-an-address", false},
		{"no domain", "a@", false},
		{"spaces", "a @example.com", false},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			err := Engine.Var(tc.value, "address")
			if tc.ok && err != nil {
				t.Errorf("Var(%q, address) = %v, want ok", tc.value, err)
			}
			if !tc.ok && err == nil {
				t.Errorf("Var(%q, address) = nil, want error", tc.value)
			}
		})
	}
}

func TestAddressValidatorOnlyStrings(t *testing.T) {
	if err := Engine.Var(12345, "address"); err == nil {
		t.Error("Var(int, address) = nil, want error for non-string kind")
	}
}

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
