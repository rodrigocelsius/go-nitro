package identity

import (
	"context"
	"sync"
	"time"
)

// Limiter counts attempts per key in fixed windows. NewMemoryLimiter serves a
// single process; identity/redislimiter shares the counters between replicas.
type Limiter interface {
	// Allow counts one hit on key and reports whether it is within limit for
	// the current window; when not, retryAfter is the time left in the window.
	Allow(ctx context.Context, key string, limit int, window time.Duration) (ok bool, retryAfter time.Duration, err error)
	// Exceeded reports, without counting, whether key already used limit hits.
	Exceeded(ctx context.Context, key string, limit int) (exceeded bool, retryAfter time.Duration, err error)
	// Reset forgets key (e.g. failed logins after a successful one).
	Reset(ctx context.Context, key string) error
}

// MemoryLimiter is a fixed-window Limiter in process memory. Expired windows
// are swept as it is used, so it needs no background goroutine.
type MemoryLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	windows   map[string]*window
	nextSweep time.Time
}

type window struct {
	count   int
	resetAt time.Time
}

// NewMemoryLimiter returns a MemoryLimiter on the wall clock.
func NewMemoryLimiter() *MemoryLimiter { return newMemoryLimiter(time.Now) }

func newMemoryLimiter(now func() time.Time) *MemoryLimiter {
	return &MemoryLimiter{now: now, windows: map[string]*window{}}
}

var _ Limiter = (*MemoryLimiter)(nil)

const sweepEvery = time.Minute

func (l *MemoryLimiter) sweepLocked(now time.Time) {
	if now.Before(l.nextSweep) {
		return
	}
	for k, w := range l.windows {
		if !now.Before(w.resetAt) {
			delete(l.windows, k)
		}
	}
	l.nextSweep = now.Add(sweepEvery)
}

func (l *MemoryLimiter) Allow(_ context.Context, key string, limit int, win time.Duration) (bool, time.Duration, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweepLocked(now)
	w, ok := l.windows[key]
	if !ok || !now.Before(w.resetAt) {
		w = &window{resetAt: now.Add(win)}
		l.windows[key] = w
	}
	if w.count >= limit {
		return false, w.resetAt.Sub(now), nil
	}
	w.count++
	return true, 0, nil
}

func (l *MemoryLimiter) Exceeded(_ context.Context, key string, limit int) (bool, time.Duration, error) {
	if limit <= 0 {
		return false, 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	w, ok := l.windows[key]
	if !ok || !now.Before(w.resetAt) || w.count < limit {
		return false, 0, nil
	}
	return true, w.resetAt.Sub(now), nil
}

func (l *MemoryLimiter) Reset(_ context.Context, key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.windows, key)
	return nil
}
