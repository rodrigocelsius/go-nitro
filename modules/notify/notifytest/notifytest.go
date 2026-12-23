// Package notifytest helps test code that sends notifications: a clock, a
// recording channel, a recording mail sender, an event recorder, a fake
// SMTP server and the conformance suite for Store implementations.
package notifytest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/mail"
)

// Secret is a valid Config.Secret for tests.
const Secret = "notifytest-secret-0123456789abcdef0123456789"

// Clock is a settable clock (WithClock(clock.Now)).
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock starts at 2026-01-01 00:00 UTC.
func NewClock() *Clock { return &Clock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

// Now returns the current time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Channel records the messages it is given. Fail, when set, decides the
// error of each delivery (nil = delivered).
type Channel struct {
	ChannelName notify.ChannelName
	Fail        func(m *notify.Message) error

	mu   sync.Mutex
	msgs []*notify.Message
}

// NewChannel returns a recording channel named name.
func NewChannel(name notify.ChannelName) *Channel { return &Channel{ChannelName: name} }

func (c *Channel) Name() notify.ChannelName { return c.ChannelName }

func (c *Channel) Deliver(_ context.Context, m *notify.Message) error {
	c.mu.Lock()
	fail := c.Fail
	c.mu.Unlock()
	if fail != nil {
		if err := fail(m); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, m)
	return nil
}

// SetFail changes Fail safely while a dispatcher runs.
func (c *Channel) SetFail(fn func(m *notify.Message) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Fail = fn
}

// Messages returns what was delivered.
func (c *Channel) Messages() []*notify.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*notify.Message(nil), c.msgs...)
}

// Mailer records e-mails (WithMail(mailer)).
type Mailer struct {
	mu     sync.Mutex
	emails []mail.Email
}

func (m *Mailer) Send(_ context.Context, e mail.Email) error {
	if err := e.Check(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.emails = append(m.emails, e)
	return nil
}

// Emails returns what was sent.
func (m *Mailer) Emails() []mail.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mail.Email(nil), m.emails...)
}

// Events records Hooks.OnEvent.
type Events struct {
	mu   sync.Mutex
	list []notify.Event
}

// Hook is the function for Hooks.OnEvent.
func (e *Events) Hook(_ context.Context, ev notify.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, ev)
}

// All returns the events so far.
func (e *Events) All() []notify.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]notify.Event(nil), e.list...)
}

// Count counts events of kind.
func (e *Events) Count(kind notify.EventKind) int {
	n := 0
	for _, ev := range e.All() {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// Kit bundles a Notify with a clock, a Mailer and an event recorder.
type Kit struct {
	*notify.Notify
	Clock  *Clock
	Mailer *Mailer
	Events *Events
}

// New builds a Notify for tests: the kit's clock and mailer, events
// recorded, Development config with Secret and AppURL set. opts come after
// and may override.
func New(t testing.TB, types notify.Types, opts ...notify.Option) *Kit {
	t.Helper()
	k := &Kit{Clock: NewClock(), Mailer: &Mailer{}, Events: &Events{}}
	cfg := notify.Config{Secret: Secret, Development: true, AppURL: "https://app.example.com", Jitter: -1}
	base := []notify.Option{notify.WithTypes(types), notify.WithClock(k.Clock.Now), notify.WithMail(k.Mailer),
		notify.WithHooks(notify.Hooks{OnEvent: k.Events.Hook})}
	n, err := notify.New(cfg, append(base, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	k.Notify = n
	return k
}

// Flush delivers everything due at the kit's clock.
func (k *Kit) Flush(t testing.TB) int {
	t.Helper()
	n, err := k.Notify.Flush(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}
