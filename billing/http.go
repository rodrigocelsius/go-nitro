package billing

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// maxWebhookBody bounds a provider notification.
const maxWebhookBody = 256 << 10

var providerRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// MountWebhooks registers POST prefix+"/webhooks/:provider" (e.g.
// /billing/webhooks/stripe), public and without a session: each provider
// verifies its own signature. Replays are acknowledged and ignored; a
// failure to apply answers 500 so the provider retries.
func (b *Billing) MountWebhooks(app *nitro.App, prefix string) {
	app.Post(prefix+"/webhooks/:provider", b.hWebhook)
}

func (b *Billing) hWebhook(c *nitro.Ctx) error {
	name := c.Param("provider")
	if !providerRE.MatchString(name) {
		return ErrNotFound
	}
	name = string(append([]byte(nil), name...)) // the request's buffers are reused
	body := c.Body()
	if len(body) > maxWebhookBody {
		return c.Error(http.StatusRequestEntityTooLarge, "body too large")
	}
	req := WebhookRequest{Header: http.Header{}, Query: url.Values{}, Body: append([]byte(nil), body...)}
	c.Fasthttp().Request.Header.VisitAll(func(k, v []byte) { req.Header.Add(string(k), string(v)) })
	c.VisitQueryArgs(func(k, v string) { req.Query.Add(string(append([]byte(nil), k...)), string(append([]byte(nil), v...))) })
	err := b.HandleWebhook(c.Context(), name, req)
	var be *Error
	switch {
	case err == nil:
		c.SetHeader("Cache-Control", "no-store")
		return c.OK(nitro.Map{"received": true})
	case errors.As(err, &be):
		return be // 401 bad signature, 422 bad body, 404 unknown provider
	}
	b.log.Error("billing: webhook", "provider", name, "err", err)
	return c.Error(http.StatusInternalServerError, "could not apply the notification")
}
