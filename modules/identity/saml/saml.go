// Package saml is the SAML 2.0 service provider of identity/sso, over
// russellhaering/gosaml2: sign-in requests by HTTP-Redirect and signed
// answers by HTTP-POST. It is its own module so apps without SAML do not
// carry its XML dependencies.
//
//	svc, _ := sso.New(id, saml.Protocol{}, sso.Config{BaseURL: "https://api.example.com/sso"},
//	    sso.WithStore(store.SSO()), sso.WithRoles("developer", "viewer"))
package saml

import (
	"crypto/x509"
	"encoding/xml"
	"strings"
	"time"

	saml2 "github.com/russellhaering/gosaml2"
	"github.com/russellhaering/gosaml2/types"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso"
)

// maxAge bounds an assertion without NotOnOrAfter.
const maxAge = 10 * time.Minute

// maxResponse bounds the base64 answer (an assertion is a few KB).
const maxResponse = 256 << 10

// Protocol implements sso.Protocol.
type Protocol struct {
	// Clock is for tests (nil: the real clock).
	Clock *dsig.Clock
}

var _ sso.Protocol = Protocol{}

func (p Protocol) sp(c *sso.Connection, sp sso.ServiceProvider) (*saml2.SAMLServiceProvider, error) {
	out := &saml2.SAMLServiceProvider{
		ServiceProviderIssuer:       sp.EntityID,
		AssertionConsumerServiceURL: sp.ACSURL,
		AudienceURI:                 sp.EntityID,
		NameIdFormat:                saml2.NameIdFormatUnspecified,
		AllowMissingAttributes:      true,
		Clock:                       p.Clock,
	}
	if p.Clock == nil {
		out.Clock = dsig.NewRealClock()
	}
	if c == nil {
		return out, nil
	}
	cert, err := sso.ParseCertificate(c.IdPCertificate)
	if err != nil {
		return nil, err
	}
	out.IdentityProviderSSOURL = c.IdPSSOURL
	out.IdentityProviderIssuer = c.IdPEntityID
	out.IDPCertificateStore = &dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{cert}}
	return out, nil
}

// AuthURL is where the browser goes to sign in at the provider.
func (p Protocol) AuthURL(c *sso.Connection, sp sso.ServiceProvider, relayState string) (string, error) {
	s, err := p.sp(c, sp)
	if err != nil {
		return "", err
	}
	return s.BuildAuthURL(relayState)
}

// Assertion validates the provider's base64 answer: the signature with
// the provider's certificate, the issuer, the recipient, the audience and
// the time; then reads the subject, the e-mail and the name.
func (p Protocol) Assertion(c *sso.Connection, sp sso.ServiceProvider, encoded string) (*sso.Assertion, error) {
	if len(encoded) == 0 || len(encoded) > maxResponse {
		return nil, sso.Rejected("empty or oversized response")
	}
	s, err := p.sp(c, sp)
	if err != nil {
		return nil, err
	}
	info, err := s.RetrieveAssertionInfo(encoded)
	if err != nil {
		return nil, sso.Rejected("%v", err)
	}
	if w := info.WarningInfo; w != nil && (w.InvalidTime || w.NotInAudience) {
		return nil, sso.Rejected("the assertion is out of its time or not for this service")
	}
	if len(info.Assertions) == 0 || info.Assertions[0].ID == "" {
		return nil, sso.Rejected("no assertion id")
	}
	attrs := map[string]string{}
	for name, a := range info.Values {
		if len(a.Values) > 0 {
			attrs[name] = a.Values[0].Value
		}
	}
	out := &sso.Assertion{ID: info.Assertions[0].ID, Subject: info.NameID, Email: sso.EmailFrom(info.NameID, attrs), Name: sso.NameFrom(attrs)}
	out.Expires = s.Clock.Now().Add(maxAge)
	if cond := info.Assertions[0].Conditions; cond != nil && cond.NotOnOrAfter != "" {
		if t, err := time.Parse(time.RFC3339, cond.NotOnOrAfter); err == nil {
			out.Expires = t
		}
	}
	if out.Email == "" {
		return nil, sso.Rejected("the assertion carries no e-mail")
	}
	return out, nil
}

// Metadata is the service provider's metadata XML: it signs nothing and
// asks for signed assertions, posted to the ACS.
func (p Protocol) Metadata(sp sso.ServiceProvider) ([]byte, error) {
	m := types.EntityDescriptor{
		EntityID: sp.EntityID,
		SPSSODescriptor: &types.SPSSODescriptor{
			WantAssertionsSigned:       true,
			ProtocolSupportEnumeration: saml2.SAMLProtocolNamespace,
			AssertionConsumerServices: []types.IndexedEndpoint{{
				Binding: saml2.BindingHttpPost, Location: sp.ACSURL, Index: 1,
			}},
		},
	}
	b, err := xml.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return []byte(strings.TrimSpace(xml.Header + string(b))), nil
}
