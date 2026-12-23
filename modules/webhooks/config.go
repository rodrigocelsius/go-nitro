package webhooks

import (
	"errors"
	"fmt"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
)

// Config tunes the module. Load it with nitro.ConfigOf[webhooks.Config]() or
// fill it in code; zero values mean the documented defaults, so
// webhooks.Config{Secret: s} is a complete production configuration.
type Config struct {
	// Secret (at least 32 bytes) seals endpoint secrets at rest. Keep it
	// stable: changing it makes stored endpoint secrets unreadable. Required.
	Secret string `env:"WEBHOOKS_SECRET"`
	// Development allows http:// endpoints and private addresses (local
	// receivers). Never in production.
	Development bool `env:"WEBHOOKS_DEVELOPMENT"`

	// Workers is the number of concurrent deliveries per dispatcher. Default 4.
	Workers int `env:"WEBHOOKS_WORKERS"`
	// Timeout bounds one attempt (connect to last byte). Default 15s.
	Timeout time.Duration `env:"WEBHOOKS_TIMEOUT"`
	// Schedule lists the waits before each retry ("5s", "5m", …); the first
	// attempt is immediate. Default 5s, 5m, 30m, 2h, 5h, 10h, 10h (8 attempts).
	Schedule []string `env:"WEBHOOKS_SCHEDULE"`
	// Jitter spreads each wait by ± this fraction. Default 0.2; negative: none.
	Jitter float64 `env:"WEBHOOKS_JITTER"`

	// MaxPayload bounds the JSON body of a message. Default 256 KiB.
	MaxPayload int `env:"WEBHOOKS_MAX_PAYLOAD"`
	// MaxResponse bounds the part of the receiver's answer kept with an
	// attempt. Default 4 KiB.
	MaxResponse int `env:"WEBHOOKS_MAX_RESPONSE"`
	// MaxEndpoints per tenant. Default 20.
	MaxEndpoints int `env:"WEBHOOKS_MAX_ENDPOINTS"`

	// DisableAfter disables an endpoint that has failed without a success for
	// this long. Default 120h (5 days).
	DisableAfter time.Duration `env:"WEBHOOKS_DISABLE_AFTER"`
	// Retention deletes messages and attempts older than this. Default 720h.
	Retention time.Duration `env:"WEBHOOKS_RETENTION"`
	// RotationOverlap keeps the previous secret signing after a rotation.
	// Default 24h.
	RotationOverlap time.Duration `env:"WEBHOOKS_ROTATION_OVERLAP"`

	// Lease is how long a dispatcher owns a reserved delivery; a replica that
	// dies frees its deliveries after it. Default Timeout + 30s.
	Lease time.Duration `env:"WEBHOOKS_LEASE"`
	// PollInterval is the wait between reservations when idle. Default 1s.
	PollInterval time.Duration `env:"WEBHOOKS_POLL_INTERVAL"`
	// BreakerThreshold consecutive failures open an endpoint's circuit, and
	// its deliveries wait BreakerCooldown. Defaults 5 and 30s.
	BreakerThreshold int           `env:"WEBHOOKS_BREAKER_THRESHOLD"`
	BreakerCooldown  time.Duration `env:"WEBHOOKS_BREAKER_COOLDOWN"`

	// UserAgent of deliveries. Default "nitro-webhooks/2".
	UserAgent string `env:"WEBHOOKS_USER_AGENT"`

	// SigningKey (whsk_…, from signature.NewSigningKey) adds an Ed25519
	// signature (v1a) to every delivery, next to the HMAC ones: receivers
	// verify it with the public key (Webhooks.PublicKey) and hold no secret.
	SigningKey string `env:"WEBHOOKS_SIGNING_KEY"`

	schedule []time.Duration
}

// DefaultSchedule is the wait before each retry (after an immediate first
// attempt), as published by Svix.
var DefaultSchedule = []time.Duration{
	5 * time.Second, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 5 * time.Hour, 10 * time.Hour, 10 * time.Hour,
}

func (c *Config) defaults() error {
	if len(c.Secret) < 32 {
		return errors.New("webhooks: Config.Secret (WEBHOOKS_SECRET) must have at least 32 bytes")
	}
	if c.SigningKey != "" {
		if _, err := signature.ParseSigningKey(c.SigningKey); err != nil {
			return errors.New("webhooks: Config.SigningKey (WEBHOOKS_SIGNING_KEY) must be a whsk_ key from signature.NewSigningKey")
		}
	}
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.Timeout <= 0 {
		c.Timeout = 15 * time.Second
	}
	c.schedule = DefaultSchedule
	if len(c.Schedule) > 0 {
		c.schedule = nil
		for _, s := range c.Schedule {
			d, err := time.ParseDuration(s)
			if err != nil || d < 0 {
				return fmt.Errorf("webhooks: invalid Schedule step %q", s)
			}
			c.schedule = append(c.schedule, d)
		}
	}
	if c.Jitter == 0 {
		c.Jitter = 0.2
	}
	if c.Jitter < 0 {
		c.Jitter = 0
	}
	if c.Jitter > 0.5 {
		return errors.New("webhooks: Jitter must be at most 0.5")
	}
	if c.MaxPayload <= 0 {
		c.MaxPayload = 256 << 10
	}
	if c.MaxResponse <= 0 {
		c.MaxResponse = 4 << 10
	}
	if c.MaxEndpoints <= 0 {
		c.MaxEndpoints = 20
	}
	if c.DisableAfter <= 0 {
		c.DisableAfter = 120 * time.Hour
	}
	if c.Retention <= 0 {
		c.Retention = 720 * time.Hour
	}
	if c.RotationOverlap <= 0 {
		c.RotationOverlap = 24 * time.Hour
	}
	if c.Lease <= 0 {
		c.Lease = c.Timeout + 30*time.Second
	}
	if c.Lease <= c.Timeout {
		return errors.New("webhooks: Lease must be longer than Timeout")
	}
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.BreakerThreshold <= 0 {
		c.BreakerThreshold = 5
	}
	if c.BreakerCooldown <= 0 {
		c.BreakerCooldown = 30 * time.Second
	}
	if c.UserAgent == "" {
		c.UserAgent = "nitro-webhooks/2"
	}
	return nil
}

// maxStep is the longest wait of the schedule: the cap of Retry-After.
func (c *Config) maxStep() time.Duration {
	m := time.Minute
	for _, d := range c.schedule {
		m = max(m, d)
	}
	return m
}
