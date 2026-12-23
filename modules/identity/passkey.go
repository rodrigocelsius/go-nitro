package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// WebAuthn runs the WebAuthn ceremonies of passkeys. identity/passkey
// implements it with go-webauthn; plug it in with WithPasskeys. identity
// keeps the ceremony state (single use, in the store) and the credentials,
// both encoded by the implementation as it likes.
type WebAuthn interface {
	// BeginRegistration returns the creation options for u (JSON, the
	// argument of navigator.credentials.create) and the ceremony state.
	// u.Credentials are excluded: an authenticator registers once.
	BeginRegistration(u WebAuthnUser) (options, state []byte, err error)
	// FinishRegistration verifies an attestation response (the JSON of a
	// PublicKeyCredential) against state and returns the new credential.
	FinishRegistration(u WebAuthnUser, state, response []byte) (*WebAuthnCredential, error)
	// BeginLogin returns request options for a discoverable credential
	// (no allow list: the authenticator offers the user's passkeys).
	BeginLogin() (options, state []byte, err error)
	// ParseAssertion reads the credential id and user handle of an
	// assertion response, before it is verified.
	ParseAssertion(response []byte) (credentialID, userHandle []byte, err error)
	// FinishLogin verifies an assertion response against state and the
	// credentials of u, and returns the credential used with its record
	// updated (signature counter, flags).
	FinishLogin(u WebAuthnUser, state, response []byte) (*WebAuthnCredential, error)
}

// WebAuthnUser is an account as the WebAuthn ceremonies see it.
type WebAuthnUser struct {
	// ID is the user handle: the account id (no personal data).
	ID          []byte
	Name        string // the e-mail address
	DisplayName string
	Credentials []WebAuthnCredential
}

// WebAuthnCredential is a credential record encoded by the WebAuthn
// implementation.
type WebAuthnCredential struct {
	// ID is the raw credential id.
	ID []byte
	// Data is the implementation's record (public key, counter, flags).
	Data []byte
	// Synced reports a backed-up (multi-device) passkey.
	Synced bool
	// CloneWarning reports a signature counter that did not grow: the key
	// may have been copied. FinishLogin sets it; identity refuses the login.
	CloneWarning bool
}

