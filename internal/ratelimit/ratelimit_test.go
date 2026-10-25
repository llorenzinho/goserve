package ratelimit

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"goserve/internal/config"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// fakeClock is an atomic, advanceable clock for deterministic window tests.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}

func newTestStore(t *testing.T, clock *fakeClock, limit int, window time.Duration) *MemoryStore {
	t.Helper()
	cfg := config.UsageConfig{MaxRequestsPerWindow: limit, Window: window}
	store, err := NewMemoryStore(cfg, WithClock(clock.Now))
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestAllowEnforcesLimit(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_000_000, 0))
	store := newTestStore(t, clock, 3, time.Hour)

	for i := 1; i <= 3; i++ {
		res, err := store.Allow(context.Background(), "client-a")
		if err != nil {
			t.Fatalf("Allow %d: %v", i, err)
		}
		if !res.Allowed {
			t.Fatalf("Allow %d: denied, want allowed", i)
		}
		if res.Count != i {
			t.Fatalf("Allow %d: count = %d, want %d", i, res.Count, i)
		}
		if res.Remaining() != 3-i {
			t.Errorf("Allow %d: remaining = %d, want %d", i, res.Remaining(), 3-i)
		}
	}

	res, err := store.Allow(context.Background(), "client-a")
	if err != nil {
		t.Fatalf("Allow 4: %v", err)
	}
	if res.Allowed {
		t.Fatal("Allow 4: allowed, want denied")
	}
	if res.Count != 4 {
		t.Errorf("Allow 4: count = %d, want 4", res.Count)
	}
	if res.RetryAfter <= 0 || res.RetryAfter > time.Hour {
		t.Errorf("Allow 4: retryAfter = %s, want within (0, 1h]", res.RetryAfter)
	}
}

func TestWindowSlidesAfterExpiry(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_000_000, 0))
	store := newTestStore(t, clock, 1, time.Minute)

	if res, _ := store.Allow(context.Background(), "client-a"); !res.Allowed {
		t.Fatal("first allow denied, want allowed")
	}
	if res, _ := store.Allow(context.Background(), "client-a"); res.Allowed {
		t.Fatal("second allow before window, want denied")
	}

	clock.Advance(2 * time.Minute)
	if res, _ := store.Allow(context.Background(), "client-a"); !res.Allowed {
		t.Fatal("allow after window, want allowed")
	}
}

func TestKeysAreIndependent(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_000_000, 0))
	store := newTestStore(t, clock, 1, time.Hour)

	if res, _ := store.Allow(context.Background(), "client-a"); !res.Allowed {
		t.Fatal("client-a first allow denied")
	}
	if res, _ := store.Allow(context.Background(), "client-b"); !res.Allowed {
		t.Fatal("client-b first allow denied, want independent key")
	}
}

func TestUsageReportsWithoutRecording(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_000_000, 0))
	store := newTestStore(t, clock, 5, time.Hour)

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := store.Allow(ctx, "client-a"); err != nil {
			t.Fatal(err)
		}
	}
	res, err := store.Usage(ctx, "client-a")
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if res.Count != 2 {
		t.Errorf("Usage count = %d, want 2", res.Count)
	}
	// The extra Usage call must not consume budget.
	res2, err := store.Usage(ctx, "client-a")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Count != 2 {
		t.Errorf("Usage after Usage = %d, want 2", res2.Count)
	}
}

func TestUsageUnknownKey(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_000_000, 0))
	store := newTestStore(t, clock, 5, time.Hour)

	res, err := store.Usage(context.Background(), "ghost")
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 0 || res.Limit != 5 {
		t.Errorf("Usage = %+v, want 0 used of limit 5", res)
	}
}

func TestConcurrentAllowIsSafe(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_000_000, 0))
	store := newTestStore(t, clock, 5, time.Hour)

	const workers = 16
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				res, err := store.Allow(context.Background(), "hot")
				if err != nil {
					t.Errorf("Allow: %v", err)
					return
				}
				if res.Allowed {
					allowed.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != 5 {
		t.Errorf("concurrent allows = %d, want exactly 5", got)
	}
}
