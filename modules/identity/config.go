package identity

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Config tunes the identity module. Load it with nitro.ConfigOf[identity.Config]()
// or fill it in code; every zero value means the documented secure default, so
// identity.Config{Secret: s} is a complete production configuration.
type Config struct {
	// Secret is the master secret (at least 32 bytes). Signing keys are derived
	// from it with HKDF unless SigningKey is set. Required.
	Secret string `env:"IDENTITY_SECRET"`
	// PreviousSecrets are master secrets Secret replaced. They are only
	// accepted, never used for anything new: tokens, TOTP secrets and codes
	// issued under them keep working until they are removed from the list.
	// Call ResealMFA for every account before removing one.
	PreviousSecrets []string `env:"IDENTITY_PREVIOUS_SECRETS"`
	// Issuer is the JWT "iss" claim. Default "nitro-identity".
	Issuer string `env:"IDENTITY_ISSUER"`
	// Audience is the JWT "aud" claim, checked on verification. Default: Issuer.
	Audience string `env:"IDENTITY_AUDIENCE"`
	// AppURL is the public URL of the front end, the base of e-mail links.
	AppURL string `env:"IDENTITY_APP_URL"`
	// AppName names the product in e-mails. Default: Issuer.
	AppName string `env:"IDENTITY_APP_NAME"`

	// SigningAlg is "EdDSA" (default; public keys at /.well-known/jwks.json)
	// or "HS256" (single-service apps).
	SigningAlg string `env:"IDENTITY_SIGNING_ALG"`
	// SigningKey is a base64 Ed25519 seed (32 bytes) for EdDSA. Empty derives a
	// stable key from Secret, so every replica signs with the same key.
	SigningKey string `env:"IDENTITY_SIGNING_KEY"`

	// SkipEmailVerification lets unverified accounts sign in (internal apps).
	// The verification e-mail is still sent.
	SkipEmailVerification bool `env:"IDENTITY_SKIP_EMAIL_VERIFICATION"`

	// AccessTTL is the lifetime of bearer access tokens. Default 15m.
	AccessTTL time.Duration `env:"IDENTITY_ACCESS_TTL"`
	// SessionIdle / SessionAbsolute bound a session. Defaults 168h / 720h.
	SessionIdle     time.Duration `env:"IDENTITY_SESSION_IDLE"`
	SessionAbsolute time.Duration `env:"IDENTITY_SESSION_ABSOLUTE"`
	// RememberIdle / RememberAbsolute apply when the client asks "remember me".
	// Defaults 720h / 2160h.
	RememberIdle     time.Duration `env:"IDENTITY_REMEMBER_IDLE"`
	RememberAbsolute time.Duration `env:"IDENTITY_REMEMBER_ABSOLUTE"`
	// SudoTTL is how long a password confirmation (or a fresh login) unlocks
	// sensitive actions. Default 10m.
	SudoTTL time.Duration `env:"IDENTITY_SUDO_TTL"`
	// RefreshReuseGrace tolerates a previous refresh token presented this soon
	// after a rotation (two tabs refreshing at once): the request fails but the
	// session survives. Later reuse revokes the session. Default 10s.
	RefreshReuseGrace time.Duration `env:"IDENTITY_REFRESH_REUSE_GRACE"`

	// DisableSessionCheck skips the per-request session lookup for bearer
	// tokens: logout then takes effect only when the access token expires.
	DisableSessionCheck bool `env:"IDENTITY_DISABLE_SESSION_CHECK"`
	// SessionCacheTTL caches bearer session lookups. Default 15s.
	SessionCacheTTL time.Duration `env:"IDENTITY_SESSION_CACHE_TTL"`

	// CookieName is the session cookie name. Default "nitro_session"; outside
	// development it is sent as "__Host-" + CookieName.
	CookieName string `env:"IDENTITY_COOKIE_NAME"`
	// TrustedOrigins may send cookie-authenticated writes cross-origin
	// (e.g. https://app.example.com when the API lives on api.example.com).
	TrustedOrigins []string `env:"IDENTITY_TRUSTED_ORIGINS"`
	// NativeRedirects are where token-mode OAuth may land for native apps
	// (RFC 8252): a private-use scheme in reverse-DNS form with an optional
	// path prefix ("com.example.app:/oauth"), or the loopback
	// "http://127.0.0.1" / "http://[::1]" (any port: desktop apps). The
	// login code travels after # and only the app holding the PKCE verifier
	// redeems it, so another app claiming the scheme gets nothing.
	// Universal / App Links need nothing here: they are HTTPS URLs of
	// AppURL or a TrustedOrigin.
	NativeRedirects []string `env:"IDENTITY_NATIVE_REDIRECTS"`
	// Development relaxes the cookie (no Secure, no __Host- prefix) for plain
	// HTTP on localhost. Default: NITRO_ENV is development, dev or local.
	Development bool `env:"IDENTITY_DEVELOPMENT"`

	// IPRateLimit is how many requests one client IP may make to the public
	// routes per IPRateWindow. Defaults 30 per 1m; negative disables.
	IPRateLimit  int           `env:"IDENTITY_IP_RATE_LIMIT"`
	IPRateWindow time.Duration `env:"IDENTITY_IP_RATE_WINDOW"`
	// LoginMaxFailures failed sign-ins per account within LoginFailureWindow
	// block that account (only for password attempts, never permanently).
	// Defaults 10 per 15m.
	LoginMaxFailures   int           `env:"IDENTITY_LOGIN_MAX_FAILURES"`
	LoginFailureWindow time.Duration `env:"IDENTITY_LOGIN_FAILURE_WINDOW"`
	// MFAMaxFailures wrong second-factor codes per account within
	// LoginFailureWindow block further codes (429). Default 5.
	MFAMaxFailures int `env:"IDENTITY_MFA_MAX_FAILURES"`
	// MFAChallengeTTL bounds the step between the password and the code.
	// Default 5m.
	MFAChallengeTTL time.Duration `env:"IDENTITY_MFA_CHALLENGE_TTL"`
	// MFARequiredRoles only count in sessions that passed a second factor
	// (like authz.MFARoles, without an Authorizer).
	MFARequiredRoles []string `env:"IDENTITY_MFA_REQUIRED_ROLES"`
	// MailPerAddress caps verification / reset e-mails per address per
	// MailWindow; extra requests still answer 202. Defaults 3 per 15m.
	MailPerAddress int           `env:"IDENTITY_MAIL_PER_ADDRESS"`
	MailWindow     time.Duration `env:"IDENTITY_MAIL_WINDOW"`

	// VerifyEmailTTL, ResetPasswordTTL and ChangeEmailTTL bound one-time
	// tokens. Defaults 48h, 1h, 24h.
	VerifyEmailTTL   time.Duration `env:"IDENTITY_VERIFY_EMAIL_TTL"`
	ResetPasswordTTL time.Duration `env:"IDENTITY_RESET_PASSWORD_TTL"`
	ChangeEmailTTL   time.Duration `env:"IDENTITY_CHANGE_EMAIL_TTL"`

	// EmailLogin turns on passwordless sign-in by e-mail (magic link or
	// 6-digit code): POST {prefix}/login/email and /login/email/verify.
	EmailLogin bool `env:"IDENTITY_EMAIL_LOGIN"`
	// EmailLoginTTL bounds the link and the code. Default 15m.
	EmailLoginTTL time.Duration `env:"IDENTITY_EMAIL_LOGIN_TTL"`
	// OAuthDisableSignUp keeps OAuth sign-in (WithOAuth) to accounts that
	// exist already: unknown provider users get ?error=signup_disabled.
	OAuthDisableSignUp bool `env:"IDENTITY_OAUTH_DISABLE_SIGNUP"`
	// InvitationTTL bounds organization invitations. Default 168h (7 days).
	InvitationTTL time.Duration `env:"IDENTITY_INVITATION_TTL"`
	// OrgRestoreWindow is how long a deleted organization can be restored
	// before PurgeDeletedOrgs removes it. Default 168h (7 days).
	OrgRestoreWindow time.Duration `env:"IDENTITY_ORG_RESTORE_WINDOW"`

	// SMTPURL configures the SMTP mailer: smtp://user:pass@host:587 (STARTTLS)
	// or smtps://user:pass@host:465 (TLS). Without it, mails go to the log.
	SMTPURL string `env:"SMTP_URL"`
	// MailFrom is the sender address (or ?from= in SMTPURL).
	MailFrom string `env:"SMTP_FROM"`

	// Audit records every event in the store (auth_audit) and serves the
	// caller's recent events at GET {prefix}/me/activity.
	Audit bool `env:"IDENTITY_AUDIT"`

	// Locale of the e-mails: "en" (default) or "pt-BR".
	Locale string `env:"IDENTITY_LOCALE"`
	// Links are the front-end paths (joined to AppURL) that receive tokens.
	Links Links

	// Password is the password policy.
	Password PasswordPolicy
	// HIBP checks new passwords against Have I Been Pwned (k-anonymity,
	// fails open) unless Password.Breached is already set.
	HIBP bool `env:"IDENTITY_HIBP"`

	// APIKeyPrefix starts the organization API keys this instance issues
	// (default APIKeyPrefix, "nk_"): a lowercase letter, up to six more
	// lowercase letters or digits, and "_".
	APIKeyPrefix string `env:"IDENTITY_API_KEY_PREFIX"`
	// LegacyAPIKey, when set, also accepts API keys of another shape, such
	// as keys imported from a previous system. Their stored hash must be the
	// SHA-256 (hex) of the whole key, like the keys issued here. It is only a
	// shape check before the store lookup: return false for anything else.
	LegacyAPIKey func(secret string) bool `env:"-"`
}

