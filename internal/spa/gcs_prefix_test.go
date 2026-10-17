package spa

import "testing"

func TestNormalizePrefix(t *testing.T) {
	tt := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"dge-ferro-e-acciaio/latest", "dge-ferro-e-acciaio/latest/"},
		{"dge-ferro-e-acciaio/latest/", "dge-ferro-e-acciaio/latest/"},
		{"  site/x  ", "site/x/"},
		{"/", "/"},
	}
	for _, tc := range tt {
		if got := normalizePrefix(tc.in); got != tc.want {
			t.Errorf("normalizePrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
