package notify

import (
	"context"
	"errors"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/mail"
)

// mailChannel delivers the Mail channel through a mail.Sender.
type mailChannel struct {
	sender mail.Sender
	n      *Notify
}

func (mailChannel) Name() ChannelName { return Mail }

func (c *mailChannel) Deliver(ctx context.Context, m *Message) error {
	if m.Recipient.Email == "" {
		return Permanent(errors.New("recipient has no e-mail address"))
	}
	e := mail.Email{To: m.Recipient.Email, ToName: m.Recipient.Name, Subject: m.Subject,
		Text: m.Text, HTML: m.HTML, Unsubscribe: m.Unsubscribe, ID: m.ID}
	if c.n != nil && c.n.mailFrom != nil {
		from, dkim, err := c.n.mailFrom(ctx, m)
		if err != nil {
			return err
		}
		e.From, e.DKIM = from, dkim
	}
	err := c.sender.Send(ctx, e)
	if errors.Is(err, mail.ErrInvalidAddress) || errors.Is(err, mail.ErrDKIM) || errors.Is(err, mail.ErrInvalidHeader) || mail.PermanentSMTP(err) {
		return Permanent(err)
	}
	return err
}

// logChannel writes a line per message: development and audit trails.
type logChannel struct{ n *Notify }

func (logChannel) Name() ChannelName { return Log }

func (c logChannel) Deliver(_ context.Context, m *Message) error {
	c.n.log.Info("notify: notification", "type", m.Notification.Type, "recipient_id", m.Recipient.ID,
		"tenant_id", m.Notification.TenantID, "title", m.Title)
	return nil
}

// webhookChannel hands the message to Hooks.OnWebhook.
type webhookChannel struct {
	fn func(ctx context.Context, m *Message) error
}

func (webhookChannel) Name() ChannelName { return Webhook }

func (c webhookChannel) Deliver(ctx context.Context, m *Message) error { return c.fn(ctx, m) }

// inAppItem renders the feed item of a notification ("" skip reason when
// it is delivered).
func (n *Notify) inAppItem(ctx context.Context, t *TypeDef, nt *Notification, now time.Time) (*FeedItem, string, error) {
	if skip, err := n.preferenceSkip(ctx, t, nt.TenantID, nt.RecipientID, InApp); err != nil || skip != "" {
		return nil, skip, err
	}
	data, err := t.decode(nt.Data)
	if err != nil {
		return nil, "", err
	}
	locale := n.localeOf(nt, nt.Recipient)
	r, err := t.render(InApp, locale, View{Data: data, Recipient: nt.Recipient, Items: []any{data}, Locale: locale, AppURL: n.cfg.AppURL})
	if err != nil {
		return nil, "", err
	}
	return &FeedItem{ID: newID(), TenantID: nt.TenantID, RecipientID: nt.RecipientID, NotificationID: nt.ID, Type: nt.Type,
		Title: clip(r.Title, 300), Body: clip(r.Body, 4000), URL: clip(r.URL, 2000), Data: nt.Data, CreatedAt: now}, "", nil
}

func (n *Notify) localeOf(nt *Notification, r Recipient) string {
	switch {
	case nt.Locale != "":
		return nt.Locale
	case r.Locale != "":
		return r.Locale
	}
	return n.cfg.DefaultLocale
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// preferenceSkip says why the recipient does not want this channel ("" =
// deliver). Required types always reach e-mail and in-app.
func (n *Notify) preferenceSkip(ctx context.Context, t *TypeDef, tenantID, recipientID string, ch ChannelName) (string, error) {
	if recipientID == "" || !userChannel(ch) || (t.Required && (ch == Mail || ch == InApp)) {
		return "", nil
	}
	prefs, err := n.store.Preferences(ctx, tenantID, recipientID)
	if err != nil {
		return "", err
	}
	for _, p := range prefs {
		if p.Category == t.Category && p.Channel == ch && !p.Enabled {
			return "preference", nil
		}
	}
	return "", nil
}
