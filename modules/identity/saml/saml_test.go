package saml

import (
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso"
)

const (
	idp      = "https://idp.example/acme"
	acs      = "https://console.example/api/auth/sso/acme/acs"
	entityID = "https://console.example/sso/acme"
)

var sp = sso.ServiceProvider{EntityID: entityID, ACSURL: acs}

// response is a SAML answer of the provider, its assertion signed with ks.
func response(t *testing.T, ks dsig.X509KeyStore, issuer, audience, email string, notAfter time.Time) string {
	t.Helper()
	now := time.Now().UTC()
	f := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	doc := etree.NewDocument()
	r := doc.CreateElement("samlp:Response")
	r.CreateAttr("xmlns:samlp", "urn:oasis:names:tc:SAML:2.0:protocol")
	r.CreateAttr("xmlns:saml", "urn:oasis:names:tc:SAML:2.0:assertion")
	r.CreateAttr("ID", "_r1")
	r.CreateAttr("Version", "2.0")
	r.CreateAttr("IssueInstant", f(now))
	r.CreateAttr("Destination", acs)
	r.CreateElement("saml:Issuer").SetText(issuer)
	r.CreateElement("samlp:Status").CreateElement("samlp:StatusCode").CreateAttr("Value", "urn:oasis:names:tc:SAML:2.0:status:Success")

	a := etree.NewElement("saml:Assertion")
	a.CreateAttr("xmlns:saml", "urn:oasis:names:tc:SAML:2.0:assertion")
	a.CreateAttr("ID", "_a1")
	a.CreateAttr("Version", "2.0")
	a.CreateAttr("IssueInstant", f(now))
	a.CreateElement("saml:Issuer").SetText(issuer)
	sub := a.CreateElement("saml:Subject")
	n := sub.CreateElement("saml:NameID")
	n.CreateAttr("Format", "urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress")
	n.SetText(email)
	sc := sub.CreateElement("saml:SubjectConfirmation")
	sc.CreateAttr("Method", "urn:oasis:names:tc:SAML:2.0:cm:bearer")
	scd := sc.CreateElement("saml:SubjectConfirmationData")
	scd.CreateAttr("NotOnOrAfter", f(notAfter))
	scd.CreateAttr("Recipient", acs)
	cond := a.CreateElement("saml:Conditions")
	cond.CreateAttr("NotBefore", f(now.Add(-time.Minute)))
	cond.CreateAttr("NotOnOrAfter", f(notAfter))
	cond.CreateElement("saml:AudienceRestriction").CreateElement("saml:Audience").SetText(audience)
	as := a.CreateElement("saml:AuthnStatement")
	as.CreateAttr("AuthnInstant", f(now))
	as.CreateAttr("SessionIndex", "s1")
	as.CreateElement("saml:AuthnContext").CreateElement("saml:AuthnContextClassRef").SetText("urn:oasis:names:tc:SAML:2.0:ac:classes:Password")
	attr := a.CreateElement("saml:AttributeStatement").CreateElement("saml:Attribute")
	attr.CreateAttr("Name", "displayName")
	attr.CreateElement("saml:AttributeValue").SetText("Ana Lima")

	ctx := dsig.NewDefaultSigningContext(ks)
	ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	signed, err := ctx.SignEnveloped(a)
	if err != nil {
		t.Fatal(err)
	}
	r.AddChild(signed)
	b, err := doc.WriteToBytes()
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func connection(t *testing.T, ks dsig.X509KeyStore) *sso.Connection {
	_, cert, err := ks.GetKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return &sso.Connection{OrgID: "o1", IdPEntityID: idp, IdPSSOURL: "https://idp.example/sso",
		IdPCertificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))}
}

