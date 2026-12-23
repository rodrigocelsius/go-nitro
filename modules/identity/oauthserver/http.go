package oauthserver

import (
	"strings"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/valyala/fasthttp"
)

// Mount serves the endpoints under prefix (e.g. "/oauth") and the metadata
// at /.well-known/oauth-authorization-server (RFC 8414):
//
//	POST {prefix}/register              dynamic client registration (RFC 7591)
//	GET  {prefix}/authorize             validates, then redirects to the app's consent page
//	GET  {prefix}/consent               (signed in) what the consent page shows
//	POST {prefix}/consent               (signed in) the person's answer → {redirect_to}
//	POST {prefix}/token                 codes, refresh tokens and device codes (form)
//	POST {prefix}/revoke                token revocation (RFC 7009, form)
//	POST {prefix}/device_authorization  device authorization (RFC 8628, form)
//	GET  {prefix}/device                (signed in) a pending device authorization
//	POST {prefix}/device                (signed in) approve or deny it
//	GET  {prefix}/grants                (signed in) the person's grants
//	DELETE {prefix}/grants/:id          (signed in) revoke one
func (s *Server) Mount(app *nitro.App, prefix string) {
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	g := app.Group(prefix)
	pub := s.id.LimitIP()
	auth := s.id.Middleware()

	app.Get("/.well-known/oauth-authorization-server", s.hMetadata(prefix))
	g.Post("/register", s.hRegister, pub)
	g.Get("/authorize", s.hAuthorize, pub)
	g.Get("/consent", s.hConsent, auth)
	g.Post("/consent", s.hApprove, auth)
	g.Post("/token", s.hToken, pub)
	g.Post("/revoke", s.hRevoke, pub)
	g.Post("/device_authorization", s.hDeviceStart, pub)
	g.Get("/device", s.hDevice, auth)
	g.Post("/device", s.hAnswerDevice, auth)
	g.Get("/grants", s.hGrants, auth)
	g.Delete("/grants/:id", s.hRevokeGrant, auth)
}

func noStore(c *nitro.Ctx) {
	c.SetHeader("Cache-Control", "no-store")
	c.SetHeader("Pragma", "no-cache")
}

func form(c *nitro.Ctx, name string) string  { return strings.Clone(c.FormValue(name)) }
func query(c *nitro.Ctx, name string) string { return strings.Clone(c.Query(name)) }

func meta(c *nitro.Ctx) identity.Meta {
	return identity.Meta{IP: strings.Clone(c.ClientIP()), UserAgent: strings.Clone(c.Header("User-Agent"))}
}

func bind[T any](c *nitro.Ctx) (T, error) {
	var v T
	if len(c.Body()) == 0 {
		return v, nil
	}
	v, err := nitro.Parse[T](c)
	if err != nil {
		return v, ErrInvalidRequest
	}
	return v, nil
}

func (s *Server) hMetadata(prefix string) nitro.Handler {
	return func(c *nitro.Ctx) error {
		base := s.cfg.Issuer + prefix
		scopes := make([]string, 0, len(s.scopes))
		for n := range s.scopes {
			scopes = append(scopes, n)
		}
		m := nitro.Map{
			"issuer":                                s.cfg.Issuer,
			"authorization_endpoint":                base + "/authorize",
			"token_endpoint":                        base + "/token",
			"revocation_endpoint":                   base + "/revoke",
			"device_authorization_endpoint":         base + "/device_authorization",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token", GrantDeviceCode},
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"},
			"scopes_supported":                      scopes,
		}
		if !s.cfg.DisableRegistration {
			m["registration_endpoint"] = base + "/register"
		}
		c.SetHeader("Cache-Control", "public, max-age=300")
		return c.OK(m)
	}
}

