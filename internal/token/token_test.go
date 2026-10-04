package token

import (
	"strings"
	"testing"
	"time"
)

const secret = "test-secret-change-me"

func TestIssueVerifyRoundTrip(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	tok, err := Issue(secret, time.Hour, now)
	if err != nil {
		t.Fatalf("Issue() error: %v", err)
	}

	id, ok := Verify(secret, tok, now.Add(30*time.Minute))
	if !ok {
		t.Fatal("Verify() rejected an authentic, unexpired token")
	}
	if id == "" {
		t.Error("Verify() returned an empty id")
	}

	// Same token verifies at any point before expiry and yields the same id.
	id2, ok2 := Verify(secret, tok, now.Add(59*time.Minute))
	if !ok2 || id2 != id {
		t.Errorf("second Verify() = (%q, %v), want (%q, true)", id2, ok2, id)
	}
}

func TestVerifyExpired(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	tok, err := Issue(secret, time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Verify(secret, tok, now.Add(2*time.Minute)); ok {
		t.Error("Verify() accepted an expired token")
	}
}

func TestVerifyRejectsTampering(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	tok, err := Issue(secret, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}

	// Flip one character in the signature.
	tampered := tok[:len(tok)-1] + flipLast(tok)
	if _, ok := Verify(secret, tampered, now); ok {
		t.Error("Verify() accepted a tampered signature")
	}

	// Extending the expiry in the middle is rejected by the signature check.
	parts := strings.Split(tok, sep)
	late := parts[0] + sep + "9999999999999999999" + sep + parts[2]
	if _, ok := Verify(secret, late, now.Add(1000*time.Hour)); ok {
		t.Error("Verify() accepted a forged expiration")
	}

	// Wrong secret.
	if _, ok := Verify("other-secret", tok, now); ok {
		t.Error("Verify() accepted a token signed with a different secret")
	}
}

func TestVerifyRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "short", "a.b", "a.b.c.d", "!!.123.!!", "not-a-token"} {
		if _, ok := Verify(secret, bad, time.Now()); ok {
			t.Errorf("Verify() accepted garbage token %q", bad)
		}
	}
}

func TestIssueRequiresSecret(t *testing.T) {
	if _, err := Issue("", time.Hour, time.Now()); err == nil {
		t.Error("Issue() with empty secret succeeded")
	}
}

func TestVerifyEmptySecret(t *testing.T) {
	tok, _ := Issue(secret, time.Hour, time.Now())
	if _, ok := Verify("", tok, time.Now()); ok {
		t.Error("Verify() with empty secret accepted a token")
	}
}

func flipLast(s string) string {
	return string(rune(s[len(s)-1]) ^ 0x01)
}
