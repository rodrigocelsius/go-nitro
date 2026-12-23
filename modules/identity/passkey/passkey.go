// Package passkey runs the WebAuthn ceremonies of identity's passkeys with
// go-webauthn. identity keeps the credentials and the single-use ceremony
// state; this package builds the browser options and verifies responses.
//
//	cfg, _ := identity.ConfigFromEnv()
//	pk := passkey.MustNew(passkey.FromIdentity(cfg))
//	id := identity.MustNew(cfg, identity.WithPasskeys(pk))
//
// Passkeys are discoverable credentials with user verification (biometrics
// or PIN), so a passkey sign-in needs no e-mail and counts as two factors.
package passkey

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
)

// Config is the relying party: the site the passkeys belong to.
type Config struct {
	// RPID is the domain the passkeys are bound to, e.g. "example.com"
	// (also valid on its subdomains). It cannot change later: passkeys
	// registered under one RPID never work under another.
	RPID string
	// RPDisplayName names the site in the browser's passkey dialog.
	RPDisplayName string
	// RPOrigins are the origins (scheme://host[:port]) of the pages that
	// run the ceremonies, e.g. "https://app.example.com".
	RPOrigins []string
	// Timeout is how long the browser waits for the user. Default 5m, the
	// lifetime of an identity ceremony.
	Timeout time.Duration
	// Attachment restricts the authenticators: "" (any), "platform" (the
	// device itself) or "cross-platform" (security keys, phones).
	Attachment string
}

// FromIdentity derives the relying party from identity's Config: RPID is
// the host of AppURL, RPOrigins its origin plus TrustedOrigins, and
// RPDisplayName AppName (or Issuer).
func FromIdentity(c identity.Config) Config {
	out := Config{RPDisplayName: c.AppName}
	if out.RPDisplayName == "" {
		out.RPDisplayName = c.Issuer
	}
	if out.RPDisplayName == "" {
		out.RPDisplayName = "nitro-identity"
	}
	if u, err := url.Parse(c.AppURL); err == nil && u.Host != "" {
		out.RPID = u.Hostname()
		out.RPOrigins = append(out.RPOrigins, u.Scheme+"://"+u.Host)
	}
	for _, o := range c.TrustedOrigins {
		out.RPOrigins = append(out.RPOrigins, strings.TrimRight(o, "/"))
	}
	return out
}

// WebAuthn implements identity.WebAuthn.
type WebAuthn struct {
	w        *webauthn.WebAuthn
	timeout  time.Duration
	selector protocol.AuthenticatorSelection
}

var _ identity.WebAuthn = (*WebAuthn)(nil)

