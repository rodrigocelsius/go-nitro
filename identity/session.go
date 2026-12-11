package identity

import (
	"slices"
	"time"
)

// TokenPurpose scopes a one-time token: a reset token never verifies an e-mail.
type TokenPurpose string

const (
	PurposeVerifyEmail   TokenPurpose = "verify_email"
	PurposeResetPassword TokenPurpose = "reset_password"
	PurposeChangeEmail   TokenPurpose = "change_email"
	PurposeMFAChallenge  TokenPurpose = "mfa_challenge"
	PurposeMagicLink     TokenPurpose = "magic_link"
)

// Token is a one-time token (row of auth_tokens). Only the SHA-256 of the
// secret is stored; the secret itself travels once, by e-mail or response.
type Token struct {
	ID        string
	AccountID string
	Purpose   TokenPurpose
	Hash      string
	// Payload carries purpose data, e.g. the new address of an e-mail change.
	Payload   string
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// ExternalIdentity links an account to its user at an OAuth2/OIDC provider
// (Subject is the provider's stable user id).
type ExternalIdentity struct {
	ID        string    `json:"id"`
	AccountID string    `json:"-"`
	Provider  string    `json:"provider"`
	Subject   string    `json:"-"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

func (t *Token) clone() *Token {
	if t == nil {
		return nil
	}
	c := *t
	if t.UsedAt != nil {
		u := *t.UsedAt
		c.UsedAt = &u
	}
	return &c
}

// SessionKind is how the client holds the session.
type SessionKind string

const (
	// KindCookie: a browser holding the __Host- session cookie.
	KindCookie SessionKind = "cookie"
	// KindToken: an API or mobile client holding an access JWT and a refresh token.
	KindToken SessionKind = "token"
	// KindAPIKey: an organization API key (Principal only; no session).
	KindAPIKey SessionKind = "api_key"
)

// Authentication method references (RFC 8176) recorded in Session.AMR.
const (
	AMRPassword = "pwd"
	AMROTP      = "otp"
	AMRPasskey  = "hwk"
	AMROAuth    = "fed"
	AMRSSO      = "sso" // enterprise single sign-on (SAML)
	AMREmail    = "email"
	// AMRRecovery marks a second factor given with a recovery code.
	AMRRecovery = "mfa"
)

// Session is one signed-in device (row of auth_sessions). Cookie and token
// sessions share the table, so the device list and revocation are one.
type Session struct {
	ID        string
	AccountID string
	Kind      SessionKind
	// SecretHash is the hash of the cookie secret (cookie) or of the current
	// refresh secret (token).
	SecretHash string
	// PrevSecretHash is the refresh secret replaced by the last rotation;
	// presenting it again is reuse (token theft) unless within the grace.
	PrevSecretHash string
	RotatedAt      time.Time
	AMR            []string
	TenantID       string
	// ClientID is the OAuth client the session was delegated to (empty for
	// the account's own sessions); Scopes limit what it may do (WithScopes).
	ClientID      string
	Scopes        []string
	SudoUntil     time.Time
	UserAgent     string
	IP            string
	Remember      bool
	CreatedAt     time.Time
	LastUsedAt    time.Time
	IdleExpiresAt time.Time
	AbsExpiresAt  time.Time
	RevokedAt     *time.Time
	RevokeReason  string
	// Version increments on every update (optimistic locking).
	Version int64
}

// Revoke reasons.
const (
	RevokeLogout        = "logout"
	RevokeLogoutAll     = "logout_all"
	RevokeUser          = "revoked_by_user"
	RevokePasswordReset = "password_reset"
	RevokePasswordChg   = "password_changed"
	RevokeRefreshReuse  = "refresh_reuse"
	RevokeRenewed       = "renewed"
	RevokeDisabled      = "account_disabled"
	RevokeMFAChanged    = "mfa_changed"
	RevokeEnded         = "ended_by_admin"
)

// Active reports whether the session can still authenticate at now.
func (s *Session) Active(now time.Time) bool {
	return s.RevokedAt == nil && now.Before(s.IdleExpiresAt) && now.Before(s.AbsExpiresAt)
}

// Sudo reports whether sensitive actions are unlocked at now.
func (s *Session) Sudo(now time.Time) bool { return now.Before(s.SudoUntil) }

func (s *Session) clone() *Session {
	if s == nil {
		return nil
	}
	c := *s
	c.AMR = slices.Clone(s.AMR)
	c.Scopes = slices.Clone(s.Scopes)
	if s.RevokedAt != nil {
		t := *s.RevokedAt
		c.RevokedAt = &t
	}
	return &c
}