// ConfigFromEnv loads Config from the environment (and .env files) with
// nitro.ConfigOf: IDENTITY_SECRET, IDENTITY_ISSUER, IDENTITY_APP_URL, the
// TTLs, IDENTITY_TRUSTED_ORIGINS, SMTP_URL and the rest of the env tags.
func ConfigFromEnv() (Config, error) { return nitro.ConfigOf[Config]() }

// Links are front-end paths that receive a one-time token as ?token=.
type Links struct {
	VerifyEmail   string `env:"IDENTITY_LINK_VERIFY_EMAIL"`   // default /verify-email
	ResetPassword string `env:"IDENTITY_LINK_RESET_PASSWORD"` // default /reset-password
	ConfirmEmail  string `env:"IDENTITY_LINK_CONFIRM_EMAIL"`  // default /confirm-email
	EmailLogin    string `env:"IDENTITY_LINK_EMAIL_LOGIN"`    // default /login/email
	// OAuthError receives ?error= when an OAuth callback has no valid state.
	OAuthError string `env:"IDENTITY_LINK_OAUTH_ERROR"` // default /login
	// AcceptInvitation receives organization invitations (WithOrganizations).
	AcceptInvitation string `env:"IDENTITY_LINK_ACCEPT_INVITATION"` // default /invitations/accept
}