// Passkey is a WebAuthn credential of an account (row of auth_passkeys).
type Passkey struct {
	ID        string `json:"id"`
	AccountID string `json:"-"`
	// CredentialID is the base64url (unpadded) raw credential id.
	CredentialID string `json:"-"`
	Name         string `json:"name"`
	// Credential is the WebAuthn implementation's record.
	Credential string     `json:"-"`
	Synced     bool       `json:"synced"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

func (p *Passkey) clone() *Passkey {
	if p == nil {
		return nil
	}
	c := *p
	if p.LastUsedAt != nil {
		t := *p.LastUsedAt
		c.LastUsedAt = &t
	}
	return &c
}

// Challenge is the server state of a ceremony that must finish once
// (row of auth_challenges): a passkey registration or sign-in. Only the
// SHA-256 of the secret handed to the client is stored.
type Challenge struct {
	ID      string
	Purpose TokenPurpose
	Hash    string
	// AccountID and SessionID bind the ceremony to a signed-in session
	// ("" for a sign-in, which starts anonymous).
	AccountID string
	SessionID string
	// State is the WebAuthn implementation's ceremony state.
	State     string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// Ceremony purposes.
const (
	PurposePasskeyRegister TokenPurpose = "passkey_register"
	PurposePasskeyLogin    TokenPurpose = "passkey_login"
)

const (
	passkeyCeremonyTTL = 5 * time.Minute
	// MaxPasskeys an account may register.
	MaxPasskeys    = 20
	maxPasskeyBody = 64 << 10
)

// Passkey errors.
var (
	ErrPasskeyInvalid = newError(http.StatusBadRequest, "PASSKEY_INVALID", "the passkey could not be verified")
	ErrPasskeyExists  = newError(http.StatusConflict, "PASSKEY_EXISTS", "this passkey is registered already")
	ErrPasskeyLimit   = newError(http.StatusConflict, "PASSKEY_LIMIT", "too many passkeys; remove one first")
	// ErrDuplicatePasskey: a Store already holds the credential id.
	ErrDuplicatePasskey = errors.New("identity: duplicate passkey")
)

// WithPasskeys turns on passkeys (WebAuthn): sign-in without a password at
// POST {prefix}/login/passkey/begin and /finish, and the caller's passkeys
// at {prefix}/passkeys. A passkey sign-in verifies the user (biometrics or
// PIN) on a device they hold, so it counts as two factors (amr "hwk").
//
//	pk := passkey.MustNew(passkey.FromIdentity(cfg))
//	id := identity.MustNew(cfg, identity.WithPasskeys(pk))
func WithPasskeys(w WebAuthn) Option { return func(i *Identity) { i.webauthn = w } }

// PasskeyCeremony is what the client needs for one WebAuthn ceremony: the
// options for the browser and the Ceremony secret to send back, once,
// within ExpiresIn seconds.
type PasskeyCeremony struct {
	Ceremony  string          `json:"ceremony"`
	Options   json.RawMessage `json:"options"`
	ExpiresIn int             `json:"expires_in"`
}

func (id *Identity) passkeysOn() error {
	if id.webauthn == nil {
		return ErrNotFound
	}
	return nil
}

// webauthnUser describes a with its passkeys for the ceremonies.
func webauthnUser(a *Account, keys []*Passkey) WebAuthnUser {
	u := WebAuthnUser{ID: []byte(a.ID), Name: a.Email, DisplayName: a.Name}
	if u.DisplayName == "" {
		u.DisplayName = a.Email
	}
	for _, k := range keys {
		raw, err := b64.DecodeString(k.CredentialID)
		if err != nil {
			continue
		}
		u.Credentials = append(u.Credentials, WebAuthnCredential{ID: raw, Data: []byte(k.Credential), Synced: k.Synced})
	}
	return u
}

// startCeremony stores the state of a ceremony and returns its secret.
func (id *Identity) startCeremony(ctx context.Context, purpose TokenPurpose, p *Principal, options, state []byte) (*PasskeyCeremony, error) {
	secret := randomToken()
	now := id.now()
	ch := &Challenge{
		ID: newID(), Purpose: purpose, Hash: hashSecret(secret), State: string(state),
		ExpiresAt: now.Add(passkeyCeremonyTTL), CreatedAt: now,
	}
	if p != nil {
		ch.AccountID, ch.SessionID = p.AccountID, p.SessionID
	}
	if err := id.store.CreateChallenge(ctx, ch); err != nil {
		return nil, internal(err)
	}
	return &PasskeyCeremony{Ceremony: secret, Options: options, ExpiresIn: int(passkeyCeremonyTTL.Seconds())}, nil
}

// consumeCeremony ends a ceremony: the first call with its secret gets the
// state, any other gets ErrTokenInvalid.
func (id *Identity) consumeCeremony(ctx context.Context, purpose TokenPurpose, secret string) (*Challenge, error) {
	if !validTokenShape(secret) {
		return nil, ErrTokenInvalid
	}
	ch, err := id.store.ConsumeChallenge(ctx, hashSecret(secret), id.now())
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, internal(err)
	}
	if ch.Purpose != purpose {
		return nil, ErrTokenInvalid
	}
	return ch, nil
}

// BeginPasskeyRegistration starts adding a passkey to the caller's account
// (sudo). Finish it from the same session with FinishPasskeyRegistration.
func (id *Identity) BeginPasskeyRegistration(ctx context.Context, p *Principal) (*PasskeyCeremony, error) {
	ctx, sp := span(ctx, "begin_passkey_registration")
	defer sp.End()
	if err := id.passkeysOn(); err != nil {
		return nil, err
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	keys, err := id.store.PasskeysOf(ctx, a.ID)
	if err != nil {
		return nil, internal(err)
	}
	if len(keys) >= MaxPasskeys {
		return nil, ErrPasskeyLimit
	}
	options, state, err := id.webauthn.BeginRegistration(webauthnUser(a, keys))
	if err != nil {
		return nil, internal(err)
	}
	return id.startCeremony(ctx, PurposePasskeyRegister, p, options, state)
}

// FinishPasskeyRegistration verifies the authenticator's response and
// stores the passkey under name (default "Passkey"). The owner gets an
// e-mail alert.
func (id *Identity) FinishPasskeyRegistration(ctx context.Context, p *Principal, ceremony, name string, response []byte, m Meta) (*Passkey, error) {
	ctx, sp := span(ctx, "finish_passkey_registration")
	defer sp.End()
	if err := id.passkeysOn(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrUnauthenticated
	}
	name, ok := normalizeName(name)
	if !ok {
		return nil, invalidInput("name must have at most 100 characters and no control characters")
	}
	if name == "" {
		name = "Passkey"
	}
	if len(response) == 0 || len(response) > maxPasskeyBody {
		return nil, ErrPasskeyInvalid
	}
	ch, err := id.consumeCeremony(ctx, PurposePasskeyRegister, ceremony)
	if err != nil {
		return nil, err
	}
	if ch.AccountID != p.AccountID || ch.SessionID != p.SessionID {
		return nil, ErrTokenInvalid
	}
	if _, err := id.currentSession(ctx, p); err != nil {
		return nil, err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	var pk *Passkey
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		keys, err := id.store.PasskeysOf(ctx, a.ID)
		if err != nil {
			return err
		}
		if len(keys) >= MaxPasskeys {
			return ErrPasskeyLimit
		}
		cred, err := id.webauthn.FinishRegistration(webauthnUser(a, keys), []byte(ch.State), response)
		if err != nil || cred == nil || len(cred.ID) == 0 {
			return ErrPasskeyInvalid
		}
		now := id.now()
		pk = &Passkey{
			ID: newID(), AccountID: a.ID, CredentialID: b64.EncodeToString(cred.ID), Name: name,
			Credential: string(cred.Data), Synced: cred.Synced, CreatedAt: now,
		}
		if err := id.store.CreatePasskey(ctx, pk); err != nil {
			if errors.Is(err, ErrDuplicatePasskey) {
				return ErrPasskeyExists
			}
			return err
		}
		id.emit(ctx, Event{Type: EventPasskeyAdded, AccountID: a.ID, SessionID: p.SessionID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: name})
		id.deliverMail(ctx, MailPasskeyAdded, mailData{App: id.appName(), Name: a.Name, Email: a.Email, Provider: name})
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return pk, nil
}

// Passkeys lists the caller's passkeys, oldest first.
func (id *Identity) Passkeys(ctx context.Context, p *Principal) ([]*Passkey, error) {
	if err := id.passkeysOn(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrUnauthenticated
	}
	keys, err := id.store.PasskeysOf(ctx, p.AccountID)
	return keys, internal(err)
}

// DeletePasskey removes one of the caller's passkeys (sudo). The last way
// to sign in stays (ErrLastSignInMethod).
func (id *Identity) DeletePasskey(ctx context.Context, p *Principal, passkeyID string, m Meta) error {
	if err := id.passkeysOn(); err != nil {
		return err
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return err
	}
	return internal(id.store.InTx(ctx, func(ctx context.Context) error {
		keys, err := id.store.PasskeysOf(ctx, a.ID)
		if err != nil {
			return err
		}
		var target *Passkey
		for _, k := range keys {
			if k.ID == passkeyID {
				target = k
			}
		}
		if target == nil {
			return ErrNotFound
		}
		if last, err := id.lastSignInMethod(ctx, a, 0, 1); err != nil {
			return err
		} else if last {
			return ErrLastSignInMethod
		}
		if err := id.store.DeletePasskey(ctx, a.ID, passkeyID); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventPasskeyRemoved, AccountID: a.ID, SessionID: p.SessionID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: target.Name})
		return nil
	}))
}

// lastSignInMethod reports whether a would have no way to sign in after
// losing dropIdentities links and dropPasskeys passkeys.
func (id *Identity) lastSignInMethod(ctx context.Context, a *Account, dropIdentities, dropPasskeys int) (bool, error) {
	if a.PasswordHash != "" || id.cfg.EmailLogin {
		return false, nil
	}
	links, err := id.store.ExternalIdentitiesOf(ctx, a.ID)
	if err != nil {
		return false, err
	}
	keys := 0
	if id.webauthn != nil {
		list, err := id.store.PasskeysOf(ctx, a.ID)
		if err != nil {
			return false, err
		}
		keys = len(list)
	}
	return len(links)-dropIdentities+keys-dropPasskeys <= 0, nil
}

// BeginPasskeyLogin starts a passkey sign-in. The options carry no allow
// list: the browser offers the passkeys it holds for this site, so the
// client asks for no e-mail and learns nothing about accounts.
func (id *Identity) BeginPasskeyLogin(ctx context.Context) (*PasskeyCeremony, error) {
	ctx, sp := span(ctx, "begin_passkey_login")
	defer sp.End()
	if err := id.passkeysOn(); err != nil {
		return nil, err
	}
	options, state, err := id.webauthn.BeginLogin()
	if err != nil {
		return nil, internal(err)
	}
	return id.startCeremony(ctx, PurposePasskeyLogin, nil, options, state)
}

// PasskeyLoginInput finishes a passkey sign-in.
type PasskeyLoginInput struct {
	// Ceremony is the secret BeginPasskeyLogin returned.
	Ceremony string
	// Response is the JSON of the PublicKeyCredential the browser returned.
	Response []byte
	Remember bool
	Kind     SessionKind
}

// LoginPasskey finishes a passkey sign-in. Each ceremony is used once,
// whatever the outcome. The session's amr is "hwk", which counts as a
// second factor: no TOTP challenge follows. A signature counter that went
// backwards (a cloned authenticator) refuses the sign-in.
func (id *Identity) LoginPasskey(ctx context.Context, in PasskeyLoginInput, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "login_passkey")
	defer sp.End()
	if err := id.passkeysOn(); err != nil {
		return nil, err
	}
	if in.Kind != KindCookie && in.Kind != KindToken {
		in.Kind = KindToken
	}
	ch, err := id.consumeCeremony(ctx, PurposePasskeyLogin, in.Ceremony)
	if err != nil {
		return nil, err
	}
	fail := func(accountID, email, reason string) (*Credentials, error) {
		id.emit(ctx, Event{Type: EventLoginFailed, AccountID: accountID, Email: email, IP: m.IP, UserAgent: m.UserAgent, Reason: reason})
		return nil, ErrPasskeyInvalid
	}
	if len(in.Response) == 0 || len(in.Response) > maxPasskeyBody {
		return nil, ErrPasskeyInvalid
	}
	credID, handle, err := id.webauthn.ParseAssertion(in.Response)
	if err != nil || len(credID) == 0 {
		return nil, ErrPasskeyInvalid
	}
	pk, err := id.store.PasskeyByCredentialID(ctx, b64.EncodeToString(credID))
	if errors.Is(err, ErrRecordNotFound) {
		return fail("", "", "unknown_passkey")
	}
	if err != nil {
		return nil, internal(err)
	}
	if string(handle) != pk.AccountID {
		return fail(pk.AccountID, "", "passkey_user_mismatch")
	}
	a, err := id.store.AccountByID(ctx, pk.AccountID)
	if errors.Is(err, ErrRecordNotFound) {
		return fail("", "", "unknown_passkey")
	}
	if err != nil {
		return nil, internal(err)
	}
	cred, err := id.webauthn.FinishLogin(webauthnUser(a, []*Passkey{pk}), []byte(ch.State), in.Response)
	if err != nil || cred == nil {
		return fail(a.ID, a.Email, "bad_passkey")
	}
	if cred.CloneWarning {
		return fail(a.ID, a.Email, "passkey_clone_warning")
	}
	if !a.Active() {
		return fail(a.ID, a.Email, "disabled")
	}
	if !a.EmailVerified() && !id.cfg.SkipEmailVerification {
		return nil, ErrEmailNotVerified
	}
	var creds *Credentials
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		now := id.now()
		pk.Credential, pk.Synced, pk.LastUsedAt = string(cred.Data), cred.Synced, &now
		if err := id.store.UpdatePasskey(ctx, pk); err != nil {
			return err
		}
		c, err := id.finishLogin(ctx, a, in.Kind, in.Remember, []string{AMRPasskey}, "", m)
		creds = c
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return creds, nil
}
