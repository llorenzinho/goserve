// Package ratelimit provides the storage-agnostic limit/usage contract and an
// in-memory sliding-window implementation.
//
// The Store interface is deliberately small so the backing implementation can be
// swapped (e.g. for Redis) without touching HTTP handlers or middleware.
package ratelimit

import (
	"context"
	"sync"
	"time"

	"goserve/internal/config"
	"goserve/internal/validate"
)

// Result describes the outcome of a rate-limit decision.
type Result struct {
	// Allowed reports whether the request may proceed.
	Allowed bool
	// Count is how many requests the client has performed within the window.
	Count int
	// Limit is the configured maximum per window.
	Limit int
	// RetryAfter is how long the client must wait before being allowed again.
	RetryAfter time.Duration
	// Window is the configured window duration.
	Window time.Duration
}

// Remaining returns how many requests the client may still perform inside the
// current window (never negative).
func (r Result) Remaining() int {
	n := r.Limit - r.Count
	if n < 0 {
		return 0
	}
	return n
}

// Store answers rate-limit and usage queries for a client key.
type Store interface {
	// Allow records one attempt for key and reports whether it is within limit.
	Allow(ctx context.Context, key string) (Result, error)
	// Usage reports the current usage for key without recording an attempt.
	Usage(ctx context.Context, key string) (Result, error)
	// Close releases background resources held by the store.
	Close() error
}

// Option customizes a MemoryStore.
type Option func(*MemoryStore)

// WithClock overrides the time source (used in tests).
func WithClock(now func() time.Time) Option {
	return func(s *MemoryStore) { s.now = now }
}

// MemoryStore is a concurrency-safe, in-memory sliding-window rate limiter.
//
// Each key keeps the timestamps of its requests inside the window. A background
// janitor periodically prunes stale and idle entries so the map does not grow
// without bound. Use Close to stop the janitor.
type MemoryStore struct {
	mu        sync.Mutex
	limit     int
	window    time.Duration
	now       func() time.Time
	jobs      map[string]*windowState
	done      chan struct{}
	closeOnce sync.Once

	// cleanupHook is called after each janitor pass; only used by tests.
	cleanupHook func()
}

type windowState struct {
	times    []time.Time
	lastSeen time.Time
}

// NewMemoryStore builds a sliding-window store from the usage configuration.
func NewMemoryStore(cfg config.UsageConfig, opts ...Option) (*MemoryStore, error) {
	if err := validate.Engine.Var(cfg.MaxRequestsPerWindow, "gte=1"); err != nil {
		return nil, &InvalidConfigError{Reason: "max_requests_per_window must be positive"}
	}
	if err := validate.Engine.Var(cfg.Window.Nanoseconds(), "gt=0"); err != nil {
		return nil, &InvalidConfigError{Reason: "window must be positive"}
	}
	s := &MemoryStore{
		limit:  cfg.MaxRequestsPerWindow,
		window: cfg.Window,
		now:    time.Now,
		jobs:   make(map[string]*windowState),
		done:   make(chan struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	s.startJanitor()
	return s, nil
}

// InvalidConfigError signals an invalid configuration.
type InvalidConfigError struct{ Reason string }

func (e *InvalidConfigError) Error() string { return "ratelimit: invalid config: " + e.Reason }

// Allow implements Store.
func (s *MemoryStore) Allow(ctx context.Context, key string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.jobs[key]
	if st == nil {
		st = &windowState{}
		s.jobs[key] = st
	}
	st.prune(now.Add(-s.window))
	st.times = append(st.times, now)
	st.lastSeen = now

	count := len(st.times)
	allowed := count <= s.limit
	res := s.result(now, st, count, allowed)
	s.evictIfEmpty(key, st)
	return res, nil
}

// Usage implements Store.
func (s *MemoryStore) Usage(ctx context.Context, key string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.jobs[key]
	if st == nil {
		return Result{Count: 0, Limit: s.limit, Window: s.window}, nil
	}
	st.prune(now.Add(-s.window))
	st.lastSeen = now
	count := len(st.times)
	allowed := count < s.limit
	res := s.result(now, st, count, allowed)
	s.evictIfEmpty(key, st)
	return res, nil
}

// Close stops the janitor goroutine. It is safe to call multiple times.
func (s *MemoryStore) Close() error {
	s.closeOnce.Do(func() { close(s.done) })
	return nil
}

func (s *MemoryStore) result(now time.Time, st *windowState, count int, allowed bool) Result {
	res := Result{Allowed: allowed, Count: count, Limit: s.limit, Window: s.window}
	if count > 0 {
		oldest := st.times[0]
		if retry := s.window - now.Sub(oldest); retry > 0 {
			res.RetryAfter = retry
		}
	}
	return res
}

func (st *windowState) prune(before time.Time) {
	kept := st.times[:0]
	for _, t := range st.times {
		if t.After(before) || t.Equal(before) {
			kept = append(kept, t)
		}
	}
	st.times = kept
}

func (s *MemoryStore) evictIfEmpty(key string, st *windowState) {
	if len(st.times) == 0 && time.Since(st.lastSeen) > s.window {
		delete(s.jobs, key)
	}
}

// startJanitor runs a background loop that drops entries older than the window
// and removes idle keys, bounding memory usage.
func (s *MemoryStore) startJanitor() {
	ticker := time.NewTicker(s.window / 2)
	if s.window/2 < time.Second {
		ticker = time.NewTicker(time.Second)
	}
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-ticker.C:
				s.clean()
			}
		}
	}()
}

func (s *MemoryStore) clean() {
	s.mu.Lock()
	before := s.now().Add(-s.window)
	cutoff := s.now().Add(-2 * s.window)
	for key, st := range s.jobs {
		st.prune(before)
		if len(st.times) == 0 && st.lastSeen.Before(cutoff) {
			delete(s.jobs, key)
		}
	}
	s.mu.Unlock()
	if h := s.cleanupHook; h != nil {
		h()
	}
}
