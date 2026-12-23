// Package redislimiter is an identity.Limiter shared by every replica through
// Redis (or Valkey): fixed windows counted atomically with a Lua script.
//
//	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
//	id, _ := identity.New(cfg, identity.WithLimiter(redislimiter.New(rdb)))
//
// When Redis fails, the limiter falls back to a per-process memory limiter
// instead of letting attempts through unlimited or locking everyone out.
package redislimiter

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
)

// DefaultPrefix of the Redis keys.
const DefaultPrefix = "nitro:identity:rl:"

// Limiter implements identity.Limiter on Redis.
type Limiter struct {
	rdb      redis.UniversalClient
	prefix   string
	fallback identity.Limiter
	onError  func(error)
}

var _ identity.Limiter = (*Limiter)(nil)

// Option customizes New.
type Option func(*Limiter)

// WithPrefix changes the key prefix (default "nitro:identity:rl:").
func WithPrefix(p string) Option { return func(l *Limiter) { l.prefix = p } }

// WithFallback replaces the memory limiter used while Redis is unavailable.
func WithFallback(f identity.Limiter) Option { return func(l *Limiter) { l.fallback = f } }

// OnError is called with every Redis error (e.g. to log or count them).
func OnError(fn func(error)) Option { return func(l *Limiter) { l.onError = fn } }

// New returns a Limiter on rdb.
func New(rdb redis.UniversalClient, opts ...Option) *Limiter {
	l := &Limiter{rdb: rdb, prefix: DefaultPrefix}
	for _, fn := range opts {
		fn(l)
	}
	if l.fallback == nil {
		l.fallback = identity.NewMemoryLimiter()
	}
	return l
}

// allowScript counts a hit and returns {count, ttl in ms}. The expiry is set
// on the first hit of a window and repaired if a key ever lost it.
var allowScript = redis.NewScript(`
local c = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if c == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {c, ttl}
`)

func (l *Limiter) fail(err error) {
	if l.onError != nil {
		l.onError(err)
	}
}

func (l *Limiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	ms := window.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	res, err := allowScript.Run(ctx, l.rdb, []string{l.prefix + key}, ms).Int64Slice()
	if err != nil || len(res) != 2 {
		if err == nil {
			err = redis.Nil
		}
		l.fail(err)
		return l.fallback.Allow(ctx, key, limit, window)
	}
	if res[0] > int64(limit) {
		return false, retry(res[1]), nil
	}
	return true, 0, nil
}

func (l *Limiter) Exceeded(ctx context.Context, key string, limit int) (bool, time.Duration, error) {
	if limit <= 0 {
		return false, 0, nil
	}
	k := l.prefix + key
	pipe := l.rdb.Pipeline()
	get := pipe.Get(ctx, k)
	ttl := pipe.PTTL(ctx, k)
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		l.fail(err)
		return l.fallback.Exceeded(ctx, key, limit)
	}
	n, err := get.Int64()
	if err == redis.Nil {
		return false, 0, nil
	}
	if err != nil {
		l.fail(err)
		return l.fallback.Exceeded(ctx, key, limit)
	}
	if n >= int64(limit) {
		return true, retry(ttl.Val().Milliseconds()), nil
	}
	return false, 0, nil
}

func (l *Limiter) Reset(ctx context.Context, key string) error {
	_ = l.fallback.Reset(ctx, key)
	if err := l.rdb.Del(ctx, l.prefix+key).Err(); err != nil {
		l.fail(err)
	}
	return nil
}

func retry(ms int64) time.Duration {
	if ms < 1000 {
		return time.Second
	}
	return time.Duration(ms) * time.Millisecond
}
