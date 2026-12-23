package identity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// PurposeOAuthLogin is the one-time code a token-mode OAuth sign-in hands to
// the client (POST {prefix}/oauth/exchange).
const PurposeOAuthLogin TokenPurpose = "oauth_login"

const (
	oauthStateTTL = 10 * time.Minute
	oauthCodeTTL  = 2 * time.Minute
	oauthTimeout  = 15 * time.Second
)

// ErrLastSignInMethod refuses to unlink the only way left to sign in.
var ErrLastSignInMethod = newError(http.StatusConflict, "LAST_SIGN_IN_METHOD", "set a password before removing the last linked sign-in")

// WithOAuth adds sign-in providers: nitro.GoogleOAuth, nitro.GitHubOAuth or
// nitro.NewOAuthProvider (any OAuth2/OIDC provider with a user-info
// endpoint). Name() is the {provider} path segment; the provider's
// RedirectURL must be {API}{prefix}/oauth/{name}/callback. Providers built
// by those helpers use PKCE (S256).
func WithOAuth(providers ...nitro.OAuthProvider) Option {
	return func(i *Identity) {
		if i.oauth == nil {
			i.oauth = map[string]nitro.OAuthProvider{}
		}
		for _, p := range providers {
			i.oauth[p.Name()] = p
		}
	}
}

type pkceProvider interface {
	AuthURLPKCE(state, verifier string) string
	CallbackPKCE(ctx context.Context, code, verifier string) (*domain.User, error)
}

// OAuthStartInput starts an OAuth sign-in or link.
type OAuthStartInput struct {
	// Redirect is where the browser lands at the end: a path of AppURL or
	// a URL of AppURL's origin or TrustedOrigins. Default AppURL + "/".
	Redirect string
	// Kind is KindCookie (default: the callback sets the session cookie) or
	// KindToken (the callback hands a one-time login code to Redirect).
	Kind     SessionKind
	Remember bool
	// CodeChallenge is required with KindToken: base64url(SHA-256(verifier))
	// of a verifier the client keeps for POST {prefix}/oauth/exchange.
	CodeChallenge string
}

// OAuthStart is where to send the browser and the state cookie to set.
type OAuthStart struct {
	URL    string
	Cookie string
}

type oauthState struct {
	Provider  string      `json:"p"`
	State     string      `json:"s"`
	Verifier  string      `json:"v"`
	Redirect  string      `json:"r"`
	Kind      SessionKind `json:"k"`
	Remember  bool        `json:"rem,omitempty"`
	Challenge string      `json:"c,omitempty"`
	Link      string      `json:"l,omitempty"`
	Expires   int64       `json:"exp"`
}

// StartOAuth begins a sign-in at provider. The returned cookie (HttpOnly,
// ten minutes) binds the callback to this browser: state and the PKCE
// verifier travel sealed in it.
func (id *Identity) StartOAuth(ctx context.Context, provider string, in OAuthStartInput) (*OAuthStart, error) {
	return id.startOAuth(ctx, provider, in, "")
}

// StartOAuthLink begins linking a provider to the caller's account (sudo).
func (id *Identity) StartOAuthLink(ctx context.Context, p *Principal, provider, redirect string) (*OAuthStart, error) {
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	return id.startOAuth(ctx, provider, OAuthStartInput{Redirect: redirect}, p.AccountID)
}

func (id *Identity) startOAuth(_ context.Context, provider string, in OAuthStartInput, link string) (*OAuthStart, error) {
	prov, ok := id.oauth[provider]
	if !ok {
		return nil, ErrNotFound
	}
	st, cookie, err := id.newOAuthState(provider, in, link)
	if err != nil {
		return nil, err
	}
	u := prov.AuthURL(st.State)
	if pk, ok := prov.(pkceProvider); ok {
		u = pk.AuthURLPKCE(st.State, st.Verifier)
	}
	return &OAuthStart{URL: u, Cookie: cookie}, nil
}

