package identity

import (
	"strings"

	"github.com/valyala/fasthttp"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// oauthCookieName is the state cookie of an OAuth round trip.
func (c *Config) oauthCookieName() string {
	if c.Development {
		return "nitro_oauth"
	}
	return "__Host-nitro_oauth"
}

// formPostProvider is a provider whose callback is a cross-site POST
// (response_mode=form_post, as Sign in with Apple).
type formPostProvider interface{ FormPost() bool }

func (id *Identity) formPost(provider string) bool {
	fp, ok := id.oauth[provider].(formPostProvider)
	return ok && fp.FormPost()
}

// setOAuthCookie sets the state cookie: SameSite=Lax, or None for a
// form_post provider, whose callback is a cross-site POST that Lax cookies
// do not reach (Secure is required with None; the state, sealed and bound
// to the cookie, still stops login CSRF).
func (id *Identity) setOAuthCookie(c *nitro.Ctx, provider, value string, maxAge int) {
	same := fasthttp.CookieSameSiteLaxMode
	if id.formPost(provider) && !id.cfg.Development {
		same = fasthttp.CookieSameSiteNoneMode
	}
	c.SetCookieWithSameSite(id.cfg.oauthCookieName(), value, maxAge, "/", "", !id.cfg.Development, true, same)
}

// param and query copy request values: the server reuses their bytes.
func param(c *nitro.Ctx, name string) string { return strings.Clone(c.Param(name)) }
func query(c *nitro.Ctx, name string) string { return strings.Clone(c.Query(name)) }

func (id *Identity) hOAuthStart(c *nitro.Ctx) error {
	start, err := id.StartOAuth(c.Context(), param(c, "provider"), OAuthStartInput{
		Redirect:      query(c, "redirect"),
		Kind:          SessionKind(query(c, "mode")),
		Remember:      query(c, "remember") == "true",
		CodeChallenge: query(c, "code_challenge"),
	})
	if err != nil {
		return err
	}
	id.setOAuthCookie(c, param(c, "provider"), start.Cookie, int(oauthStateTTL.Seconds()))
	c.SetHeader("Cache-Control", "no-store")
	return c.Redirect(start.URL, fasthttp.StatusFound)
}

func (id *Identity) hOAuthCallback(c *nitro.Ctx) error {
	provider := param(c, "provider")
	value := query
	if c.Method() == fasthttp.MethodPost {
		// Only form_post providers answer with a POST.
		if !id.formPost(provider) {
			return ErrNotFound
		}
		value = func(c *nitro.Ctx, name string) string { return strings.Clone(c.FormValue(name)) }
	}
	res := id.FinishOAuth(c.Context(), provider, strings.Clone(c.Cookie(id.cfg.oauthCookieName())),
		value(c, "state"), value(c, "code"), value(c, "error"), meta(c))
	id.setOAuthCookie(c, provider, "", -1)
	if res.Credentials != nil {
		id.setCookie(c, res.Credentials.CookieValue, res.Credentials.CookieMaxAge)
	}
	c.SetHeader("Cache-Control", "no-store")
	c.SetHeader("Referrer-Policy", "no-referrer")
	return c.Redirect(res.Redirect, fasthttp.StatusSeeOther)
}

func (id *Identity) hOAuthExchange(c *nitro.Ctx) error {
	in, err := bind[struct {
		LoginCode    string `json:"login_code"`
		CodeVerifier string `json:"code_verifier"`
	}](c)
	if err != nil {
		return err
	}
	cr, err := id.ExchangeOAuthCode(c.Context(), in.LoginCode, in.CodeVerifier, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

func (id *Identity) hOAuthLink(c *nitro.Ctx) error {
	in, err := bind[struct {
		Redirect string `json:"redirect"`
	}](c)
	if err != nil {
		return err
	}
	start, err := id.StartOAuthLink(c.Context(), PrincipalFrom(c), param(c, "provider"), in.Redirect)
	if err != nil {
		return err
	}
	id.setOAuthCookie(c, param(c, "provider"), start.Cookie, int(oauthStateTTL.Seconds()))
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(nitro.Map{"url": start.URL})
}

func (id *Identity) hIdentities(c *nitro.Ctx) error {
	list, err := id.ExternalIdentities(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	if list == nil {
		list = []*ExternalIdentity{}
	}
	return c.OK(nitro.Map{"identities": list})
}

func (id *Identity) hUnlinkIdentity(c *nitro.Ctx) error {
	if err := id.UnlinkIdentity(c.Context(), PrincipalFrom(c), param(c, "id"), meta(c)); err != nil {
		return err
	}
	return c.NoContent()
}
