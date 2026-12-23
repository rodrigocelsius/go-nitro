package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"strings"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

//go:embed templates
var templates embed.FS

// Message is the data of message.received.
type Message struct {
	From string
	Text string
}

// AuthMessage is the data of auth.message: identity renders the text.
type AuthMessage struct {
	Kind    string
	Subject string
	Text    string
}

// Types is the catalog: templates are checked against the samples at boot.
var Types = notify.Define(templates,
	notify.Type("message.received", notify.Category("messages"), notify.Channels(notify.Mail, notify.InApp),
		notify.Sample(Message{From: "Ana", Text: "Hello"})),
	// identity's e-mails: required, so preferences never stop them.
	notify.Type("auth.message", notify.Category("account"), notify.Channels(notify.Mail), notify.Required(),
		notify.Sample(AuthMessage{Kind: "verify_email", Subject: "Verify", Text: "Open the link"})),
)

// AuthMailer hands identity's e-mails to notify: queued in the outbox,
// retried, and listed with the other deliveries. *n is read at send time,
// so identity can be built before notify.
func AuthMailer(n **notify.Notify) identity.Mailer {
	return identity.MailerFunc(func(ctx context.Context, m identity.Message) error {
		if *n == nil {
			return errors.New("notify: not set up")
		}
		_, err := (*n).Send(ctx, "auth.message", []notify.Recipient{{Email: m.To}},
			AuthMessage{Kind: m.Kind, Subject: m.Subject, Text: m.Text})
		return err
	})
}

// Accounts resolves notification recipients (account ids) to their e-mail
// and name, at delivery time.
type Accounts struct{ ID *identity.Identity }

func (a Accounts) Resolve(ctx context.Context, _, id string) (notify.Recipient, error) {
	acc, err := a.ID.Store().AccountByID(ctx, id)
	if err != nil {
		return notify.Recipient{}, notify.ErrNotFound
	}
	if acc.EmailVerifiedAt == nil {
		return notify.Recipient{ID: acc.ID, Name: acc.Name}, nil // feed only
	}
	return notify.Recipient{ID: acc.ID, Email: acc.Email, Name: acc.Name}, nil
}

// Routes mounts identity at /auth, the notification feed at /notifications
// and POST /messages, which notifies the recipient.
func Routes(app *nitro.App, id *identity.Identity, n *notify.Notify) {
	id.Mount(app, "/auth")
	auth := id.Middleware()
	n.Mount(app, "/notifications", notify.Use(auth),
		notify.RecipientOf(func(c *nitro.Ctx) (string, string, error) {
			p := identity.PrincipalFrom(c)
			if p == nil {
				return "", "", notify.ErrUnauthenticated
			}
			return p.TenantID, p.AccountID, nil // an API key (no account) gets 401
		}))
	app.Post("/messages", func(c *nitro.Ctx) error {
		p := identity.PrincipalFrom(c)
		if p == nil || p.AccountID == "" {
			return notify.ErrUnauthenticated
		}
		var in struct {
			To   string `json:"to"`
			Text string `json:"text"`
		}
		if json.Unmarshal(c.Body(), &in) != nil {
			return nitro.BadRequest("malformed JSON body")
		}
		in.Text = strings.TrimSpace(in.Text)
		if in.To == "" || in.Text == "" || len(in.Text) > 2000 {
			return nitro.BadRequest("to and text (up to 2000 characters) are required")
		}
		to, err := id.Store().AccountByID(c.Context(), in.To)
		if err != nil {
			return nitro.NotFound("no such account")
		}
		from := p.Email
		if acc, err := id.Store().AccountByID(c.Context(), p.AccountID); err == nil && acc.Name != "" {
			from = acc.Name
		}
		if _, err := n.Send(c.Context(), "message.received", notify.To(to.ID), Message{From: from, Text: in.Text}); err != nil {
			return err
		}
		return c.Accepted(nitro.Map{"sent": true})
	}, auth)
}
