// Package saml is the SAML 2.0 service provider of identity/sso, over
// russellhaering/gosaml2: sign-in requests by HTTP-Redirect and signed
// answers by HTTP-POST. It is its own module so apps without SAML do not
// carry its XML dependencies.
//
//	svc, _ := sso.New(id, saml.Protocol{}, sso.Config{BaseURL: "https://api.example.com/sso"},
//	    sso.WithStore(store.SSO()), sso.WithRoles("developer", "viewer"))
package saml

import (
	"encoding/pem"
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
	// EmailOptional accepts assertions without an e-mail (for callers that
	// read it from an attribute of their own choice).
	EmailOptional bool
}

var (
	_ sso.Protocol       = Protocol{}
	_ sso.MetadataParser = Protocol{}
)

// maxMetadata bounds a provider's metadata document.
const maxMetadata = 1 << 20

func badMetadata(msg string) error {
	return &sso.Error{Status: sso.ErrInvalid.Status, Code: sso.ErrInvalid.Code, Msg: "metadata: " + msg}
}

// ParseMetadata reads the entity id, the HTTP-Redirect sign-in URL and the
// signing certificates of an identity provider's metadata. The document's
// own signature is not checked: get it from the provider over https.
func (p Protocol) ParseMetadata(document []byte) (*sso.ProviderMetadata, error) {
	if len(document) > maxMetadata {
		return nil, badMetadata("the document is too large")
	}
	var m types.EntityDescriptor
	if err := xml.Unmarshal(document, &m); err != nil {
		return nil, badMetadata("not an EntityDescriptor document")
	}
	if m.EntityID == "" || m.IDPSSODescriptor == nil {
		return nil, badMetadata("it does not describe an identity provider")
	}
	out := &sso.ProviderMetadata{EntityID: strings.TrimSpace(m.EntityID)}
	for _, s := range m.IDPSSODescriptor.SingleSignOnServices {
		if s.Binding == saml2.BindingHttpRedirect {
			out.SSOURL = strings.TrimSpace(s.Location)
			break
		}
	}
	if out.SSOURL == "" {
		return nil, badMetadata("it has no sign-in URL with the HTTP-Redirect binding")
	}
	var pems strings.Builder
	for _, k := range m.IDPSSODescriptor.KeyDescriptors {
		if k.Use == "encryption" {
			continue
		}
		for _, c := range k.KeyInfo.X509Data.X509Certificates {
			cert, err := sso.ParseCertificate(c.Data)
			if err != nil {
				return nil, err
			}
			_ = pem.Encode(&pems, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
		}
	}
	if pems.Len() == 0 {
		return nil, badMetadata("it has no signing certificate")
	}
	out.Certificate = strings.TrimSpace(pems.String())
	return out, nil
}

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
	certs, err := sso.ParseCertificates(c.IdPCertificate)
	if err != nil {
		return nil, err
	}
	out.IdentityProviderSSOURL = c.IdPSSOURL
	out.IdentityProviderIssuer = c.IdPEntityID
	out.IDPCertificateStore = &dsig.MemoryX509CertificateStore{Roots: certs}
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
	attrs, all := map[string]string{}, map[string][]string{}
	for name, a := range info.Values {
		for i, v := range a.Values {
			if i == 0 {
				attrs[name] = v.Value
			}
			all[name] = append(all[name], v.Value)
		}
	}
	out := &sso.Assertion{ID: info.Assertions[0].ID, Subject: info.NameID, Email: sso.EmailFrom(info.NameID, attrs), Name: sso.NameFrom(attrs), Attributes: all}
	out.Expires = s.Clock.Now().Add(maxAge)
	if cond := info.Assertions[0].Conditions; cond != nil && cond.NotOnOrAfter != "" {
		if t, err := time.Parse(time.RFC3339, cond.NotOnOrAfter); err == nil {
			out.Expires = t
		}
	}
	if out.Email == "" && !p.EmailOptional {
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
