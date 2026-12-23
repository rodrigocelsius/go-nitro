package notifytest

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// Pushed is one message a PushSender received.
type Pushed struct {
	Token   string
	Message *notify.Message
}

// PushSender records pushes for one device kind. Tokens starting with
// "gone" answer notify.ErrDeviceGone; "fail" a transient error; tokens
// with spaces are refused at registration.
type PushSender struct {
	DeviceKind string
	PubKey     string

	mu   sync.Mutex
	sent []Pushed
}

// NewPushSender returns a recording sender for kind.
func NewPushSender(kind string) *PushSender { return &PushSender{DeviceKind: kind} }

func (p *PushSender) Kind() string { return p.DeviceKind }

func (p *PushSender) PublicKey() string { return p.PubKey }

func (p *PushSender) ValidateToken(token string) error {
	if strings.ContainsAny(token, " \r\n") {
		return errors.New("malformed token")
	}
	return nil
}

func (p *PushSender) Push(_ context.Context, token string, m *notify.Message) error {
	switch {
	case strings.HasPrefix(token, "gone"):
		return notify.ErrDeviceGone
	case strings.HasPrefix(token, "fail"):
		return errors.New("503 unavailable")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, Pushed{Token: token, Message: m})
	return nil
}

// Sent returns what was pushed.
func (p *PushSender) Sent() []Pushed {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Pushed(nil), p.sent...)
}