// newOAuthState checks where the round trip ends and seals its state.
func (id *Identity) newOAuthState(provider string, in OAuthStartInput, link string) (*oauthState, string, error) {
	if in.Kind != KindToken {
		in.Kind = KindCookie
	}
	redirect, err := id.safeRedirect(in.Redirect)
	if err != nil && in.Kind == KindToken && link == "" && id.nativeRedirect(in.Redirect) {
		redirect, err = in.Redirect, nil
	}
	if err != nil {
		return nil, "", err
	}
	if in.Kind == KindToken && link == "" && !validTokenShape(in.CodeChallenge) {
		return nil, "", invalidInput("code_challenge (base64url SHA-256 of a verifier) is required in token mode")
	}
	st := &oauthState{
		Provider: provider, State: randomToken(), Verifier: randomToken(), Redirect: redirect,
		Kind: in.Kind, Remember: in.Remember, Challenge: in.CodeChallenge, Link: link,
		Expires: id.now().Add(oauthStateTTL).Unix(),
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return nil, "", internal(err)
	}
	cookie, err := id.seal("oauth-state", provider, raw)
	if err != nil {
		return nil, "", internal(err)
	}
	return st, cookie, nil
}

// OAuthResult says where the callback sends the browser and, for a cookie
// sign-in, the session to set.
type OAuthResult struct {
	Redirect    string
	Credentials *Credentials
}

// FinishOAuth handles the provider's callback. It always returns a result
// to redirect to; failures carry ?error= (oauth_state, oauth_denied,
// oauth_failed, email_not_verified, account_disabled, identity_in_use,
// signup_disabled). A provider subject seen before signs in its account;
// otherwise a provider-verified e-mail links the account with that address
// or creates one (unless Config.OAuthDisableSignUp). Accounts with MFA get
// #mfa_challenge=… for POST {prefix}/login/mfa.
func (id *Identity) FinishOAuth(ctx context.Context, provider, cookie, state, code, providerError string, m Meta) *OAuthResult {
	ctx, sp := span(ctx, "oauth_callback")
	defer sp.End()
	st, err := id.readOAuthState(provider, cookie)
	if err != nil || subtle.ConstantTimeCompare([]byte(st.State), []byte(state)) != 1 {
		return &OAuthResult{Redirect: withQuery(strings.TrimRight(id.cfg.AppURL, "/")+id.cfg.Links.OAuthError, "error", "oauth_state")}
	}
	fail := func(reason string) *OAuthResult {
		id.emit(ctx, Event{Type: EventLoginFailed, IP: m.IP, UserAgent: m.UserAgent, Reason: "oauth_" + provider + ":" + reason})
		return &OAuthResult{Redirect: withQuery(st.Redirect, "error", reason)}
	}
	if providerError != "" || code == "" {
		return fail("oauth_denied")
	}
	user, err := id.oauthUser(ctx, provider, code, st.Verifier)
	if err != nil {
		id.log.Warn("identity: oauth callback", "provider", provider, "err", err)
		return fail("oauth_failed")
	}
	if st.Link != "" {
		return id.finishOAuthLink(ctx, st, user, m, fail)
	}
	return id.completeSignIn(ctx, st, provider, user, false, AMROAuth, nil, m, fail)
}

