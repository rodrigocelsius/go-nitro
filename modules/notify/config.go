package notify

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/mail"
)

// Config is read from NOTIFY_* (nitro.ConfigOf).
type Config struct {
	// Secret (≥ 32 bytes) seals chat URLs and device tokens at rest and
	// signs unsubscribe links. Keep it stable.
	Secret string `env:"NOTIFY_SECRET"`
	// Development allows http:// and local chat targets.
	Development bool `env:"NOTIFY_DEVELOPMENT"`
	// AppURL is the public base URL, for unsubscribe and feed links.
	AppURL string `env:"NOTIFY_APP_URL"`
	// DefaultLocale renders templates when the recipient has none ("en").
	DefaultLocale string `env:"NOTIFY_DEFAULT_LOCALE"`
	// MailURL and MailFrom configure MailSender (the same variables as
	// identity's): smtp://user:pass@host:587 or smtps://…:465.
	MailURL  string `env:"SMTP_URL"`
	MailFrom string `env:"SMTP_FROM"`

	// Workers deliver concurrently (default 4).
	Workers int `env:"NOTIFY_WORKERS"`
	// Schedule is the wait before each retry, after an immediate first
	// attempt (default 30s,2m,10m,1h,6h).
	Schedule []string `env:"NOTIFY_SCHEDULE"`
	// Jitter is the ± fraction applied to each wait (default 0.2; negative: none).
	Jitter float64 `env:"NOTIFY_JITTER"`
	// Timeout bounds one delivery (default 30s).
	Timeout time.Duration `env:"NOTIFY_TIMEOUT"`
	// Lease is how long a dispatcher holds a delivery (default Timeout + 30s).
	Lease time.Duration `env:"NOTIFY_LEASE"`
	// PollInterval is how often idle dispatchers look for due deliveries (default 1s).
	PollInterval time.Duration `env:"NOTIFY_POLL_INTERVAL"`

	// RateLimit is how many messages one recipient gets per RateWindow on
	// each external channel (mail, chat, sms, push…; default 20 per 1h).
	// The excess is skipped; digests avoid reaching it.
	RateLimit  int           `env:"NOTIFY_RATE_LIMIT"`
	RateWindow time.Duration `env:"NOTIFY_RATE_WINDOW"`

	// Retention deletes notifications, deliveries and feed items older than
	// this (default 2160h, 90 days).
	Retention time.Duration `env:"NOTIFY_RETENTION"`
	// MaxStreams is how many feed streams (SSE) one recipient may hold (default 5).
	MaxStreams int `env:"NOTIFY_MAX_STREAMS"`

	schedule []time.Duration
}

// DefaultSchedule is the wait before each retry.
var DefaultSchedule = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour}

func (c *Config) defaults() error {
	if len(c.Secret) < 32 {
		return errors.New("notify: Config.Secret (NOTIFY_SECRET) must have at least 32 bytes")
	}
	c.AppURL = strings.TrimRight(c.AppURL, "/")
	if c.DefaultLocale == "" {
		c.DefaultLocale = "en"
	}
	if c.Workers <= 0 {
		c.Workers = 4
	}
	c.schedule = DefaultSchedule
	if len(c.Schedule) > 0 {
		c.schedule = nil
		for _, s := range c.Schedule {
			d, err := time.ParseDuration(strings.TrimSpace(s))
			if err != nil || d < 0 {
				return fmt.Errorf("notify: Config.Schedule: invalid step %q", s)
			}
			c.schedule = append(c.schedule, d)
		}
	}
	switch {
	case c.Jitter == 0:
		c.Jitter = 0.2
	case c.Jitter < 0:
		c.Jitter = 0
	case c.Jitter > 0.5:
		return errors.New("notify: Config.Jitter must be at most 0.5")
	}
	if c.Timeout <= 0 {
		c.Timeout = 30 * time.Second
	}
	if c.Lease <= 0 {
		c.Lease = c.Timeout + 30*time.Second
	}
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.RateLimit <= 0 {
		c.RateLimit = 20
	}
	if c.RateWindow <= 0 {
		c.RateWindow = time.Hour
	}
	if c.Retention <= 0 {
		c.Retention = 90 * 24 * time.Hour
	}
	if c.MaxStreams <= 0 {
		c.MaxStreams = 5
	}
	return nil
}

// MailSender is the SMTP sender of MailURL, or mail.LogSender (messages
// written to the log) when MailURL is empty: notify.WithMail(cfg.MailSender()).
func (c Config) MailSender() (mail.Sender, error) {
	if c.MailURL == "" {
		return mail.LogSender{}, nil
	}
	s, err := mail.ParseURL(c.MailURL, c.MailFrom)
	if err != nil {
		return nil, fmt.Errorf("notify: SMTP_URL: %w", err)
	}
	return s, nil
}
