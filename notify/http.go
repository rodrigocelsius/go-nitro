package notify

import (
	"context"
	"encoding/json"
	"html"
	"strconv"
	"strings"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// MountOption tunes Mount.
type MountOption func(*mountOptions)

// PermManage is checked by the tenant administration routes. With
// identity, declare it in the app's catalog:
// authz.Resource("notifications", "manage").
const PermManage = "notifications.manage"

type mountOptions struct {
	recipient func(c *nitro.Ctx) (tenantID, recipientID string, err error)
	tenant    func(c *nitro.Ctx) (string, error)
	authorize func(c *nitro.Ctx, perm string) error
	mws       []nitro.Handler
	heartbeat time.Duration
	lifetime  time.Duration
	check     func(c *nitro.Ctx) func(ctx context.Context) error
}

// RecipientOf says whose feed a request reads (required): the signed-in
// user and their tenant. With identity:
//
//	notify.RecipientOf(func(c *nitro.Ctx) (string, string, error) {
//	    s, err := authz.From(c)
//	    if err != nil {
//	        return "", "", err
//	    }
//	    return s.TenantID, s.UserID, nil
//	})
func RecipientOf(fn func(c *nitro.Ctx) (tenantID, recipientID string, err error)) MountOption {
	return func(o *mountOptions) { o.recipient = fn }
}

// TenantOf and AuthorizeWith enable the tenant administration routes
// (chat targets, deliveries, resend): the tenant a request acts for, and a
// check of PermManage. Without both, those routes are not mounted.
func TenantOf(fn func(c *nitro.Ctx) (string, error)) MountOption {
	return func(o *mountOptions) { o.tenant = fn }
}

// AuthorizeWith checks perm (PermManage) for the request; return an error
// to refuse. With identity:
//
//	notify.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) })
func AuthorizeWith(fn func(c *nitro.Ctx, perm string) error) MountOption {
	return func(o *mountOptions) { o.authorize = fn }
}

// Use runs mws before every signed-in route (not /unsubscribe, which the
// e-mail link opens without a session).
func Use(mws ...nitro.Handler) MountOption {
	return func(o *mountOptions) { o.mws = append(o.mws, mws...) }
}

// StreamTiming changes the SSE heartbeat (default 25s) and how long a
// stream stays open before the client reconnects (default 30m).
func StreamTiming(heartbeat, lifetime time.Duration) MountOption {
	return func(o *mountOptions) { o.heartbeat, o.lifetime = heartbeat, lifetime }
}

// StreamCheck re-checks the caller of a feed stream at every heartbeat:
// fn runs when the stream opens and returns the check; once it fails the
// stream sends an "error" event and ends. With identity, a logout, a
// revoked session or a disabled account then closes the stream within one
// heartbeat:
//
//	notify.StreamCheck(id.SessionCheck)
//
// Without it a stream lives until its lifetime ends (StreamTiming).
func StreamCheck(fn func(c *nitro.Ctx) func(ctx context.Context) error) MountOption {
	return func(o *mountOptions) { o.check = fn }
}

// Mount registers the recipient API under prefix (e.g. "/notifications"):
//
//	GET    /                 ?unread=true&cursor=&limit=   the feed
//	GET    /unread-count
//	POST   /:id/read         POST /read-all                DELETE /:id (archive)
//	GET    /stream           server-sent events: unread_count, notification
//	GET    /preferences      PUT /preferences {"preferences":[{category, channel, enabled}]}
//	GET    /devices          POST /devices {kind, token}   DELETE /devices/:id
//	GET    /devices/config   push kinds and public keys (the Web Push VAPID key)
//	GET    /unsubscribe?token=   POST /unsubscribe?token=   (public, RFC 8058 one-click)
//
// With TenantOf and AuthorizeWith, the tenant's administration
// (notifications.manage):
//
//	GET    /chat-targets     POST /chat-targets {kind, url, description, categories}   DELETE /chat-targets/:id
//	GET    /deliveries       ?status=&channel=&type=&recipient_id=&cursor=&limit=
//	POST   /deliveries/:id/resend
//
// Every signed-in route acts on the caller's own feed only (another
// recipient's item answers 404). Mount panics without RecipientOf, so no
// feed is ever served unguarded.
func (n *Notify) Mount(app *nitro.App, prefix string, opts ...MountOption) {
	o := mountOptions{heartbeat: 25 * time.Second, lifetime: 30 * time.Minute}
	for _, fn := range opts {
		fn(&o)
	}
	if o.recipient == nil {
		panic("notify: Mount needs notify.RecipientOf")
	}
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	path := prefix + "/unsubscribe"
	n.unsub.Store(&path)

	pub := app.Group(prefix)
	pub.Get("/unsubscribe", n.hUnsubscribePage)
	pub.Post("/unsubscribe", n.hUnsubscribe)

	g := app.Group(prefix, o.mws...)
	h := func(fn func(c *nitro.Ctx, tenant, rcpt string) error) nitro.Handler {
		return func(c *nitro.Ctx) error {
			c.SetHeader("Cache-Control", "no-store")
			tenant, rcpt, err := o.recipient(c)
			if err != nil {
				return err
			}
			if rcpt == "" {
				return ErrUnauthenticated
			}
			// Values read from the request may alias fasthttp's buffers.
			return fn(c, strings.Clone(tenant), strings.Clone(rcpt))
		}
	}
	g.Get("/", h(n.hFeed))
	g.Get("/unread-count", h(n.hUnreadCount))
	g.Post("/read-all", h(n.hReadAll))
	g.Get("/stream", h(func(c *nitro.Ctx, tenant, rcpt string) error { return n.hStream(c, tenant, rcpt, o) }))
	g.Get("/preferences", h(n.hPreferences))
	g.Put("/preferences", h(n.hSetPreferences))
	g.Get("/devices", h(n.hDevices))
	g.Get("/devices/config", h(func(c *nitro.Ctx, _, _ string) error { return c.OK(n.PushConfig()) }))
	g.Post("/devices", h(n.hRegisterDevice))
	g.Delete("/devices/:id", h(n.hUnregisterDevice))
	g.Post("/:id/read", h(n.hRead))
	g.Delete("/:id", h(n.hArchive))

	if o.tenant == nil || o.authorize == nil {
		return
	}
	a := func(fn func(c *nitro.Ctx, tenant string) error) nitro.Handler {
		return func(c *nitro.Ctx) error {
			c.SetHeader("Cache-Control", "no-store")
			if err := o.authorize(c, PermManage); err != nil {
				return err
			}
			tenant, err := o.tenant(c)
			if err != nil {
				return err
			}
			return fn(c, strings.Clone(tenant))
		}
	}
	g.Get("/chat-targets", a(n.hChatTargets))
	g.Post("/chat-targets", a(n.hCreateChatTarget))
	g.Delete("/chat-targets/:id", a(n.hDeleteChatTarget))
	g.Get("/deliveries", a(n.hDeliveries))
	g.Post("/deliveries/:id/resend", a(n.hResend))
}

func bind(c *nitro.Ctx, v any) error {
	body := c.Body()
	if len(body) > 64<<10 {
		return invalidInput("body larger than 64 KiB")
	}
	if len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return invalidInput("malformed request body")
	}
	return nil
}