// completeSignIn signs in the account of a person a provider vouched for
// (linking or creating it), after join.
func (id *Identity) completeSignIn(ctx context.Context, st *oauthState, provider string, user *domain.User, signUp bool, amr string,
	join func(ctx context.Context, a *Account) error, m Meta, fail func(string) *OAuthResult) *OAuthResult {
	reason := func(err error, def string) string {
		var e *Error
		if errors.As(err, &e) {
			if e.Code == "oauth" {
				return e.Message
			}
			return strings.ToLower(e.Code)
		}
		return def
	}
	a, err := id.oauthAccount(ctx, provider, user, signUp, m)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			id.log.Error("identity: federated account", "provider", provider, "err", err)
		}
		return fail(reason(err, "oauth_failed"))
	}
	if !a.Active() {
		return fail("account_disabled")
	}
	if join != nil {
		if err := join(ctx, a); err != nil {
			id.log.Warn("identity: federated join", "provider", provider, "err", err)
			return fail(reason(err, "oauth_failed"))
		}
	}
	if err := id.checkSignIn(ctx, a, []string{amr}); err != nil {
		return fail(reason(err, "oauth_failed"))
	}
	if a.MFAEnabled() {
		var ch *MFAChallenge
		if errors.As(id.challenge(a, st.Kind, st.Remember, amr), &ch) {
			return &OAuthResult{Redirect: withFragment(st.Redirect, "mfa_challenge", ch.Challenge)}
		}
		return fail("oauth_failed")
	}
	if st.Kind == KindToken {
		payload, _ := json.Marshal(oauthCode{Challenge: st.Challenge, Remember: st.Remember, AMR: amr})
		secret, err := id.issueToken(ctx, a, PurposeOAuthLogin, oauthCodeTTL, string(payload))
		if err != nil {
			return fail("oauth_failed")
		}
		return &OAuthResult{Redirect: withFragment(st.Redirect, "login_code", secret)}
	}
	cr, err := id.finishLogin(ctx, a, KindCookie, st.Remember, []string{amr}, "", m)
	if err != nil {
		return fail(reason(err, "oauth_failed"))
	}
	return &OAuthResult{Redirect: st.Redirect, Credentials: cr}
}

type oauthCode struct {
	Challenge string `json:"c"`
	Remember  bool   `json:"r,omitempty"`
	AMR       string `json:"a,omitempty"`
}

// ExchangeOAuthCode trades a token-mode login code and the verifier of its
// code_challenge for credentials (amr "fed").
func (id *Identity) ExchangeOAuthCode(ctx context.Context, loginCode, verifier string, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "oauth_exchange")
	defer sp.End()
	t, err := id.consume(ctx, PurposeOAuthLogin, loginCode)
	if err != nil {
		return nil, err
	}
	var oc oauthCode
	if json.Unmarshal([]byte(t.Payload), &oc) != nil || oc.Challenge == "" {
		return nil, ErrTokenInvalid
	}
	sum := sha256.Sum256([]byte(verifier))
	if subtle.ConstantTimeCompare([]byte(b64.EncodeToString(sum[:])), []byte(oc.Challenge)) != 1 {
		return nil, ErrTokenInvalid
	}
	a, err := id.store.AccountByID(ctx, t.AccountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, internal(err)
	}
	if !a.Active() || a.MFAEnabled() {
		return nil, ErrTokenInvalid
	}
	amr := AMROAuth
	if oc.AMR == AMRSSO {
		amr = AMRSSO
	}
	return id.finishLogin(ctx, a, KindToken, oc.Remember, []string{amr}, "", m)
}

func (id *Identity) readOAuthState(provider, cookie string) (*oauthState, error) {
	if cookie == "" || len(cookie) > 4096 {
		return nil, ErrTokenInvalid
	}
	raw, err := id.open("oauth-state", provider, cookie)
	if err != nil {
		return nil, ErrTokenInvalid
	}
	var st oauthState
	if json.Unmarshal(raw, &st) != nil || st.Provider != provider || id.now().Unix() > st.Expires {
		return nil, ErrTokenInvalid
	}
	return &st, nil
}

func (id *Identity) oauthUser(ctx context.Context, provider, code, verifier string) (*domain.User, error) {
	ctx, cancel := context.WithTimeout(ctx, oauthTimeout)
	defer cancel()
	prov := id.oauth[provider]
	var u *domain.User
	var err error
	if pk, ok := prov.(pkceProvider); ok {
		u, err = pk.CallbackPKCE(ctx, code, verifier)
	} else {
		u, err = prov.Callback(ctx, code)
	}
	if err != nil {
		return nil, err
	}
	if u == nil || u.ID == "" || len(u.ID) > 255 {
		return nil, errors.New("provider returned no subject")
	}
	return u, nil
}

func oauthErr(reason string) error {
	return &Error{Status: http.StatusBadRequest, Code: "oauth", Message: reason}
}