func (s *Server) hRegister(c *nitro.Ctx) error {
	in, err := bind[struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}](c)
	if err != nil {
		return err
	}
	cl, err := s.Register(c.Context(), in.ClientName, in.RedirectURIs, c.ClientIP())
	if err != nil {
		return err
	}
	noStore(c)
	return c.Created(nitro.Map{
		"client_id": cl.ID, "client_name": cl.Name, "redirect_uris": cl.RedirectURIs,
		"client_id_issued_at": cl.CreatedAt.Unix(), "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

func authorizeRequest(get func(string) string) AuthorizeRequest {
	return AuthorizeRequest{
		ResponseType: get("response_type"), ClientID: get("client_id"), RedirectURI: get("redirect_uri"),
		Scope: get("scope"), State: get("state"), CodeChallenge: get("code_challenge"),
		CodeChallengeMethod: get("code_challenge_method"),
	}
}

func (s *Server) hAuthorize(c *nitro.Ctx) error {
	r := authorizeRequest(func(n string) string { return query(c, n) })
	cl, _, err := s.CheckAuthorize(c.Context(), r)
	noStore(c)
	if err != nil {
		if cl == nil || err == ErrInvalidRedirect {
			return err // never redirect to an unverified URI
		}
		return c.Redirect(ErrorRedirect(r.RedirectURI, r.State, err), fasthttp.StatusFound)
	}
	target := withQuery(s.appURL+s.cfg.ConsentPath, map[string]string{
		"response_type": "code", "client_id": r.ClientID, "redirect_uri": r.RedirectURI, "scope": r.Scope,
		"state": r.State, "code_challenge": r.CodeChallenge, "code_challenge_method": r.CodeChallengeMethod,
	})
	return c.Redirect(target, fasthttp.StatusFound)
}

func (s *Server) hConsent(c *nitro.Ctx) error {
	co, err := s.ConsentInfo(c.Context(), identity.PrincipalFrom(c), authorizeRequest(func(n string) string { return query(c, n) }))
	if err != nil {
		return err
	}
	noStore(c)
	return c.OK(co)
}

func (s *Server) hApprove(c *nitro.Ctx) error {
	in, err := bind[struct {
		ResponseType        string `json:"response_type"`
		ClientID            string `json:"client_id"`
		RedirectURI         string `json:"redirect_uri"`
		Scope               string `json:"scope"`
		State               string `json:"state"`
		CodeChallenge       string `json:"code_challenge"`
		CodeChallengeMethod string `json:"code_challenge_method"`
		TenantID            string `json:"tenant_id"`
		Approve             bool   `json:"approve"`
	}](c)
	if err != nil {
		return err
	}
	to, err := s.Approve(c.Context(), identity.PrincipalFrom(c), Approval{
		AuthorizeRequest: AuthorizeRequest{
			ResponseType: in.ResponseType, ClientID: in.ClientID, RedirectURI: in.RedirectURI, Scope: in.Scope,
			State: in.State, CodeChallenge: in.CodeChallenge, CodeChallengeMethod: in.CodeChallengeMethod,
		},
		TenantID: in.TenantID, Approve: in.Approve,
	})
	if err != nil {
		return err
	}
	noStore(c)
	return c.OK(nitro.Map{"redirect_to": to})
}

func (s *Server) hToken(c *nitro.Ctx) error {
	noStore(c)
	t, err := s.Token(c.Context(), TokenRequest{
		GrantType: form(c, "grant_type"), ClientID: form(c, "client_id"), Code: form(c, "code"),
		RedirectURI: form(c, "redirect_uri"), CodeVerifier: form(c, "code_verifier"),
		RefreshToken: form(c, "refresh_token"), DeviceCode: form(c, "device_code"),
	}, meta(c))
	if err != nil {
		return err
	}
	return c.OK(t)
}

func (s *Server) hRevoke(c *nitro.Ctx) error {
	noStore(c)
	if err := s.Revoke(c.Context(), form(c, "token"), form(c, "client_id")); err != nil {
		return err
	}
	return c.OK(nitro.Map{})
}

func (s *Server) hDeviceStart(c *nitro.Ctx) error {
	noStore(c)
	d, err := s.StartDevice(c.Context(), form(c, "client_id"), form(c, "scope"), form(c, "device_name"))
	if err != nil {
		return err
	}
	return c.OK(d)
}

func (s *Server) hDevice(c *nitro.Ctx) error {
	d, err := s.Device(c.Context(), identity.PrincipalFrom(c), query(c, "user_code"))
	if err != nil {
		return err
	}
	noStore(c)
	return c.OK(d)
}

func (s *Server) hAnswerDevice(c *nitro.Ctx) error {
	in, err := bind[struct {
		UserCode string `json:"user_code"`
		Approve  bool   `json:"approve"`
		TenantID string `json:"tenant_id"`
	}](c)
	if err != nil {
		return err
	}
	if err := s.AnswerDevice(c.Context(), identity.PrincipalFrom(c), in.UserCode, in.Approve, in.TenantID); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) hGrants(c *nitro.Ctx) error {
	list, err := s.Grants(c.Context(), identity.PrincipalFrom(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"grants": list})
}

func (s *Server) hRevokeGrant(c *nitro.Ctx) error {
	if err := s.RevokeGrant(c.Context(), identity.PrincipalFrom(c), strings.Clone(c.Param("id")), meta(c)); err != nil {
		return err
	}
	return c.NoContent()
}
