// Package token issues and verifies HMAC-signed cookie tokens.
//
// A token has the shape <id>.<expiry>.<signature> where id is a random
// base64url identifier, expiry is a decimal Unix-nanosecond timestamp and the
// signature is an HMAC-SHA256 of "<id>.<expiry>" keyed by a server secret.
// Clients cannot forge or extend tokens because the secret never leaves the
// process; a rotated or dropped cookie still cannot reset an IP-anchored
// rate-limit budget.
package token

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

const sep = "."

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Issue mints a signed token valid until now+ttl carrying a fresh random
// identifier. The secret must be non-empty.
func Issue(secret string, ttl time.Duration, now time.Time) (string, error) {
	if secret == "" {
		return "", errors.New("token: empty secret")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	exp := strconv.FormatInt(now.Add(ttl).UnixNano(), 10)
	id := b64(raw)
	payload := id + sep + exp
	return payload + sep + b64(sign([]byte(secret), []byte(payload))), nil
}

// Verify reports whether the token is authentic (valid signature) and unexpired
// for the given time, returning the embedded identifier when it is.
func Verify(secret, tok string, now time.Time) (string, bool) {
	if secret == "" {
		return "", false
	}
	parts := strings.Split(tok, sep)
	if len(parts) != 3 {
		return "", false
	}
	id, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return "", false
	}
	if !hmac.Equal([]byte(sig), []byte(b64(sign([]byte(secret), []byte(id+sep+expStr))))) {
		return "", false
	}
	if now.UnixNano() >= exp {
		return "", false
	}
	return id, true
}

func sign(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(msg)
	return m.Sum(nil)
}
