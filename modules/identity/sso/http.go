package sso

import (
	"encoding/json"
	"strings"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/valyala/fasthttp"
)

// Mount serves the sign-in endpoints under prefix, which Config.BaseURL
// must reach:
//
//	POST {prefix}/discover        {email} → {enabled, enforced, org_id}
//	GET  {prefix}/start           ?org= or ?email=, and identity's redirect, mode, code_challenge, remember
//	GET  {prefix}/:org/metadata   the service provider's metadata
//	POST {prefix}/:org/acs        the provider's answer (SAMLResponse, RelayState)
func (s *Service) Mount(app *nitro.App, prefix string) {
	prefix = "/" + strings.Trim(prefix, "/")
	g := app.Group(prefix)
	pub := s.id.LimitIP()
	g.Post("/discover", s.hDiscover, pub)
	g.Get("/start", s.hStart, pub)
	g.Get("/:org/metadata", s.hMetadata, pub)
	g.Post("/:org/acs", s.hACS, pub)
}

// MountSettings serves the administrators' endpoints under prefix (e.g.
// "/auth", next to identity's organization routes), signed in:
//
//	GET    {prefix}/orgs/:org/sso          the configuration and what to set at the provider
//	PUT    {prefix}/orgs/:org/sso          set the provider, domains, role, enforcement (sudo)
//	POST   {prefix}/orgs/:org/sso/verify   check the domains' TXT records
//	DELETE {prefix}/orgs/:org/sso          remove (sudo)
func (s *Service) MountSettings(app *nitro.App, prefix string) {
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	g := app.Group(prefix)
	auth := s.id.Middleware()
	g.Get("/orgs/:org/sso", s.hSettings, auth)
	g.Put("/orgs/:org/sso", s.hConfigure, auth)
	g.Post("/orgs/:org/sso/verify", s.hVerify, auth)
	g.Delete("/orgs/:org/sso", s.hDisable, auth)
}

func param(c *nitro.Ctx, name string) string { return strings.Clone(c.Param(name)) }
func query(c *nitro.Ctx, name string) string { return strings.Clone(c.Query(name)) }

func meta(c *nitro.Ctx) identity.Meta {
	return identity.Meta{IP: strings.Clone(c.ClientIP()), UserAgent: strings.Clone(c.Header("User-Agent"))}
}

func (s *Service) hDiscover(c *nitro.Ctx) error {
	var in struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return invalid("the body must be {email}")
	}
	d, err := s.Discover(c.Context(), in.Email)
	if err != nil {
		return err
	}
	return c.OK(d)
}

func (s *Service) hStart(c *nitro.Ctx) error {
	u, cookie, err := s.Start(c.Context(), query(c, "org"), query(c, "email"), identity.OAuthStartInput{
		Redirect: query(c, "redirect"), Kind: identity.SessionKind(query(c, "mode")),
		Remember: query(c, "remember") == "true", CodeChallenge: query(c, "code_challenge"),
	})
	if err != nil {
		return err
	}
	s.id.SetFederatedCookie(c, cookie, s.id.FederatedCookieMaxAge())
	c.SetHeader("Cache-Control", "no-store")
	return c.Redirect(u, fasthttp.StatusFound)
}

func (s *Service) hMetadata(c *nitro.Ctx) error {
	b, err := s.Metadata(c.Context(), param(c, "org"))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "public, max-age=300")
	return c.Bytes(200, b, "application/samlmetadata+xml")
}

func (s *Service) hACS(c *nitro.Ctx) error {
	res := s.Finish(c.Context(), param(c, "org"), strings.Clone(c.FormValue("SAMLResponse")),
		strings.Clone(c.FormValue("RelayState")), s.id.FederatedCookie(c), meta(c))
	s.id.SetFederatedCookie(c, "", -1)
	s.id.SetSessionCookie(c, res.Credentials)
	c.SetHeader("Cache-Control", "no-store")
	c.SetHeader("Referrer-Policy", "no-referrer")
	return c.Redirect(res.Redirect, fasthttp.StatusSeeOther)
}

func (s *Service) hSettings(c *nitro.Ctx) error {
	v, err := s.Settings(c.Context(), identity.PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	return c.OK(v)
}

func (s *Service) hConfigure(c *nitro.Ctx) error {
	var in Input
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return invalid("the body is not valid JSON")
	}
	v, err := s.Configure(c.Context(), identity.PrincipalFrom(c), param(c, "org"), in)
	if err != nil {
		return err
	}
	return c.OK(v)
}

func (s *Service) hVerify(c *nitro.Ctx) error {
	v, err := s.VerifyDomains(c.Context(), identity.PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	return c.OK(v)
}

func (s *Service) hDisable(c *nitro.Ctx) error {
	if err := s.Disable(c.Context(), identity.PrincipalFrom(c), param(c, "org")); err != nil {
		return err
	}
	return c.NoContent()
}
