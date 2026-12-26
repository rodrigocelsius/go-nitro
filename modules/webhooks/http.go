package webhooks

import (
	"encoding/json"
	"strings"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Permissions checked by the management API. With identity, declare them
// in the app's catalog: authz.Resource("webhooks", "read", "manage").
const (
	PermRead   = "webhooks.read"
	PermManage = "webhooks.manage"
)

// MountOption tunes Mount.
type MountOption func(*mountOptions)

type mountOptions struct {
	tenant    func(c *nitro.Ctx) (string, error)
	authorize func(c *nitro.Ctx, perm string) error
	mws       []nitro.Handler
}

// TenantOf says which tenant a request acts for (required). With identity:
//
//	webhooks.TenantOf(func(c *nitro.Ctx) (string, error) {
//	    s, err := authz.From(c)
//	    if err != nil {
//	        return "", err
//	    }
//	    return s.TenantID, nil
//	})
func TenantOf(fn func(c *nitro.Ctx) (string, error)) MountOption {
	return func(o *mountOptions) { o.tenant = fn }
}

// AuthorizeWith checks perm (PermRead or PermManage) for the request
// (required); return an error to refuse. With identity:
//
//	webhooks.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) })
func AuthorizeWith(fn func(c *nitro.Ctx, perm string) error) MountOption {
	return func(o *mountOptions) { o.authorize = fn }
}

// Use runs mws before every route of the API, such as the app's
// authentication middleware when it is not app-wide:
//
//	wh.Mount(app, "/webhooks", webhooks.Use(id.Middleware()), …)
func Use(mws ...nitro.Handler) MountOption {
	return func(o *mountOptions) { o.mws = append(o.mws, mws...) }
}

// Mount registers the management API under prefix. Every route acts on the
// caller's tenant only (another tenant's endpoint or message answers 404),
// with webhooks.read to read and webhooks.manage to change:
//
//	GET    /event-types
//	GET    /endpoints                        POST /endpoints
//	GET    /endpoints/:id                    PATCH /endpoints/:id     DELETE /endpoints/:id
//	POST   /endpoints/:id/rotate-secret      POST /endpoints/:id/enable    POST /endpoints/:id/disable
//	POST   /endpoints/:id/test               POST /endpoints/:id/recover {"since"}
//	GET    /messages?event_type=&since=&cursor=&limit=
//	GET    /messages/:id                     GET /messages/:id/attempts
//	POST   /messages/:id/resend {"endpoint_id"}
//
// Secrets appear only in the answers of POST /endpoints and rotate-secret,
// sent with Cache-Control: no-store.
//
// The module does not depend on identity: TenantOf and AuthorizeWith say
// who the caller is and what it may do (nitrogen install webhooks generates
// them from identity's authz). Mount panics without them, so no API is
// ever served unguarded.
func (w *Webhooks) Mount(app *nitro.App, prefix string, opts ...MountOption) {
	var o mountOptions
	for _, fn := range opts {
		fn(&o)
	}
	if o.tenant == nil || o.authorize == nil {
		panic("webhooks: Mount needs webhooks.TenantOf and webhooks.AuthorizeWith")
	}
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	g := app.Group(prefix, o.mws...)
	h := func(perm string, fn func(c *nitro.Ctx, tenant string) error) nitro.Handler {
		return func(c *nitro.Ctx) error {
			c.SetHeader("Cache-Control", "no-store")
			if err := o.authorize(c, perm); err != nil {
				return err
			}
			tenant, err := o.tenant(c)
			if err != nil {
				return err
			}
			// Values read from the request may alias fasthttp's buffers,
			// reused by the next request: the store must keep a copy.
			return fn(c, strings.Clone(tenant))
		}
	}
	g.Get("/event-types", h(PermRead, w.hEventTypes))
	g.Get("/endpoints", h(PermRead, w.hEndpoints))
	g.Post("/endpoints", h(PermManage, w.hCreateEndpoint))
	g.Get("/endpoints/:id", h(PermRead, w.hEndpoint))
	g.Patch("/endpoints/:id", h(PermManage, w.hUpdateEndpoint))
	g.Delete("/endpoints/:id", h(PermManage, w.hDeleteEndpoint))
	g.Post("/endpoints/:id/rotate-secret", h(PermManage, w.hRotateSecret))
	g.Post("/endpoints/:id/enable", h(PermManage, w.hEnableEndpoint))
	g.Post("/endpoints/:id/disable", h(PermManage, w.hDisableEndpoint))
	g.Post("/endpoints/:id/test", h(PermManage, w.hTestEndpoint))
	g.Post("/endpoints/:id/recover", h(PermManage, w.hRecover))
	g.Get("/messages", h(PermRead, w.hMessages))
	g.Get("/messages/:id", h(PermRead, w.hMessage))
	g.Get("/messages/:id/attempts", h(PermRead, w.hAttempts))
	g.Post("/messages/:id/resend", h(PermManage, w.hResend))
}

// bind decodes a JSON body into v; an empty body leaves v zero.
func bind(c *nitro.Ctx, v any) error {
	body := c.Body()
	if len(body) == 0 {
		return nil
	}
	if len(body) > 64<<10 {
		return ErrPayloadTooLarge
	}
	if err := json.Unmarshal(body, v); err != nil {
		return invalidInput("malformed request body")
	}
	return nil
}

func param(c *nitro.Ctx, name string) string { return strings.Clone(c.Param(name)) }

func (w *Webhooks) hEventTypes(c *nitro.Ctx, _ string) error {
	out := nitro.Map{"event_types": w.catalog.All()}
	if pk := w.PublicKey(); pk != "" {
		out["public_key"] = pk
	}
	return c.OK(out)
}

func (w *Webhooks) hEndpoints(c *nitro.Ctx, tenant string) error {
	list, err := w.Endpoints(c.Context(), tenant)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"endpoints": list})
}