func (n *Notify) hChatTargets(c *nitro.Ctx, tenant string) error {
	list, err := n.ChatTargets(c.Context(), tenant)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"chat_targets": list})
}

func (n *Notify) hCreateChatTarget(c *nitro.Ctx, tenant string) error {
	var in ChatTargetInput
	if err := bind(c, &in); err != nil {
		return err
	}
	t, err := n.CreateChatTarget(c.Context(), tenant, in)
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"chat_target": t})
}

func (n *Notify) hDeleteChatTarget(c *nitro.Ctx, tenant string) error {
	if err := n.DeleteChatTarget(c.Context(), tenant, param(c, "id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (n *Notify) hDeliveries(c *nitro.Ctx, tenant string) error {
	q := DeliveryQuery{TenantID: tenant, RecipientID: strings.Clone(c.Query("recipient_id")), Status: DeliveryStatus(strings.Clone(c.Query("status"))),
		Channel: ChannelName(strings.Clone(c.Query("channel"))), Type: strings.Clone(c.Query("type"))}
	if s := c.Query("limit"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 || v > 100 {
			return invalidInput("limit: 1 to 100")
		}
		q.Limit = v
	}
	page, err := n.Deliveries(c.Context(), q, strings.Clone(c.Query("cursor")))
	if err != nil {
		return err
	}
	return c.OK(page)
}

func (n *Notify) hResend(c *nitro.Ctx, tenant string) error {
	d, err := n.Resend(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.Accepted(nitro.Map{"delivery": d})
}

func param(c *nitro.Ctx, name string) string { return strings.Clone(c.Param(name)) }

func (n *Notify) hFeed(c *nitro.Ctx, tenant, rcpt string) error {
	limit := 0
	if s := c.Query("limit"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 || v > 100 {
			return invalidInput("limit: 1 to 100")
		}
		limit = v
	}
	page, err := n.Feed(c.Context(), tenant, rcpt, c.Query("unread") == "true", strings.Clone(c.Query("cursor")), limit)
	if err != nil {
		return err
	}
	return c.OK(page)
}

func (n *Notify) hUnreadCount(c *nitro.Ctx, tenant, rcpt string) error {
	k, err := n.UnreadCount(c.Context(), tenant, rcpt)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"count": k})
}

func (n *Notify) hRead(c *nitro.Ctx, tenant, rcpt string) error {
	if err := n.MarkRead(c.Context(), tenant, rcpt, param(c, "id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (n *Notify) hReadAll(c *nitro.Ctx, tenant, rcpt string) error {
	k, err := n.MarkAllRead(c.Context(), tenant, rcpt)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"updated": k})
}

func (n *Notify) hArchive(c *nitro.Ctx, tenant, rcpt string) error {
	if err := n.Archive(c.Context(), tenant, rcpt, param(c, "id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (n *Notify) hPreferences(c *nitro.Ctx, tenant, rcpt string) error {
	p, err := n.Preferences(c.Context(), tenant, rcpt)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"categories": p})
}

func (n *Notify) hSetPreferences(c *nitro.Ctx, tenant, rcpt string) error {
	var in struct {
		Preferences []Preference `json:"preferences"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	if err := n.SetPreferences(c.Context(), tenant, rcpt, in.Preferences); err != nil {
		return err
	}
	return n.hPreferences(c, tenant, rcpt)
}

// hStream serves server-sent events: unread_count at once and after every
// change, notification for each new item, ping as a heartbeat.
func (n *Notify) hStream(c *nitro.Ctx, tenant, rcpt string, o mountOptions) error {
	// Checked here to answer 429; the subscription itself is made inside
	// the stream, so a stream that never starts holds no slot.
	if n.hub.open(tenant, rcpt) >= n.cfg.MaxStreams {
		return ErrTooManyStreams
	}
	var check func(ctx context.Context) error
	if o.check != nil {
		check = o.check(c) // while the request is live
	}
	return nitro.SSECreate(func(sse nitro.SSE) {
		sub, ok := n.hub.subscribe(tenant, rcpt, n.cfg.MaxStreams)
		if !ok {
			_ = sse.Send("error", map[string]string{"code": ErrTooManyStreams.Code})
			return
		}
		defer n.hub.unsubscribe(tenant, rcpt, sub)
		count := func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			k, err := n.store.UnreadCount(ctx, tenant, rcpt)
			if err != nil {
				return nil // try again on the next event
			}
			return sse.Send("unread_count", map[string]int{"count": k})
		}
		if sse.Retry(3000) != nil || count() != nil {
			return
		}
		beat := time.NewTicker(o.heartbeat)
		defer beat.Stop()
		end := time.NewTimer(o.lifetime)
		defer end.Stop()
		for {
			select {
			case e := <-sub.ch:
				if e.Item != nil && sse.Send("notification", e.Item) != nil {
					return
				}
				if count() != nil {
					return
				}
			case <-beat.C:
				if check != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					err := check(ctx)
					cancel()
					if err != nil {
						_ = sse.Send("error", map[string]string{"code": ErrUnauthenticated.Code})
						return
					}
				}
				if sse.SendRaw("ping", "{}") != nil {
					return
				}
			case <-end.C:
				return
			case <-n.closing:
				return
			}
		}
	})(c)
}

const unsubscribePage = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>%s</title>
<style>body{font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;line-height:1.5}button{font:inherit;padding:.5rem 1rem}</style>
</head><body>%s</body></html>`

func page(c *nitro.Ctx, status int, title, body string) error {
	c.SetHeader("Cache-Control", "no-store")
	c.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	c.SetHeader("Referrer-Policy", "no-referrer")
	out := strings.Replace(strings.Replace(unsubscribePage, "%s", html.EscapeString(title), 1), "%s", body, 1)
	return c.Bytes(status, []byte(out), "text/html; charset=utf-8")
}

// hUnsubscribePage asks for confirmation: a GET must not change anything
// (mail scanners open links).
func (n *Notify) hUnsubscribePage(c *nitro.Ctx) error {
	token := strings.Clone(c.Query("token"))
	_, _, category, err := n.ParseUnsubscribeToken(token)
	if err != nil {
		return page(c, 400, "Invalid link", "<p>This link is invalid or has expired.</p>")
	}
	return page(c, 200, "Unsubscribe", `<p>Stop e-mails about <strong>`+html.EscapeString(category)+`</strong>?</p>`+
		`<form method="post"><input type="hidden" name="token" value="`+html.EscapeString(token)+`">`+
		`<button type="submit">Unsubscribe</button></form>`)
}

// hUnsubscribe turns the category's e-mail off: the confirmation form and
// mail clients' one-click POST (RFC 8058) both land here.
func (n *Notify) hUnsubscribe(c *nitro.Ctx) error {
	token := strings.Clone(c.Query("token"))
	if token == "" {
		token = strings.Clone(c.FormValue("token"))
	}
	category, err := n.Unsubscribe(c.Context(), token)
	if err != nil {
		return page(c, 400, "Invalid link", "<p>This link is invalid or has expired.</p>")
	}
	return page(c, 200, "Unsubscribed", `<p>You will no longer receive e-mails about <strong>`+html.EscapeString(category)+`</strong>.</p>`)
}

// CloseStreams ends every open feed stream (clients reconnect elsewhere).
// Call it before app.Shutdown: the server waits for open connections, and
// a stream stays open until its lifetime ends.
func (n *Notify) CloseStreams() { n.closeMu.Do(func() { close(n.closing) }) }

func (n *Notify) hDevices(c *nitro.Ctx, tenant, rcpt string) error {
	list, err := n.Devices(c.Context(), tenant, rcpt)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"devices": list})
}

func (n *Notify) hRegisterDevice(c *nitro.Ctx, tenant, rcpt string) error {
	var in struct {
		Kind  string `json:"kind"`
		Token string `json:"token"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	d, err := n.RegisterDevice(c.Context(), tenant, rcpt, in.Kind, in.Token)
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"device": d})
}

func (n *Notify) hUnregisterDevice(c *nitro.Ctx, tenant, rcpt string) error {
	if err := n.UnregisterDevice(c.Context(), tenant, rcpt, param(c, "id")); err != nil {
		return err
	}
	return c.NoContent()
}
