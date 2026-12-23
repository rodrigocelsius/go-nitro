package identity

import (
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"
)

// AccountStatus is the lifecycle state of an account.
type AccountStatus string

const (
	// StatusActive accounts may sign in.
	StatusActive AccountStatus = "active"
	// StatusDisabled accounts cannot sign in; their sessions are revoked.
	StatusDisabled AccountStatus = "disabled"
)

// Account is one identity (row of auth_accounts). The app keeps its own
// profile in its own table, keyed by Account.ID (see Hooks.OnRegister).
type Account struct {
	ID              string        `json:"id"`
	Email           string        `json:"email"`
	Name            string        `json:"name"`
	PasswordHash    string        `json:"-"`
	EmailVerifiedAt *time.Time    `json:"email_verified_at,omitempty"`
	Status          AccountStatus `json:"status"`
	// SessionsSince invalidates every session created before it.
	SessionsSince time.Time `json:"-"`
	// AuthzVersion changes whenever roles change; tokens carry it as "azv".
	AuthzVersion int64  `json:"-"`
	TenantID     string `json:"tenant_id,omitempty"`
	// MFASecret is the TOTP secret, sealed with AES-256-GCM ("" = no TOTP).
	MFASecret    string     `json:"-"`
	MFAEnabledAt *time.Time `json:"mfa_enabled_at,omitempty"`
	// MFALastStep is the last accepted TOTP step (anti-replay); only
	// Store.AdvanceMFAStep changes it.
	MFALastStep  int64      `json:"-"`
	LastSignInAt *time.Time `json:"last_sign_in_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// MFAEnabled reports whether the account signs in with a second factor.
func (a *Account) MFAEnabled() bool { return a.MFAEnabledAt != nil && a.MFASecret != "" }

// EmailVerified reports whether the account confirmed its e-mail address.
func (a *Account) EmailVerified() bool { return a.EmailVerifiedAt != nil }

// Active reports whether the account may sign in.
func (a *Account) Active() bool { return a.Status == StatusActive }

func (a *Account) clone() *Account {
	if a == nil {
		return nil
	}
	c := *a
	if a.EmailVerifiedAt != nil {
		t := *a.EmailVerifiedAt
		c.EmailVerifiedAt = &t
	}
	if a.LastSignInAt != nil {
		t := *a.LastSignInAt
		c.LastSignInAt = &t
	}
	if a.MFAEnabledAt != nil {
		t := *a.MFAEnabledAt
		c.MFAEnabledAt = &t
	}
	return &c
}

const (
	maxEmailLen = 254
	maxNameLen  = 100
)

// NormalizeEmail trims and lower-cases an address and checks its syntax. It
// returns "" when the address is not a single plain addr-spec (no display
// name, no surrounding angle brackets).
func NormalizeEmail(raw string) string {
	e := strings.ToLower(strings.TrimSpace(raw))
	if e == "" || len(e) > maxEmailLen || !utf8.ValidString(e) {
		return ""
	}
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Address != e || addr.Name != "" {
		return ""
	}
	at := strings.LastIndexByte(e, '@')
	if at <= 0 || at == len(e)-1 || !strings.Contains(e[at+1:], ".") {
		return ""
	}
	return e
}

// normalizeName trims a display name and rejects control characters.
func normalizeName(raw string) (string, bool) {
	n := strings.TrimSpace(raw)
	if !utf8.ValidString(n) || utf8.RuneCountInString(n) > maxNameLen {
		return "", false
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return n, true
}
