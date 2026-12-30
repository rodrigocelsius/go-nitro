// Package sso is an organization's enterprise single sign-on: its identity
// provider, the e-mail domains it vouches for (proved by a DNS TXT record),
// the role of the accounts it brings in and, optionally, the rule that
// those domains sign in only through it. The protocol is a Protocol;
// identity/saml implements SAML 2.0.
package sso

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// MaxDomains of a connection.
const MaxDomains = 20

// Connection is an organization's identity provider.
type Connection struct {
	OrgID string `json:"org_id"`
	// IdPEntityID is the issuer of the provider's answers; IdPSSOURL where
	// sign-ins start; IdPCertificate the PEM of the certificate that signs
	// (several, one after the other, while the provider rotates it).
	IdPEntityID    string `json:"idp_entity_id"`
	IdPSSOURL      string `json:"idp_sso_url"`
	IdPCertificate string `json:"idp_certificate"`
	// DefaultRole is the role of an account the provider brings in.
	DefaultRole string `json:"default_role"`
	// Enforce: accounts of the verified domains sign in only through SSO.
	Enforce   bool      `json:"enforce"`
	Domains   []Domain  `json:"domains"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (c *Connection) clone() *Connection {
	out := *c
	out.Domains = make([]Domain, len(c.Domains))
	for i, d := range c.Domains {
		out.Domains[i] = d
		if d.VerifiedAt != nil {
			t := *d.VerifiedAt
			out.Domains[i].VerifiedAt = &t
		}
	}
	return &out
}

// Domain is an e-mail domain of a connection and its proof.
type Domain struct {
	Name string `json:"name"`
	// Token is the value of the TXT record that proves the domain.
	Token      string     `json:"token"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
}

// Verified reports whether the domain was proved.
func (d Domain) Verified() bool { return d.VerifiedAt != nil }

// Covers reports whether a verified domain of the connection is the
// e-mail's.
func (c *Connection) Covers(email string) bool {
	d := DomainOf(email)
	return d != "" && slices.ContainsFunc(c.Domains, func(x Domain) bool { return x.Name == d && x.Verified() })
}

// ServiceProvider is how the identity provider knows this service for an
// organization.
type ServiceProvider struct {
	EntityID string `json:"entity_id"`
	ACSURL   string `json:"acs_url"`
}

// Assertion is what a validated answer of the provider says.
type Assertion struct {
	// ID is the assertion's id (used once).
	ID string
	// Subject is the person's id at the provider (the NameID).
	Subject string
	Email   string
	Name    string
	// Attributes are the values of each attribute, by its name.
	Attributes map[string][]string
	// Expires bounds how long the ID must be remembered.
	Expires time.Time
}

// Protocol speaks to identity providers (identity/saml).
type Protocol interface {
	// AuthURL is where the browser goes to sign in at the provider.
	AuthURL(c *Connection, sp ServiceProvider, relayState string) (string, error)
	// Assertion validates the provider's answer (signature, issuer,
	// audience, recipient, time) and reads it.
	Assertion(c *Connection, sp ServiceProvider, encoded string) (*Assertion, error)
	// Metadata is the service provider's metadata document.
	Metadata(sp ServiceProvider) ([]byte, error)
}

// ProviderMetadata is what a provider's metadata document says of it.
type ProviderMetadata struct {
	EntityID string `json:"entity_id"`
	SSOURL   string `json:"sso_url"`
	// Certificate is the PEM of its signing certificates.
	Certificate string `json:"certificate"`
}

// MetadataParser is a Protocol that reads providers' metadata documents,
// so administrators paste one instead of three fields.
type MetadataParser interface {
	ParseMetadata(document []byte) (*ProviderMetadata, error)
}

// Error is an SSO failure; it renders as identity's {error, code}.
type Error struct {
	Status int
	Code   string
	Msg    string
}

func (e *Error) Error() string   { return e.Msg }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any       { return map[string]string{"error": e.Msg, "code": e.Code} }

// Is matches by code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Errors.
var (
	ErrNotEnabled  = &Error{http.StatusNotFound, "SSO_NOT_ENABLED", "single sign-on is off for this organization"}
	ErrInvalid     = &Error{http.StatusUnprocessableEntity, "INVALID_INPUT", "invalid single sign-on configuration"}
	ErrDomainTaken = &Error{http.StatusConflict, "SSO_DOMAIN_TAKEN", "another organization holds this domain"}
	// ErrRejected: the provider's answer was refused (signature, issuer,
	// audience, time, replay or an e-mail outside the verified domains).
	ErrRejected = &Error{http.StatusUnauthorized, "SSO_REJECTED", "the sign-in was refused"}
)

func invalid(format string, a ...any) *Error {
	return &Error{ErrInvalid.Status, ErrInvalid.Code, fmt.Sprintf(format, a...)}
}