func TestAnswersAreTakenOnlyWhenSignedByTheProviderForThisService(t *testing.T) {
	ks := dsig.RandomKeyStoreForTest()
	c := connection(t, ks)
	later := time.Now().Add(5 * time.Minute)
	p := Protocol{}

	got, err := p.Assertion(c, sp, response(t, ks, idp, entityID, "Ana@Acme.com", later))
	if err != nil || got.ID != "_a1" || got.Subject != "Ana@Acme.com" || got.Email != "ana@acme.com" || got.Name != "Ana Lima" || got.Expires.Unix() != later.Unix() {
		t.Fatalf("%+v %v", got, err)
	}
	cases := map[string]string{
		"another key":      response(t, dsig.RandomKeyStoreForTest(), idp, entityID, "ana@acme.com", later),
		"another issuer":   response(t, ks, "https://evil.example", entityID, "ana@acme.com", later),
		"another audience": response(t, ks, idp, "https://other.example", "ana@acme.com", later),
		"expired":          response(t, ks, idp, entityID, "ana@acme.com", time.Now().Add(-time.Minute)),
		"no e-mail":        response(t, ks, idp, entityID, "00u1", later),
		"garbage":          base64.StdEncoding.EncodeToString([]byte("<x/>")),
		"empty":            "",
		"oversized":        strings.Repeat("A", 300<<10),
	}
	for name, r := range cases {
		if _, err := p.Assertion(c, sp, r); !errors.Is(err, sso.ErrRejected) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Tampered after signing.
	raw, _ := base64.StdEncoding.DecodeString(response(t, ks, idp, entityID, "ana@acme.com", later))
	evil := base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(raw), "ana@acme.com", "ceo@acme.com", 1)))
	if _, err := p.Assertion(c, sp, evil); !errors.Is(err, sso.ErrRejected) {
		t.Errorf("tampered: %v", err)
	}
}

func TestSignInRequestsAndMetadata(t *testing.T) {
	c := connection(t, dsig.RandomKeyStoreForTest())
	u, err := Protocol{}.AuthURL(c, sp, "relay-1")
	if err != nil || !strings.HasPrefix(u, "https://idp.example/sso?") || !strings.Contains(u, "SAMLRequest=") || !strings.Contains(u, "RelayState=relay-1") {
		t.Fatal(u, err)
	}
	m, err := Protocol{}.Metadata(sp)
	if err != nil || !strings.Contains(string(m), entityID) || !strings.Contains(string(m), acs) {
		t.Fatalf("%s %v", m, err)
	}
}

func TestProviderMetadata(t *testing.T) {
	cert := func() (dsig.X509KeyStore, string) {
		ks := dsig.RandomKeyStoreForTest()
		_, der, _ := ks.GetKeyPair()
		return ks, base64.StdEncoding.EncodeToString(der)
	}
	oldKey, oldCert := cert()
	newKey, newCert := cert()
	_, encCert := cert()
	key := func(use, c string) string {
		return `<KeyDescriptor use="` + use + `"><ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><ds:X509Data><ds:X509Certificate>` + c + `</ds:X509Certificate></ds:X509Data></ds:KeyInfo></KeyDescriptor>`
	}
	doc := func(keys, services string) []byte {
		return []byte(`<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="` + idp + `"><IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">` + keys + services + `</IDPSSODescriptor></EntityDescriptor>`)
	}
	redirect := `<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="https://idp.example/post"/><SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example/sso"/>`

	m, err := Protocol{}.ParseMetadata(doc(key("signing", oldCert)+key("encryption", encCert)+key("signing", newCert), redirect))
	if err != nil || m.EntityID != idp || m.SSOURL != "https://idp.example/sso" || strings.Count(m.Certificate, "BEGIN CERTIFICATE") != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	// While the provider rotates, answers signed with either key are good.
	c := &sso.Connection{OrgID: "o1", IdPEntityID: m.EntityID, IdPSSOURL: m.SSOURL, IdPCertificate: m.Certificate}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(5 * time.Minute)
	for name, ks := range map[string]dsig.X509KeyStore{"old": oldKey, "new": newKey} {
		if _, err := (Protocol{}).Assertion(c, sp, response(t, ks, idp, entityID, "ana@acme.com", later)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := (Protocol{}).Assertion(c, sp, response(t, dsig.RandomKeyStoreForTest(), idp, entityID, "ana@acme.com", later)); !errors.Is(err, sso.ErrRejected) {
		t.Errorf("another key: %v", err)
	}
	for name, d := range map[string][]byte{
		"no certificate": doc(key("encryption", encCert), redirect),
		"no redirect":    doc(key("signing", oldCert), ""),
		"not xml":        []byte("https://idp.example/metadata"),
		"a service":      []byte(`<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="x"><SPSSODescriptor/></EntityDescriptor>`),
	} {
		if _, err := (Protocol{}).ParseMetadata(d); !errors.Is(err, sso.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAttributesAndOptionalEmail(t *testing.T) {
	ks := dsig.RandomKeyStoreForTest()
	c := connection(t, ks)
	r := response(t, ks, idp, entityID, "00u1", time.Now().Add(time.Minute))
	got, err := Protocol{EmailOptional: true}.Assertion(c, sp, r)
	if err != nil || got.Subject != "00u1" || got.Email != "" || len(got.Attributes["displayName"]) != 1 || got.Attributes["displayName"][0] != "Ana Lima" {
		t.Fatalf("%+v %v", got, err)
	}
}
