package redislimiter_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/rodrigocelsius/go-nitro/modules/identity/redislimiter/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

var ctx = context.Background()

type quiet struct{}

func (quiet) Printf(context.Context, string, ...any) {}

func TestMain(m *testing.M) {
	redis.SetLogger(quiet{}) // the fallback tests dial a stopped server on purpose
	os.Exit(m.Run())
}

func mini(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

func TestWindow(t *testing.T) {
	mr, rdb := mini(t)
	l := redislimiter.New(rdb)
	for i := range 3 {
		if ok, _, err := l.Allow(ctx, "k", 3, time.Minute); !ok || err != nil {
			t.Fatalf("hit %d: %v %v", i, ok, err)
		}
	}
	if ex, _, _ := l.Exceeded(ctx, "k", 3); !ex {
		t.Fatal("Exceeded = false at the limit")
	}
	ok, retry, err := l.Allow(ctx, "k", 3, time.Minute)
	if ok || err != nil || retry < 59*time.Second || retry > time.Minute {
		t.Fatalf("over limit: ok=%v retry=%v err=%v", ok, retry, err)
	}
	if ok, _, _ := l.Allow(ctx, "other", 3, time.Minute); !ok {
		t.Fatal("keys are not independent")
	}
	if !mr.Exists(redislimiter.DefaultPrefix + "other") {
		t.Fatal("key prefix not applied")
	}
	mr.FastForward(time.Minute)
	if ok, _, _ := l.Allow(ctx, "k", 3, time.Minute); !ok {
		t.Fatal("window did not reset")
	}
	if err := l.Reset(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if ex, _, _ := l.Exceeded(ctx, "k", 1); ex {
		t.Fatal("Reset kept the counter")
	}
	if ok, _, _ := l.Allow(ctx, "k", 0, time.Minute); !ok {
		t.Fatal("limit 0 must disable")
	}
	if ex, _, _ := l.Exceeded(ctx, "k", 0); ex {
		t.Fatal("limit 0 must disable")
	}
}

func TestRepairsKeyWithoutExpiry(t *testing.T) {
	mr, rdb := mini(t)
	l := redislimiter.New(rdb, redislimiter.WithPrefix("p:"))
	_ = mr.Set("p:k", "5")
	if ok, retry, _ := l.Allow(ctx, "k", 3, time.Minute); ok || retry < time.Second {
		t.Fatalf("ok=%v retry=%v", ok, retry)
	}
	if mr.TTL("p:k") <= 0 {
		t.Fatal("expiry not restored")
	}
}

func TestFallbackWhenRedisIsDown(t *testing.T) {
	mr, rdb := mini(t)
	var errs atomic.Int64
	l := redislimiter.New(rdb, redislimiter.OnError(func(error) { errs.Add(1) }))
	mr.Close()
	for range 2 {
		if ok, _, err := l.Allow(ctx, "k", 2, time.Minute); !ok || err != nil {
			t.Fatalf("fallback refused: %v", err)
		}
	}
	if ok, _, _ := l.Allow(ctx, "k", 2, time.Minute); ok {
		t.Fatal("fallback did not limit")
	}
	if ex, _, err := l.Exceeded(ctx, "k", 2); !ex || err != nil {
		t.Fatalf("fallback Exceeded = %v, %v", ex, err)
	}
	if err := l.Reset(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if ex, _, _ := l.Exceeded(ctx, "k", 2); ex {
		t.Fatal("Reset did not reach the fallback")
	}
	if errs.Load() == 0 {
		t.Fatal("OnError not called")
	}
}

type countingLimiter struct {
	identity.Limiter
	calls atomic.Int64
}

func (c *countingLimiter) Allow(ctx context.Context, k string, n int, w time.Duration) (bool, time.Duration, error) {
	c.calls.Add(1)
	return c.Limiter.Allow(ctx, k, n, w)
}

func TestWithFallback(t *testing.T) {
	mr, rdb := mini(t)
	fb := &countingLimiter{Limiter: identity.NewMemoryLimiter()}
	l := redislimiter.New(rdb, redislimiter.WithFallback(fb))
	mr.Close()
	_, _, _ = l.Allow(ctx, "k", 1, time.Minute)
	if fb.calls.Load() != 1 {
		t.Fatal("custom fallback not used")
	}
}

// TestSharedBetweenReplicas: two limiters on the same Redis share counts,
// and concurrent hits never exceed the limit.
func TestSharedBetweenReplicas(t *testing.T) {
	rdb := realOrMini(t)
	prefix := fmt.Sprintf("test:%d:", time.Now().UnixNano())
	a := redislimiter.New(rdb, redislimiter.WithPrefix(prefix))
	b := redislimiter.New(rdb, redislimiter.WithPrefix(prefix))
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := a
			if i%2 == 1 {
				l = b
			}
			if ok, _, err := l.Allow(ctx, "login", 10, time.Minute); err != nil {
				t.Error(err)
			} else if ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 10 {
		t.Fatalf("allowed %d, want 10", allowed.Load())
	}
	_ = a.Reset(ctx, "login")
}

func realOrMini(t *testing.T) redis.UniversalClient {
	t.Helper()
	if url := os.Getenv("NITRO_TEST_REDIS_URL"); url != "" {
		opt, err := redis.ParseURL(url)
		if err != nil {
			t.Fatal(err)
		}
		rdb := redis.NewClient(opt)
		t.Cleanup(func() { _ = rdb.Close() })
		if err := rdb.Ping(ctx).Err(); err != nil {
			t.Fatal(err)
		}
		return rdb
	}
	_, rdb := mini(t)
	return rdb
}

// TestLoginLockout plugs the limiter into identity: repeated failures lock
// the account for the window, also for a second instance on the same Redis.
func TestLoginLockout(t *testing.T) {
	rdb := realOrMini(t)
	prefix := fmt.Sprintf("lock:%d:", time.Now().UnixNano())
	cfg := identity.Config{LoginMaxFailures: 3, SkipEmailVerification: true}
	k := identitytest.New(t, cfg, identity.WithLimiter(redislimiter.New(rdb, redislimiter.WithPrefix(prefix))))
	m := identity.Meta{IP: "198.51.100.7"}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: "correct horse battery"}, m); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: "wrong password here"}, m)
		if !errors.Is(err, identity.ErrInvalidCredentials) {
			t.Fatalf("err = %v", err)
		}
	}
	k2 := identitytest.New(t, cfg, identity.WithStore(k.Store), identity.WithLimiter(redislimiter.New(rdb, redislimiter.WithPrefix(prefix))))
	_, err := k2.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: "correct horse battery"}, m)
	if !errors.Is(err, identity.ErrTooManyAttempts) {
		t.Fatalf("second replica err = %v, want lockout", err)
	}
}