// Signing algorithms.
const (
	AlgEdDSA = "EdDSA"
	AlgHS256 = "HS256"
)

func (c *Config) applyDefaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	if c.Issuer == "" {
		c.Issuer = "nitro-identity"
	}
	if c.Audience == "" {
		c.Audience = c.Issuer
	}
	if c.APIKeyPrefix == "" {
		c.APIKeyPrefix = APIKeyPrefix
	}
	if c.SigningAlg == "" {
		c.SigningAlg = AlgEdDSA
	}
	def(&c.AccessTTL, 15*time.Minute)
	def(&c.SessionIdle, 7*24*time.Hour)
	def(&c.SessionAbsolute, 30*24*time.Hour)
	def(&c.RememberIdle, 30*24*time.Hour)
	def(&c.RememberAbsolute, 90*24*time.Hour)
	def(&c.SudoTTL, 10*time.Minute)
	def(&c.RefreshReuseGrace, 10*time.Second)
	def(&c.SessionCacheTTL, 15*time.Second)
	if c.CookieName == "" {
		c.CookieName = "nitro_session"
	}
	if !c.Development {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("NITRO_ENV"))) {
		case "development", "dev", "local":
			c.Development = true
		}
	}
	if c.IPRateLimit == 0 {
		c.IPRateLimit = 30
	}
	def(&c.IPRateWindow, time.Minute)
	if c.LoginMaxFailures <= 0 {
		c.LoginMaxFailures = 10
	}
	def(&c.LoginFailureWindow, 15*time.Minute)
	if c.MFAMaxFailures <= 0 {
		c.MFAMaxFailures = 5
	}
	def(&c.MFAChallengeTTL, 5*time.Minute)
	if c.MailPerAddress <= 0 {
		c.MailPerAddress = 3
	}
	def(&c.MailWindow, 15*time.Minute)
	def(&c.VerifyEmailTTL, 48*time.Hour)
	def(&c.ResetPasswordTTL, time.Hour)
	def(&c.EmailLoginTTL, 15*time.Minute)
	def(&c.ChangeEmailTTL, 24*time.Hour)
	if c.Locale == "" {
		c.Locale = "en"
	}
	if c.Links.VerifyEmail == "" {
		c.Links.VerifyEmail = "/verify-email"
	}
	if c.Links.ResetPassword == "" {
		c.Links.ResetPassword = "/reset-password"
	}
	if c.Links.ConfirmEmail == "" {
		c.Links.ConfirmEmail = "/confirm-email"
	}
	if c.Links.EmailLogin == "" {
		c.Links.EmailLogin = "/login/email"
	}
	if c.Links.OAuthError == "" {
		c.Links.OAuthError = "/login"
	}
	if c.Links.AcceptInvitation == "" {
		c.Links.AcceptInvitation = "/invitations/accept"
	}
	def(&c.InvitationTTL, 7*24*time.Hour)
	def(&c.OrgRestoreWindow, 7*24*time.Hour)
	c.Password.applyDefaults()
	if c.HIBP && c.Password.Breached == nil {
		c.Password.Breached = HIBP()
	}
}