// New validates cfg and returns the ceremonies.
func New(cfg Config) (*WebAuthn, error) {
	if cfg.RPID == "" || len(cfg.RPOrigins) == 0 {
		return nil, errors.New("passkey: RPID and RPOrigins are required (set identity's AppURL or fill Config)")
	}
	if cfg.RPDisplayName == "" {
		cfg.RPDisplayName = cfg.RPID
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	var attachment protocol.AuthenticatorAttachment
	switch cfg.Attachment {
	case "":
	case string(protocol.Platform), string(protocol.CrossPlatform):
		attachment = protocol.AuthenticatorAttachment(cfg.Attachment)
	default:
		return nil, fmt.Errorf("passkey: Attachment %q: use \"\", %q or %q", cfg.Attachment, protocol.Platform, protocol.CrossPlatform)
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: cfg.Timeout, TimeoutUVD: cfg.Timeout}
	w, err := webauthn.New(&webauthn.Config{
		RPID:                  cfg.RPID,
		RPDisplayName:         cfg.RPDisplayName,
		RPOrigins:             cfg.RPOrigins,
		AttestationPreference: protocol.PreferNoAttestation,
		Timeouts:              webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return nil, fmt.Errorf("passkey: %w", err)
	}
	required := true
	return &WebAuthn{
		w:       w,
		timeout: cfg.Timeout,
		selector: protocol.AuthenticatorSelection{
			AuthenticatorAttachment: attachment,
			RequireResidentKey:      &required,
			ResidentKey:             protocol.ResidentKeyRequirementRequired,
			UserVerification:        protocol.VerificationRequired,
		},
	}, nil
}

// MustNew is New that panics on error (wiring in main).
func MustNew(cfg Config) *WebAuthn {
	w, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return w
}

// user adapts identity.WebAuthnUser to go-webauthn.
type user struct {
	u     identity.WebAuthnUser
	creds []webauthn.Credential
}

func newUser(u identity.WebAuthnUser) (*user, error) {
	out := &user{u: u}
	for _, c := range u.Credentials {
		var cred webauthn.Credential
		if err := json.Unmarshal(c.Data, &cred); err != nil {
			return nil, fmt.Errorf("passkey: decode credential: %w", err)
		}
		out.creds = append(out.creds, cred)
	}
	return out, nil
}

func (u *user) WebAuthnID() []byte                         { return u.u.ID }
func (u *user) WebAuthnName() string                       { return u.u.Name }
func (u *user) WebAuthnDisplayName() string                { return u.u.DisplayName }
func (u *user) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func record(c *webauthn.Credential) (*identity.WebAuthnCredential, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return &identity.WebAuthnCredential{
		ID: c.ID, Data: data, Synced: c.Flags.BackupState, CloneWarning: c.Authenticator.CloneWarning,
	}, nil
}

func session(state []byte) (webauthn.SessionData, error) {
	var s webauthn.SessionData
	if err := json.Unmarshal(state, &s); err != nil {
		return s, fmt.Errorf("passkey: decode ceremony state: %w", err)
	}
	return s, nil
}

// BeginRegistration implements identity.WebAuthn: a discoverable credential
// with user verification, no attestation, excluding u's passkeys.
func (w *WebAuthn) BeginRegistration(iu identity.WebAuthnUser) ([]byte, []byte, error) {
	u, err := newUser(iu)
	if err != nil {
		return nil, nil, err
	}
	creation, s, err := w.w.BeginRegistration(u,
		webauthn.WithAuthenticatorSelection(w.selector),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(webauthn.Credentials(u.creds).CredentialDescriptors()),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
	)
	if err != nil {
		return nil, nil, err
	}
	return marshalPair(creation, s)
}

// FinishRegistration implements identity.WebAuthn.
func (w *WebAuthn) FinishRegistration(iu identity.WebAuthnUser, state, response []byte) (*identity.WebAuthnCredential, error) {
	u, err := newUser(iu)
	if err != nil {
		return nil, err
	}
	s, err := session(state)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return nil, err
	}
	cred, err := w.w.CreateCredential(u, s, parsed)
	if err != nil {
		return nil, err
	}
	return record(cred)
}

// BeginLogin implements identity.WebAuthn: no allow list, user
// verification required.
func (w *WebAuthn) BeginLogin() ([]byte, []byte, error) {
	assertion, s, err := w.w.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, nil, err
	}
	return marshalPair(assertion, s)
}

// ParseAssertion implements identity.WebAuthn.
func (w *WebAuthn) ParseAssertion(response []byte) ([]byte, []byte, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return nil, nil, err
	}
	return parsed.RawID, parsed.Response.UserHandle, nil
}

// FinishLogin implements identity.WebAuthn.
func (w *WebAuthn) FinishLogin(iu identity.WebAuthnUser, state, response []byte) (*identity.WebAuthnCredential, error) {
	u, err := newUser(iu)
	if err != nil {
		return nil, err
	}
	s, err := session(state)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return nil, err
	}
	cred, err := w.w.ValidateDiscoverableLogin(func(_, _ []byte) (webauthn.User, error) { return u, nil }, s, parsed)
	if err != nil {
		return nil, err
	}
	return record(cred)
}

func marshalPair(options any, s *webauthn.SessionData) ([]byte, []byte, error) {
	o, err := json.Marshal(options)
	if err != nil {
		return nil, nil, err
	}
	st, err := json.Marshal(s)
	if err != nil {
		return nil, nil, err
	}
	return o, st, nil
}
