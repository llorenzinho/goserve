// Package limiter resolves the rate-limit identity of an HTTP request and
// enforces the configured strategy against a ratelimit.Store.
//
// It is the security boundary against abusive email sending. Identity is
// derived from things the server can verify — the client's real IP address
// and/or an HMAC-signed cookie token — never from unverified client-supplied
// values. The IP address is always charged for ip and ip-and-cookie
// strategies, so rotating or forging cookies cannot reset the budget.
package limiter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"goserve/internal/config"
	"goserve/internal/ratelimit"
	"goserve/internal/token"
)

// Limiter enforces per-client usage limits for a request under a strategy.
type Limiter struct {
	store   ratelimit.Store
	cfg     config.UsageConfig
	trusted []netip.Prefix
}

// New builds a limiter for the given store and usage configuration.
func New(store ratelimit.Store, cfg config.UsageConfig) *Limiter {
	return &Limiter{
		store:   store,
		cfg:     cfg,
		trusted: parsePrefixes(cfg.TrustedProxies),
	}
}

// MaxRecipientsPerRequest returns the configured hard cap on recipients in a
// single email request.
func (l *Limiter) MaxRecipientsPerRequest() int { return l.cfg.MaxRecipientsPerRequest }

// Keys returns the store keys a request maps to under the configured strategy.
// A client without a valid signed cookie maps to the IP key alone, so first
// contact is always anchored to the IP.
func (l *Limiter) Keys(r *http.Request) []string {
	ipKey := "ip:" + HashIP(l.ClientIP(r))
	cookie := l.signedCookieID(r)
	switch l.cfg.Strategy {
	case config.UsageStrategyIP:
		return []string{ipKey}
	case config.UsageStrategyCookie:
		if cookie == "" {
			return []string{ipKey}
		}
		return []string{"cookie:" + cookie}
	case config.UsageStrategyIPAndCookie:
		if cookie == "" {
			return []string{ipKey}
		}
		return []string{ipKey, "cookie:" + cookie}
	default:
		// Unknown strategy config: anchor on the IP (most restrictive).
		return []string{ipKey}
	}
}

// PrimaryKey returns the request's primary store key (the per-IP anchor for ip
// and ip-and-cookie strategies). It is what the usage endpoint reports against.
func (l *Limiter) PrimaryKey(r *http.Request) string {
	return l.Keys(r)[0]
}

// ClientID returns a stable identifier for the request, used in logs and the
// usage endpoint response.
func (l *Limiter) ClientID(r *http.Request) string { return l.PrimaryKey(r) }

// Allow charges one unit against every key the request maps to and returns the
// aggregate decision: allowed only if all keys allow it. The header fields
// (limit/remaining) reflect the tightest constraint and RetryAfter the longest
// wait, so a 429 answer tells the client when any blocking key frees up.
func (l *Limiter) Allow(ctx context.Context, r *http.Request) (ratelimit.Result, error) {
	keys := l.Keys(r)
	if len(keys) == 0 {
		return ratelimit.Result{}, errors.New("limiter: no rate-limit key for request")
	}
	var agg ratelimit.Result
	agg.Allowed = true
	agg.Window = l.cfg.Window
	for i, key := range keys {
		res, err := l.store.Allow(ctx, key)
		if err != nil {
			return ratelimit.Result{}, err
		}
		if !res.Allowed {
			agg.Allowed = false
		}
		if res.RetryAfter > agg.RetryAfter {
			agg.RetryAfter = res.RetryAfter
		}
		if i == 0 || res.Remaining() < agg.Remaining() {
			agg.Count = res.Count
			agg.Limit = res.Limit
		}
	}
	return agg, nil
}

// Usage reports current usage for the request's primary key without charging.
func (l *Limiter) Usage(ctx context.Context, r *http.Request) (ratelimit.Result, error) {
	return l.store.Usage(ctx, l.PrimaryKey(r))
}

// ClientIP returns the originating client address.
//
// With ClientIPSourceRemote (default) only the TCP peer is trusted:
// X-Forwarded-For is honored solely when the peer is in trusted_proxies, and
// the right-most untrusted hop wins, so clients cannot spoof their identity.
//
// With ClientIPSourceXFF (Cloud Run) the right-most X-Forwarded-For hop is used
// directly: an HTTPS frontend such as Cloud Run always appends the real client
// IP last. The header is only consulted when present; otherwise the peer is
// used.
func (l *Limiter) ClientIP(r *http.Request) string {
	peer := peerIP(r)
	if !peer.IsValid() {
		return "unknown"
	}
	if l.cfg.ClientIPSource == config.ClientIPSourceXFF {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			hops := strings.Split(fwd, ",")
			for i := len(hops) - 1; i >= 0; i-- {
				if a, err := netip.ParseAddr(strings.TrimSpace(hops[i])); err == nil {
					return a.String()
				}
			}
		}
		return peer.String()
	}
	if l.isTrusted(peer) {
		return l.forwardedIP(r, peer)
	}
	return peer.String()
}

// peerIP returns the address from RemoteAddr.
func peerIP(r *http.Request) netip.Addr {
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ap.Addr()
	}
	if a, err := netip.ParseAddr(strings.TrimSpace(r.RemoteAddr)); err == nil {
		return a
	}
	return netip.Addr{}
}

// signedCookieID returns the authenticated id of the request's cookie token,
// or "" when the cookie is missing, malformed or has an invalid signature.
func (l *Limiter) signedCookieID(r *http.Request) string {
	if l.cfg.CookieSecret == "" {
		return ""
	}
	c, err := r.Cookie(l.cfg.CookieName)
	if err != nil {
		return ""
	}
	id, ok := token.Verify(l.cfg.CookieSecret, c.Value, time.Now())
	if !ok {
		return ""
	}
	return id
}

func (l *Limiter) forwardedIP(r *http.Request, peer netip.Addr) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		hops := strings.Split(fwd, ",")
		for i := len(hops) - 1; i >= 0; i-- {
			if a, err := netip.ParseAddr(strings.TrimSpace(hops[i])); err == nil && !l.isTrusted(a) {
				return a.String()
			}
		}
	}
	return peer.String()
}

func (l *Limiter) isTrusted(a netip.Addr) bool {
	for _, p := range l.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func parsePrefixes(entries []string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(entries))
	for _, e := range entries {
		if p, err := netip.ParsePrefix(e); err == nil {
			prefixes = append(prefixes, p)
			continue
		}
		if a, err := netip.ParseAddr(e); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	return prefixes
}

// HashIP derives a stable, one-way store key from an IP address so raw
// addresses are never persisted in the rate-limit store or emitted in logs.
func HashIP(ip string) string {
	sum := sha256.Sum256([]byte("goserve|" + ip))
	return hex.EncodeToString(sum[:])
}