func (c *Config) validate() error {
	var errs []error
	if len(c.Secret) < 32 {
		errs = append(errs, errors.New("Secret (IDENTITY_SECRET) must have at least 32 bytes"))
	}
	for _, s := range c.PreviousSecrets {
		if len(s) < 32 {
			errs = append(errs, errors.New("PreviousSecrets (IDENTITY_PREVIOUS_SECRETS) must have at least 32 bytes each"))
			break
		}
	}
	if !validAPIKeyPrefix(c.APIKeyPrefix) {
		errs = append(errs, fmt.Errorf("APIKeyPrefix %q: a lowercase letter, up to six lowercase letters or digits, then \"_\"", c.APIKeyPrefix))
	}
	if c.SigningAlg != AlgEdDSA && c.SigningAlg != AlgHS256 {
		errs = append(errs, fmt.Errorf("SigningAlg %q: use %q or %q", c.SigningAlg, AlgEdDSA, AlgHS256))
	}
	if c.AppURL != "" {
		if u, err := url.Parse(c.AppURL); err != nil || u.Scheme == "" || u.Host == "" {
			errs = append(errs, fmt.Errorf("AppURL %q is not an absolute URL", c.AppURL))
		}
	}
	if c.SessionIdle > c.SessionAbsolute || c.RememberIdle > c.RememberAbsolute {
		errs = append(errs, errors.New("idle timeouts must not exceed absolute timeouts"))
	}
	if c.Password.MinLength > c.Password.MaxLength {
		errs = append(errs, errors.New("Password.MinLength exceeds Password.MaxLength"))
	}
	for _, r := range c.NativeRedirects {
		if !validNativeRedirect(r) {
			errs = append(errs, fmt.Errorf("NativeRedirects: %q is neither a reverse-DNS scheme (com.example.app:/path) nor http://127.0.0.1 or http://[::1]", r))
		}
	}
	for _, o := range c.TrustedOrigins {
		if u, err := url.Parse(o); err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" {
			errs = append(errs, fmt.Errorf("TrustedOrigins: %q is not an origin (scheme://host[:port])", o))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("identity: invalid config: %w", err)
	}
	return nil
}

// cookieName is the name actually sent: __Host- outside development.
func (c *Config) cookieName() string {
	if c.Development {
		return c.CookieName
	}
	return "__Host-" + c.CookieName
}

// link joins AppURL, path and the token.
func (c *Config) link(path, token string) string {
	return linkAt(c.AppURL, path, token)
}

// linkAt joins a base URL, path and the token.
func linkAt(base, path, token string) string {
	return strings.TrimRight(base, "/") + path + "?token=" + url.QueryEscape(token)
}