// Rejected is ErrRejected with a reason (for logs; the browser sees the
// code only).
func Rejected(format string, a ...any) *Error {
	return &Error{ErrRejected.Status, ErrRejected.Code, "sso: the sign-in was refused: " + fmt.Sprintf(format, a...)}
}

// RecordName is the DNS name of a domain's TXT record.
func RecordName(prefix, domain string) string { return "_" + prefix + "-sso." + domain }

// RecordValue is the TXT value for a token.
func RecordValue(prefix, token string) string { return prefix + "-sso=" + token }

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// NormalizeDomains lowercases, trims and checks domains (no duplicates).
func NormalizeDomains(in []string) ([]string, error) {
	out := []string{}
	for _, d := range in {
		d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
		if d == "" {
			continue
		}
		if !domainRe.MatchString(d) {
			return nil, invalid("%q is not a domain", d)
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	if len(out) == 0 || len(out) > MaxDomains {
		return nil, invalid("between 1 and %d e-mail domains", MaxDomains)
	}
	return out, nil
}

// Validate checks the provider's settings.
func (c *Connection) Validate() error {
	if strings.TrimSpace(c.IdPEntityID) == "" || len(c.IdPEntityID) > 1024 {
		return invalid("idp_entity_id is required, up to 1024 characters")
	}
	u, err := url.Parse(c.IdPSSOURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(c.IdPSSOURL) > 2048 {
		return invalid("idp_sso_url must be an https URL")
	}
	if _, err := ParseCertificates(c.IdPCertificate); err != nil {
		return err
	}
	return nil
}

// ParseCertificate reads the provider's PEM (or bare base64, as metadata
// has it) certificate; the first when there are several.
func ParseCertificate(s string) (*x509.Certificate, error) {
	cs, err := ParseCertificates(s)
	if err != nil {
		return nil, err
	}
	return cs[0], nil
}

// ParseCertificates reads every certificate of s: PEM blocks one after the
// other, or one bare base64. There is at least one when err is nil.
func ParseCertificates(s string) ([]*x509.Certificate, error) {
	s = strings.TrimSpace(s)
	if len(s) > 32<<10 {
		return nil, invalid("idp_certificate is too large")
	}
	if !strings.Contains(s, "-----BEGIN") {
		s = "-----BEGIN CERTIFICATE-----\n" + s + "\n-----END CERTIFICATE-----"
	}
	var out []*x509.Certificate
	for rest := []byte(s); ; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			if len(out) == 0 || strings.TrimSpace(string(rest)) != "" {
				return nil, invalid("idp_certificate is not a PEM certificate")
			}
			return out, nil
		}
		if b.Type != "CERTIFICATE" {
			return nil, invalid("idp_certificate is not a PEM certificate")
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, invalid("idp_certificate: %v", err)
		}
		out = append(out, c)
	}
}

// DomainOf is the domain of an e-mail address ("" when it has none).
func DomainOf(email string) string {
	_, d, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if !ok {
		return ""
	}
	return d
}

var emailAttributes = []string{
	"email", "mail", "emailaddress", "Email",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress",
	"urn:oid:0.9.2342.19200300.100.1.3",
}

var nameAttributes = []string{
	"name", "displayName", "http://schemas.microsoft.com/identity/claims/displayname",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name", "urn:oid:2.16.840.1.113730.3.1.241",
}

// EmailFrom picks the e-mail: the NameID when it is one, else a known
// attribute.
func EmailFrom(nameID string, attrs map[string]string) string {
	if strings.Contains(nameID, "@") {
		return strings.ToLower(strings.TrimSpace(nameID))
	}
	for _, k := range emailAttributes {
		if v := attrs[k]; strings.Contains(v, "@") {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

// NameFrom picks a display name from the attributes.
func NameFrom(attrs map[string]string) string {
	for _, k := range nameAttributes {
		if v := strings.TrimSpace(attrs[k]); v != "" {
			return v
		}
	}
	return strings.TrimSpace(strings.TrimSpace(attrs["givenName"]) + " " + strings.TrimSpace(attrs["sn"]))
}

// Store keeps connections and used assertion ids.
type Store interface {
	// Connection is ErrNotEnabled when the organization has none.
	Connection(ctx context.Context, orgID string) (*Connection, error)
	// ConnectionByDomain finds the connection holding domain verified
	// (ErrNotEnabled when none).
	ConnectionByDomain(ctx context.Context, domain string) (*Connection, error)
	// SaveConnection inserts or replaces the organization's connection;
	// ErrDomainTaken when another organization holds one of its verified
	// domains verified.
	SaveConnection(ctx context.Context, c *Connection) error
	DeleteConnection(ctx context.Context, orgID string) error
	// UseAssertion records an assertion id until expires; false when it
	// was already used.
	UseAssertion(ctx context.Context, id string, expires time.Time) (bool, error)
	// PruneAssertions forgets ids that expired before t.
	PruneAssertions(ctx context.Context, before time.Time) (int, error)
}