// oauthAccount finds or creates the account of a provider user.
func (id *Identity) oauthAccount(ctx context.Context, provider string, u *domain.User, signUp bool, m Meta) (*Account, error) {
	x, err := id.store.ExternalIdentityBySubject(ctx, provider, u.ID)
	if err == nil {
		a, err := id.store.AccountByID(ctx, x.AccountID)
		if err != nil {
			return nil, err
		}
		return a, nil
	}
	if !errors.Is(err, ErrRecordNotFound) {
		return nil, err
	}
	email := NormalizeEmail(u.Email)
	if email == "" || !u.EmailVerified {
		return nil, oauthErr("email_not_verified")
	}
	var a *Account
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		existing, err := id.store.AccountByEmail(ctx, email)
		switch {
		case err == nil:
			a = existing
			if !a.Active() {
				return oauthErr("account_disabled")
			}
			if a.EmailVerifiedAt == nil {
				// The provider proved the address; a password typed by
				// whoever registered it unverified is not trusted.
				now := id.now()
				a.EmailVerifiedAt, a.PasswordHash, a.SessionsSince, a.UpdatedAt = &now, "", now, now
				if err := id.store.UpdateAccount(ctx, a); err != nil {
					return err
				}
				id.emit(ctx, Event{Type: EventEmailVerified, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
			}
		case errors.Is(err, ErrRecordNotFound):
			if id.cfg.OAuthDisableSignUp && !signUp {
				return oauthErr("signup_disabled")
			}
			name, _ := normalizeName(u.Name)
			now := id.now()
			a = &Account{ID: newID(), Email: email, Name: name, Status: StatusActive, EmailVerifiedAt: &now, CreatedAt: now, UpdatedAt: now}
			if err := id.store.CreateAccount(ctx, a); err != nil {
				return err
			}
			if id.hooks.OnRegister != nil {
				if err := id.hooks.OnRegister(ctx, a.clone()); err != nil {
					return err
				}
			}
			id.emit(ctx, Event{Type: EventRegistered, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: "oauth_" + provider})
		default:
			return err
		}
		return id.linkIdentity(ctx, a, provider, u, m)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (id *Identity) finishOAuthLink(ctx context.Context, st *oauthState, u *domain.User, m Meta, fail func(string) *OAuthResult) *OAuthResult {
	a, err := id.store.AccountByID(ctx, st.Link)
	if err != nil || !a.Active() {
		return fail("account_disabled")
	}
	x, err := id.store.ExternalIdentityBySubject(ctx, st.Provider, u.ID)
	switch {
	case err == nil && x.AccountID == a.ID:
		return &OAuthResult{Redirect: withQuery(st.Redirect, "linked", st.Provider)}
	case err == nil:
		return fail("identity_in_use")
	case !errors.Is(err, ErrRecordNotFound):
		return fail("oauth_failed")
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error { return id.linkIdentity(ctx, a, st.Provider, u, m) })
	if errors.Is(err, ErrDuplicateIdentity) {
		return fail("identity_in_use")
	}
	if err != nil {
		return fail("oauth_failed")
	}
	return &OAuthResult{Redirect: withQuery(st.Redirect, "linked", st.Provider)}
}

// linkIdentity stores the link and tells the owner by e-mail.
func (id *Identity) linkIdentity(ctx context.Context, a *Account, provider string, u *domain.User, m Meta) error {
	if err := id.store.CreateExternalIdentity(ctx, &ExternalIdentity{
		ID: newID(), AccountID: a.ID, Provider: provider, Subject: u.ID, Email: NormalizeEmail(u.Email), CreatedAt: id.now(),
	}); err != nil {
		return err
	}
	id.emit(ctx, Event{Type: EventIdentityLinked, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: provider})
	id.deliverMail(ctx, MailIdentityLinked, mailData{App: id.appName(), Name: a.Name, Email: a.Email, Provider: provider})
	return nil
}

// ExternalIdentities lists the providers linked to the caller's account.
func (id *Identity) ExternalIdentities(ctx context.Context, p *Principal) ([]*ExternalIdentity, error) {
	if p == nil {
		return nil, ErrUnauthenticated
	}
	list, err := id.store.ExternalIdentitiesOf(ctx, p.AccountID)
	if err != nil {
		return nil, internal(err)
	}
	return list, nil
}

// UnlinkIdentity removes a linked provider (sudo). The last way to sign in
// stays: an account without a password keeps its last link or passkey
// unless e-mail sign-in is on.
func (id *Identity) UnlinkIdentity(ctx context.Context, p *Principal, identityID string, m Meta) error {
	if _, err := id.requireSudo(ctx, p); err != nil {
		return err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return err
	}
	return internal(id.store.InTx(ctx, func(ctx context.Context) error {
		list, err := id.store.ExternalIdentitiesOf(ctx, a.ID)
		if err != nil {
			return err
		}
		var target *ExternalIdentity
		for _, x := range list {
			if x.ID == identityID {
				target = x
			}
		}
		if target == nil {
			return ErrNotFound
		}
		if last, err := id.lastSignInMethod(ctx, a, 1, 0); err != nil {
			return err
		} else if last {
			return ErrLastSignInMethod
		}
		if err := id.store.DeleteExternalIdentity(ctx, a.ID, identityID); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventIdentityUnlinked, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: target.Provider})
		return nil
	}))
}

// safeRedirect resolves the final landing URL: a path of AppURL, or an
// absolute URL whose origin is AppURL's or in TrustedOrigins.
func (id *Identity) safeRedirect(raw string) (string, error) {
	base := strings.TrimRight(id.cfg.AppURL, "/")
	if raw == "" {
		return base + "/", nil
	}
	bad := invalidInput("redirect must be a path of the app or a trusted origin")
	if len(raw) > 2048 || strings.ContainsAny(raw, "\\\r\n\t") {
		return "", bad
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "" || u.Host != "" {
			return "", bad
		}
		return base + raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", bad
	}
	origin := u.Scheme + "://" + u.Host
	if app, err := url.Parse(base); err == nil && strings.EqualFold(origin, app.Scheme+"://"+app.Host) || id.trustedOrigin(origin) {
		return raw, nil
	}
	return "", bad
}

// loopbacks are the native-app loopback redirects (RFC 8252 §7.3).
var loopbacks = map[string]bool{"http://127.0.0.1": true, "http://[::1]": true}

// validNativeRedirect accepts a NativeRedirects entry: a loopback, or a
// private-use scheme with a dot (reverse DNS, RFC 8252 §7.1) that is no
// web or script scheme, and an optional path prefix.
func validNativeRedirect(r string) bool {
	if loopbacks[r] {
		return true
	}
	u, err := url.Parse(r)
	if err != nil || len(r) > 200 || !strings.Contains(u.Scheme, ".") || u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "javascript", "data", "file", "vbscript", "blob":
		return false
	}
	return true
}

