package oauthserver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Client is an OAuth client: registered dynamically (RFC 7591, public, PKCE
// only) or declared in Config.Clients.
type Client struct {
	ID           string    `json:"client_id"`
	Name         string    `json:"client_name"`
	RedirectURIs []string  `json:"redirect_uris"`
	CreatedAt    time.Time `json:"created_at"`
	// FirstParty clients (Config.Clients only) get the account's own
	// session, not a delegated one: the app's CLI or desktop app.
	FirstParty bool `json:"-"`
}

// Code is an authorization code waiting to be exchanged (only its hash is
// stored).
type Code struct {
	ID          string
	Hash        string
	ClientID    string
	AccountID   string
	TenantID    string
	Scopes      []string
	AMR         []string
	RedirectURI string
	Challenge   string
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

// Device authorization statuses.
const (
	DevicePending  = "pending"
	DeviceApproved = "approved"
	DeviceDenied   = "denied"
	DeviceUsed     = "used"
)

// DeviceAuth is one device authorization (RFC 8628): the device polls with
// the device code (stored hashed), the person types the user code.
type DeviceAuth struct {
	ID         string
	Hash       string
	UserCode   string
	ClientID   string
	DeviceName string
	// Scopes asked by the device; TenantID and AccountID are set when the
	// person approves.
	Scopes     []string
	TenantID   string
	AccountID  string
	AMR        []string
	Status     string
	ExpiresAt  time.Time
	LastPollAt *time.Time
	CreatedAt  time.Time
}

func (c *Client) clone() *Client {
	x := *c
	x.RedirectURIs = slices.Clone(c.RedirectURIs)
	return &x
}

func (c *Code) clone() *Code {
	x := *c
	x.Scopes, x.AMR = slices.Clone(c.Scopes), slices.Clone(c.AMR)
	return &x
}

func (d *DeviceAuth) clone() *DeviceAuth {
	x := *d
	x.Scopes, x.AMR = slices.Clone(d.Scopes), slices.Clone(d.AMR)
	if d.LastPollAt != nil {
		t := *d.LastPollAt
		x.LastPollAt = &t
	}
	return &x
}

const (
	maxRedirects = 10
	maxName      = 100
)

// validateRedirect accepts https, http on the loopback (RFC 8252 §7.3) and
// private-use schemes of native apps (cursor://, vscode://, §7.1).
func validateRedirect(raw string) bool {
	if len(raw) > 2000 || strings.ContainsAny(raw, "\n\r \t") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.Host != ""
	case "http":
		return loopback(u.Hostname())
	case "", "javascript", "data", "file", "vbscript", "blob", "about", "ftp", "ws", "wss":
		return false
	default:
		return u.Host != "" || u.Opaque != "" || u.Path != ""
	}
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// redirectAllowed matches a requested redirect URI against the client's:
// exactly, except for the port of loopback ones (native apps pick a free
// port, RFC 8252 §7.3).
func redirectAllowed(c *Client, raw string) bool {
	if raw == "" {
		return false
	}
	if slices.Contains(c.RedirectURIs, raw) {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || !loopback(u.Hostname()) {
		return false
	}
	for _, r := range c.RedirectURIs {
		v, err := url.Parse(r)
		if err == nil && v.Scheme == "http" && v.Hostname() == u.Hostname() && v.Path == u.Path && v.RawQuery == u.RawQuery {
			return true
		}
	}
	return false
}

// validChallenge checks a PKCE challenge: method S256, 43 base64url chars.
func validChallenge(challenge, method string) bool {
	if method != "S256" || len(challenge) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(challenge)
	return err == nil
}

// verifyPKCE checks a verifier (43 to 128 characters of the RFC 7636
// alphabet) against an S256 challenge.
func verifyPKCE(challenge, verifier string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for _, r := range verifier {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_' || r == '~') {
			return false
		}
	}
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

func randomSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// user codes: consonants only, no look-alikes (RFC 8628 §6.1).
const userAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

func newUserCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 0, 9)
	for i, x := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, userAlphabet[int(x)%len(userAlphabet)])
	}
	return string(out)
}

// NormalizeUserCode accepts what a person types: any case, with or
// without the dash or spaces; "" when it cannot be a user code.
func NormalizeUserCode(s string) string {
	if len(s) > 32 {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if strings.ContainsRune(userAlphabet, r) {
			b.WriteRune(r)
		}
	}
	c := b.String()
	if len(c) != 8 {
		return ""
	}
	return c[:4] + "-" + c[4:]
}

func withQuery(raw string, params map[string]string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