func (w *Webhooks) hCreateEndpoint(c *nitro.Ctx, tenant string) error {
	var in struct {
		URL         string   `json:"url"`
		Description string   `json:"description"`
		Format      string   `json:"format"`
		EventTypes  []string `json:"event_types"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	e, err := w.CreateEndpoint(c.Context(), tenant, EndpointInput{URL: in.URL, Description: in.Description, EventTypes: in.EventTypes, Format: in.Format})
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"endpoint": e.Endpoint, "secret": e.Secret})
}

func (w *Webhooks) hEndpoint(c *nitro.Ctx, tenant string) error {
	e, err := w.Endpoint(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"endpoint": e})
}

func (w *Webhooks) hUpdateEndpoint(c *nitro.Ctx, tenant string) error {
	var in struct {
		URL         *string   `json:"url"`
		Description *string   `json:"description"`
		Format      *string   `json:"format"`
		EventTypes  *[]string `json:"event_types"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	e, err := w.UpdateEndpoint(c.Context(), tenant, param(c, "id"), EndpointPatch{URL: in.URL, Description: in.Description, EventTypes: in.EventTypes, Format: in.Format})
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"endpoint": e})
}

func (w *Webhooks) hDeleteEndpoint(c *nitro.Ctx, tenant string) error {
	if err := w.DeleteEndpoint(c.Context(), tenant, param(c, "id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (w *Webhooks) hRotateSecret(c *nitro.Ctx, tenant string) error {
	secret, err := w.RotateSecret(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"secret": secret, "previous_valid_for_seconds": int(w.cfg.RotationOverlap / time.Second)})
}

func (w *Webhooks) hEnableEndpoint(c *nitro.Ctx, tenant string) error {
	e, err := w.EnableEndpoint(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"endpoint": e})
}

func (w *Webhooks) hDisableEndpoint(c *nitro.Ctx, tenant string) error {
	id := param(c, "id")
	if err := w.DisableEndpoint(c.Context(), tenant, id); err != nil {
		return err
	}
	e, err := w.Endpoint(c.Context(), tenant, id)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"endpoint": e})
}

func (w *Webhooks) hTestEndpoint(c *nitro.Ctx, tenant string) error {
	m, err := w.SendTest(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.Accepted(nitro.Map{"message": m})
}

func (w *Webhooks) hRecover(c *nitro.Ctx, tenant string) error {
	var in struct {
		Since time.Time `json:"since"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	n, err := w.Recover(c.Context(), tenant, param(c, "id"), in.Since)
	if err != nil {
		return err
	}
	return c.Accepted(nitro.Map{"requeued": n})
}

func (w *Webhooks) hMessages(c *nitro.Ctx, tenant string) error {
	f := MessageFilter{EventType: strings.Clone(c.Query("event_type")), EndpointID: strings.Clone(c.Query("endpoint_id")),
		Cursor: strings.Clone(c.Query("cursor"))}
	if s := c.Query("since"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return invalidInput("since: RFC 3339 date")
		}
		f.Since = t
	}
	if s := c.Query("limit"); s != "" {
		n, err := c.IntE("limit")
		if err != nil || n < 1 || n > maxPage {
			return invalidInput("limit: 1 to 100")
		}
		f.Limit = n
	}
	page, err := w.Messages(c.Context(), tenant, f)
	if err != nil {
		return err
	}
	return c.OK(page)
}

func (w *Webhooks) hMessage(c *nitro.Ctx, tenant string) error {
	m, err := w.Message(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"message": m})
}

func (w *Webhooks) hAttempts(c *nitro.Ctx, tenant string) error {
	list, err := w.Attempts(c.Context(), tenant, param(c, "id"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"attempts": list})
}

func (w *Webhooks) hResend(c *nitro.Ctx, tenant string) error {
	var in struct {
		EndpointID string `json:"endpoint_id"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	n, err := w.Resend(c.Context(), tenant, param(c, "id"), in.EndpointID)
	if err != nil {
		return err
	}
	return c.Accepted(nitro.Map{"requeued": n})
}