// nativeRedirect reports whether raw lands on a NativeRedirects entry: the
// loopback with a port, or the entry's scheme and path prefix.
func (id *Identity) nativeRedirect(raw string) bool {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\\\r\n\t ") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" {
		return false
	}
	for _, r := range id.cfg.NativeRedirects {
		if loopbacks[r] {
			host := "127.0.0.1"
			if r == "http://[::1]" {
				host = "::1"
			}
			if u.Scheme == "http" && u.Hostname() == host && u.Port() != "" {
				return true
			}
			continue
		}
		e, err := url.Parse(r)
		if err != nil || u.Scheme != e.Scheme || u.Host != "" {
			continue
		}
		path := u.Opaque + u.Path
		prefix := e.Opaque + e.Path
		if prefix == "" || path == prefix || strings.HasPrefix(path, strings.TrimSuffix(prefix, "/")+"/") {
			return true
		}
	}
	return false
}

func withQuery(u, key, value string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	q := p.Query()
	q.Set(key, value)
	p.RawQuery = q.Encode()
	return p.String()
}

// withFragment puts a secret after # so it never reaches a server log or a
// Referer header.
func withFragment(u, key, value string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	p.Fragment = ""
	p.RawFragment = ""
	return p.String() + "#" + key + "=" + url.QueryEscape(value)
}
