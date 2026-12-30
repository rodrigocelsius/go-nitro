package identity

import (
	"strings"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Mount registers the account API under prefix (e.g. "/auth") and, for
// EdDSA, the public keys at /.well-known/jwks.json.
//
//	POST   /register                 POST /verify-email      POST /verify-email/resend
//	POST   /login                    POST /refresh           POST /logout       POST /logout-all
//	GET    /me                       PATCH /me               DELETE /me
//	POST   /password/forgot          POST /password/reset    POST /password/change
//	POST   /email/change             POST /email/confirm     POST /confirm-password
//	GET    /sessions                 DELETE /sessions/:id    GET /me/activity    GET /me/export (sudo)
//	POST   /tenant                   POST /login/mfa
//	GET    /mfa                      POST /mfa/totp          POST /mfa/totp/confirm
//	DELETE /mfa/totp                 POST /mfa/recovery-codes
//	POST   /login/email              POST /login/email/verify   (Config.EmailLogin)
//	GET    /oauth/:provider          GET /oauth/:provider/callback   POST /oauth/exchange
//	POST   /oauth/:provider/link     GET /identities   DELETE /identities/:id   (WithOAuth)
//	POST   /login/passkey/begin      POST /login/passkey/finish                (WithPasskeys)
//	GET    /passkeys                 POST /passkeys/begin   POST /passkeys   DELETE /passkeys/:id
//	POST   /orgs   GET /orgs   GET|PATCH /orgs/:org   GET /orgs/:org/members      (WithOrganizations)
//	DELETE /orgs/:org/members/:account   POST|DELETE /orgs/:org/members/:account/roles[/:role]
//	GET|POST /orgs/:org/invitations   DELETE /orgs/:org/invitations/:id
//	GET|POST /orgs/:org/api-keys      DELETE /orgs/:org/api-keys/:id
//	POST   /invitations/info         POST /invitations/register   POST /invitations/accept
func (id *Identity) Mount(app *nitro.App, prefix string) {
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	g := app.Group(prefix)
	pub := id.limitIP()
	auth := id.sessionOnly()

	g.Post("/register", id.handle(id.hRegister), pub)
	g.Post("/verify-email", id.handle(id.hVerifyEmail), pub)
	g.Post("/verify-email/resend", id.handle(id.hResend), pub)
	g.Post("/login", id.handle(id.hLogin), pub)
	g.Post("/refresh", id.handle(id.hRefresh), pub)
	g.Post("/password/forgot", id.handle(id.hForgot), pub)
	g.Post("/password/reset", id.handle(id.hReset), pub)
	g.Post("/email/confirm", id.handle(id.hConfirmEmail), pub)
	g.Post("/login/mfa", id.handle(id.hLoginMFA), pub)
	if id.cfg.EmailLogin {
		g.Post("/login/email", id.handle(id.hLoginEmail), pub)
		g.Post("/login/email/verify", id.handle(id.hLoginEmailVerify), pub)
	}
	// Also without OAuth providers: single sign-on (identity/sso) ends in it.
	g.Post("/oauth/exchange", id.handle(id.hOAuthExchange), pub)
	if len(id.oauth) > 0 {
		g.Get("/oauth/:provider", id.handle(id.hOAuthStart), pub)
		g.Get("/oauth/:provider/callback", id.handle(id.hOAuthCallback), pub)
		g.Post("/oauth/:provider/callback", id.handle(id.hOAuthCallback), pub) // form_post (Apple)
		g.Post("/oauth/:provider/link", id.handle(id.hOAuthLink), auth)
		g.Get("/identities", id.handle(id.hIdentities), auth)
		g.Delete("/identities/:id", id.handle(id.hUnlinkIdentity), auth)
	}
	if id.webauthn != nil {
		g.Post("/login/passkey/begin", id.handle(id.hPasskeyLoginBegin), pub)
		g.Post("/login/passkey/finish", id.handle(id.hPasskeyLoginFinish), pub)
		g.Get("/passkeys", id.handle(id.hPasskeys), auth)
		g.Post("/passkeys/begin", id.handle(id.hPasskeyBegin), auth)
		g.Post("/passkeys", id.handle(id.hPasskeyFinish), auth)
		g.Delete("/passkeys/:id", id.handle(id.hDeletePasskey), auth)
	}
	if id.orgs != nil {
		id.mountOrgs(g, pub, auth)
	}

	g.Post("/logout", id.handle(id.hLogout), auth)
	g.Post("/logout-all", id.handle(id.hLogoutAll), auth)
	g.Get("/me", id.handle(id.hMe), auth)
	g.Patch("/me", id.handle(id.hUpdateMe), auth)
	g.Delete("/me", id.handle(id.hDeleteMe), auth)
	g.Post("/password/change", id.handle(id.hChangePassword), auth)
	g.Post("/email/change", id.handle(id.hChangeEmail), auth)
	g.Post("/confirm-password", id.handle(id.hConfirmPassword), auth)
	g.Get("/me/activity", id.handle(id.hActivity), auth)
	g.Get("/me/export", id.handle(id.hExport), auth)
	g.Post("/tenant", id.handle(id.hSwitchTenant), auth)
	g.Get("/mfa", id.handle(id.hMFA), auth)
	g.Post("/mfa/totp", id.handle(id.hStartTOTP), auth)
	g.Post("/mfa/totp/confirm", id.handle(id.hConfirmTOTP), auth)
	g.Delete("/mfa/totp", id.handle(id.hDisableTOTP), auth)
	g.Post("/mfa/recovery-codes", id.handle(id.hRecoveryCodes), auth)
	g.Get("/sessions", id.handle(id.hSessions), auth)
	g.Delete("/sessions/:id", id.handle(id.hRevokeSession), auth)

	if id.cfg.SigningAlg == AlgEdDSA {
		app.Get("/.well-known/jwks.json", id.hJWKS)
	}
}

// handle adds Retry-After to throttled errors.
func (id *Identity) handle(h nitro.Handler) nitro.Handler {
	return func(c *nitro.Ctx) error { return withRetryAfter(c, h(c)) }
}

// bind decodes the JSON body; an empty body leaves v zero.
func bind[T any](c *nitro.Ctx) (T, error) {
	var v T
	if len(c.Body()) == 0 {
		return v, nil
	}
	v, err := nitro.Parse[T](c)
	if err != nil {
		return v, invalidInput("malformed request body")
	}
	return v, nil
}

// AccountView is the public JSON form of an account.
type AccountView struct {
	ID            string     `json:"id"`
	Email         string     `json:"email"`
	Name          string     `json:"name"`
	EmailVerified bool       `json:"email_verified"`
	Status        string     `json:"status"`
	TenantID      string     `json:"tenant_id,omitempty"`
	Roles         []string   `json:"roles,omitempty"`
	MFA           bool       `json:"mfa"`
	LastSignInAt  *time.Time `json:"last_sign_in_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

func accountView(a *Account, roles []string) AccountView {
	return AccountView{
		ID: a.ID, Email: a.Email, Name: a.Name, EmailVerified: a.EmailVerified(),
		Status: string(a.Status), TenantID: a.TenantID, Roles: roles, MFA: a.MFAEnabled(),
		LastSignInAt: a.LastSignInAt, CreatedAt: a.CreatedAt,
	}
}

// SessionView is the public JSON form of a session.
type SessionView struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Current    bool      `json:"current"`
	AMR        []string  `json:"amr,omitempty"`
	TenantID   string    `json:"tenant_id,omitempty"`
	IP         string    `json:"ip,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
	Remember   bool      `json:"remember"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	SudoUntil  time.Time `json:"sudo_until,omitzero"`
}

func sessionView(s *Session, currentID string) SessionView {
	exp := s.IdleExpiresAt
	if s.AbsExpiresAt.Before(exp) {
		exp = s.AbsExpiresAt
	}
	v := SessionView{
		ID: s.ID, Kind: string(s.Kind), Current: s.ID == currentID, AMR: s.AMR, TenantID: s.TenantID,
		IP: s.IP, UserAgent: s.UserAgent, Remember: s.Remember,
		CreatedAt: s.CreatedAt, LastUsedAt: s.LastUsedAt, ExpiresAt: exp,
	}
	if s.ID == currentID {
		v.SudoUntil = s.SudoUntil
	}
	return v
}

// respondCredentials sets the cookie (cookie sessions) and answers with the
// account, the session and, for token sessions, the tokens.
func (id *Identity) respondCredentials(c *nitro.Ctx, cr *Credentials) error {
	out := nitro.Map{
		"account": accountView(cr.Account, nil),
		"session": sessionView(cr.Session, cr.Session.ID),
	}
	if cr.Kind == KindCookie {
		id.setCookie(c, cr.CookieValue, cr.CookieMaxAge)
	} else {
		out["access_token"] = cr.AccessToken
		out["refresh_token"] = cr.RefreshToken
		out["token_type"] = "Bearer"
		out["expires_in"] = cr.ExpiresIn
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(out)
}

var accepted = nitro.Map{"status": "accepted"}

func (id *Identity) hRegister(c *nitro.Ctx) error {
	in, err := bind[struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}](c)
	if err != nil {
		return err
	}
	if err := id.Register(c.Context(), RegisterInput{Email: in.Email, Password: in.Password, Name: in.Name}, meta(c)); err != nil {
		return err
	}
	return c.Accepted(accepted)
}

type tokenBody struct {
	Token string `json:"token"`
}

func (id *Identity) hVerifyEmail(c *nitro.Ctx) error {
	in, err := bind[tokenBody](c)
	if err != nil {
		return err
	}
	if err := id.VerifyEmail(c.Context(), in.Token); err != nil {
		return err
	}
	return c.OK(nitro.Map{"status": "verified"})
}

type emailBody struct {
	Email string `json:"email"`
}

func (id *Identity) hResend(c *nitro.Ctx) error {
	in, err := bind[emailBody](c)
	if err != nil {
		return err
	}
	if err := id.ResendVerification(c.Context(), in.Email); err != nil {
		return err
	}
	return c.Accepted(accepted)
}

func (id *Identity) hLogin(c *nitro.Ctx) error {
	in, err := bind[struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Remember bool   `json:"remember"`
		Mode     string `json:"mode"`
	}](c)
	if err != nil {
		return err
	}
	kind, err := id.loginKind(c, in.Mode)
	if err != nil {
		return err
	}
	cr, err := id.Login(c.Context(), LoginInput{Email: in.Email, Password: in.Password, Remember: in.Remember, Kind: kind}, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

func (id *Identity) hLoginEmail(c *nitro.Ctx) error {
	in, err := bind[struct {
		Email string `json:"email"`
	}](c)
	if err != nil {
		return err
	}
	if err := id.RequestEmailLogin(c.Context(), in.Email); err != nil {
		return err
	}
	return c.Accepted(accepted)
}

func (id *Identity) hLoginEmailVerify(c *nitro.Ctx) error {
	in, err := bind[struct {
		Token    string `json:"token"`
		Email    string `json:"email"`
		Code     string `json:"code"`
		Remember bool   `json:"remember"`
		Mode     string `json:"mode"`
	}](c)
	if err != nil {
		return err
	}
	kind, err := id.loginKind(c, in.Mode)
	if err != nil {
		return err
	}
	cr, err := id.LoginEmail(c.Context(), EmailLoginInput{Token: in.Token, Email: in.Email, Code: in.Code, Remember: in.Remember, Kind: kind}, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

// loginKind picks the session kind of a sign-in and applies the login-CSRF
// rule to cookie sign-ins.
func (id *Identity) loginKind(c *nitro.Ctx, mode string) (SessionKind, error) {
	kind := SessionKind(mode)
	if kind == "" {
		// Browsers send Sec-Fetch-Site on every fetch: they get the cookie.
		kind = KindToken
		if c.Header("Sec-Fetch-Site") != "" {
			kind = KindCookie
		}
	}
	if kind != KindCookie && kind != KindToken {
		return "", invalidInput(`mode must be "cookie" or "token"`)
	}
	if kind == KindCookie && !id.sameOrigin(c) {
		return "", ErrCrossOrigin
	}
	return kind, nil
}

func (id *Identity) hRefresh(c *nitro.Ctx) error {
	in, err := bind[struct {
		RefreshToken string `json:"refresh_token"`
	}](c)
	if err != nil {
		return err
	}
	cr, err := id.Refresh(c.Context(), in.RefreshToken, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

func (id *Identity) hLogout(c *nitro.Ctx) error {
	p := PrincipalFrom(c)
	if err := id.Logout(c.Context(), p, meta(c)); err != nil {
		return err
	}
	if p.Kind == KindCookie {
		id.clearCookie(c)
	}
	return c.NoContent()
}

func (id *Identity) hLogoutAll(c *nitro.Ctx) error {
	in, err := bind[struct {
		KeepCurrent bool `json:"keep_current"`
	}](c)
	if err != nil {
		return err
	}
	p := PrincipalFrom(c)
	n, err := id.LogoutAll(c.Context(), p, in.KeepCurrent, meta(c))
	if err != nil {
		return err
	}
	if !in.KeepCurrent && p.Kind == KindCookie {
		id.clearCookie(c)
	}
	return c.OK(nitro.Map{"revoked": n})
}

func (id *Identity) hMe(c *nitro.Ctx) error {
	p := PrincipalFrom(c)
	a, roles, err := id.Me(c.Context(), p)
	if err != nil {
		return err
	}
	s, err := id.currentSession(c.Context(), p)
	if err != nil {
		return err
	}
	out := nitro.Map{"account": accountView(a, roles), "session": sessionView(s, s.ID), "tenant_id": p.TenantID}
	if id.az != nil {
		out["permissions"] = id.az.Subject(a.ID, a.Email, p.TenantID, roles, p.AMR).Permissions()
	}
	return c.OK(out)
}

func (id *Identity) hLoginMFA(c *nitro.Ctx) error {
	in, err := bind[struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}](c)
	if err != nil {
		return err
	}
	// A cookie sign-in finishes here: same login-CSRF rule as /login.
	if ch, err := id.readChallenge(in.Challenge); err == nil && ch.Kind == KindCookie && !id.sameOrigin(c) {
		return ErrCrossOrigin
	}
	cr, err := id.LoginMFA(c.Context(), in.Challenge, in.Code, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

func (id *Identity) hMFA(c *nitro.Ctx) error {
	st, err := id.MFA(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	return c.OK(st)
}

func (id *Identity) hStartTOTP(c *nitro.Ctx) error {
	setup, err := id.StartTOTP(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(setup)
}

type mfaCodeInput struct {
	Code       string `json:"code"`
	SetupToken string `json:"setup_token"`
}

func (id *Identity) hConfirmTOTP(c *nitro.Ctx) error {
	in, err := bind[mfaCodeInput](c)
	if err != nil {
		return err
	}
	codes, err := id.ConfirmTOTP(c.Context(), PrincipalFrom(c), in.SetupToken, in.Code, meta(c))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(nitro.Map{"recovery_codes": codes})
}

func (id *Identity) hDisableTOTP(c *nitro.Ctx) error {
	in, err := bind[mfaCodeInput](c)
	if err != nil {
		return err
	}
	if err := id.DisableTOTP(c.Context(), PrincipalFrom(c), in.Code, meta(c)); err != nil {
		return err
	}
	return c.OK(nitro.Map{"totp": false})
}

func (id *Identity) hRecoveryCodes(c *nitro.Ctx) error {
	in, err := bind[mfaCodeInput](c)
	if err != nil {
		return err
	}
	codes, err := id.RegenerateRecoveryCodes(c.Context(), PrincipalFrom(c), in.Code, meta(c))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(nitro.Map{"recovery_codes": codes})
}

func (id *Identity) hSwitchTenant(c *nitro.Ctx) error {
	in, err := bind[struct {
		TenantID string `json:"tenant_id"`
	}](c)
	if err != nil {
		return err
	}
	cr, err := id.SwitchTenant(c.Context(), PrincipalFrom(c), in.TenantID, meta(c))
	if err != nil {
		return err
	}
	out := nitro.Map{"tenant_id": cr.Session.TenantID, "session": sessionView(cr.Session, cr.Session.ID)}
	if cr.AccessToken != "" {
		out["access_token"] = cr.AccessToken
		out["token_type"] = "Bearer"
		out["expires_in"] = cr.ExpiresIn
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(out)
}

func (id *Identity) hUpdateMe(c *nitro.Ctx) error {
	in, err := bind[struct {
		Name *string `json:"name"`
	}](c)
	if err != nil {
		return err
	}
	p := PrincipalFrom(c)
	if in.Name == nil {
		a, roles, err := id.Me(c.Context(), p)
		if err != nil {
			return err
		}
		return c.OK(nitro.Map{"account": accountView(a, roles)})
	}
	a, err := id.UpdateMe(c.Context(), p, *in.Name)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"account": accountView(a, p.Roles)})
}

func (id *Identity) hDeleteMe(c *nitro.Ctx) error {
	in, err := bind[emailBody](c)
	if err != nil {
		return err
	}
	p := PrincipalFrom(c)
	if err := id.DeleteAccount(c.Context(), p, in.Email, meta(c)); err != nil {
		return err
	}
	if p.Kind == KindCookie {
		id.clearCookie(c)
	}
	return c.NoContent()
}

func (id *Identity) hForgot(c *nitro.Ctx) error {
	in, err := bind[emailBody](c)
	if err != nil {
		return err
	}
	if err := id.ForgotPassword(c.Context(), in.Email); err != nil {
		return err
	}
	return c.Accepted(accepted)
}

func (id *Identity) hReset(c *nitro.Ctx) error {
	in, err := bind[struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}](c)
	if err != nil {
		return err
	}
	if err := id.ResetPassword(c.Context(), in.Token, in.Password, meta(c)); err != nil {
		return err
	}
	return c.OK(nitro.Map{"status": "password_reset"})
}

func (id *Identity) hChangePassword(c *nitro.Ctx) error {
	in, err := bind[struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}](c)
	if err != nil {
		return err
	}
	cr, err := id.ChangePassword(c.Context(), PrincipalFrom(c), in.CurrentPassword, in.NewPassword, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

func (id *Identity) hChangeEmail(c *nitro.Ctx) error {
	in, err := bind[emailBody](c)
	if err != nil {
		return err
	}
	if err := id.ChangeEmail(c.Context(), PrincipalFrom(c), in.Email, meta(c)); err != nil {
		return err
	}
	return c.Accepted(accepted)
}

func (id *Identity) hConfirmEmail(c *nitro.Ctx) error {
	in, err := bind[tokenBody](c)
	if err != nil {
		return err
	}
	if err := id.ConfirmEmailChange(c.Context(), in.Token); err != nil {
		return err
	}
	return c.OK(nitro.Map{"status": "email_changed"})
}

func (id *Identity) hConfirmPassword(c *nitro.Ctx) error {
	in, err := bind[struct {
		Password string `json:"password"`
	}](c)
	if err != nil {
		return err
	}
	until, err := id.ConfirmPassword(c.Context(), PrincipalFrom(c), in.Password, meta(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"sudo_until": until})
}

func (id *Identity) hSessions(c *nitro.Ctx) error {
	p := PrincipalFrom(c)
	list, err := id.Sessions(c.Context(), p)
	if err != nil {
		return err
	}
	out := make([]SessionView, 0, len(list))
	for _, s := range list {
		out = append(out, sessionView(s, p.SessionID))
	}
	return c.OK(nitro.Map{"sessions": out})
}

func (id *Identity) hRevokeSession(c *nitro.Ctx) error {
	p := PrincipalFrom(c)
	sid := strings.Clone(c.Param("id")) // recorded in the audit event
	if err := id.RevokeSession(c.Context(), p, sid, meta(c)); err != nil {
		return err
	}
	if sid == p.SessionID && p.Kind == KindCookie {
		id.clearCookie(c)
	}
	return c.NoContent()
}

// EventView is the public JSON form of an audit event.
type EventView struct {
	Type      string    `json:"type"`
	At        time.Time `json:"at"`
	SessionID string    `json:"session_id,omitempty"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	TenantID  string    `json:"tenant_id,omitempty"`
}

func (id *Identity) hActivity(c *nitro.Ctx) error {
	ev, err := id.Activity(c.Context(), PrincipalFrom(c), c.Int("limit", 50))
	if err != nil {
		return err
	}
	out := make([]EventView, 0, len(ev))
	for _, e := range ev {
		out = append(out, EventView{Type: string(e.Type), At: e.At, SessionID: e.SessionID, IP: e.IP, UserAgent: e.UserAgent, Reason: e.Reason, TenantID: e.TenantID})
	}
	return c.OK(nitro.Map{"events": out})
}

func (id *Identity) hJWKS(c *nitro.Ctx) error {
	b, err := id.JWKS()
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "public, max-age=300")
	return c.Bytes(200, b, "application/json")
}
