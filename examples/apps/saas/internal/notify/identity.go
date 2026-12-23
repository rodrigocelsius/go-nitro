package notify

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// AuthMessage is the data of auth.message: identity renders the text.
type AuthMessage struct {
	Kind    string
	Subject string
	Text    string
}

// AuthMailer is identity's Mailer (identity.WithMailer): its e-mails become
// auth.message notifications, retried and listed with the other deliveries.
var AuthMailer = &authMailer{}

type authMailer struct {
	n atomic.Pointer[nitronotify.Notify]
}

func (m *authMailer) Send(ctx context.Context, msg identity.Message) error {
	n := m.n.Load()
	if n == nil {
		return errors.New("notify: not set up")
	}
	_, err := n.Send(ctx, "auth.message", []nitronotify.Recipient{{Email: msg.To}},
		AuthMessage{Kind: msg.Kind, Subject: msg.Subject, Text: msg.Text})
	return err
}

// Sessions is identity (auth.SetupIdentity stores it): a feed stream ends
// at its next heartbeat once its session does (logout, revocation,
// password change, account disabled).
var Sessions atomic.Pointer[identity.Identity]

func streamCheck(c *nitro.Ctx) func(context.Context) error {
	if id := Sessions.Load(); id != nil {
		return id.SessionCheck(c)
	}
	return nil
}
