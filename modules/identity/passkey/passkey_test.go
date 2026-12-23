package passkey_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/identity/passkey/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var (
	ctx = context.Background()
	b64 = base64.RawURLEncoding
)

const (
	origin = "https://app.test"
	pw     = "correct horse battery"
)

// Authenticator data flags (WebAuthn §6.1).
const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40
)

// authenticator is a software authenticator holding one P-256 credential:
// it answers navigator.credentials.create and .get as a browser would.
type authenticator struct {
	t       *testing.T
	key     *ecdsa.PrivateKey
	id      []byte
	user    []byte
	counter uint32
	flags   byte

	// Knobs for attacks.
	origin string
	rpID   string
}

func newAuthenticator(t *testing.T) *authenticator {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{t: t, key: key, id: id, flags: flagUP | flagUV | flagBE | flagBS, origin: origin, rpID: "app.test"}
}

type publicKeyOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
		RP        struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"rp"`
		User struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
		Exclude          []struct{ ID string } `json:"excludeCredentials"`
		Allow            []struct{ ID string } `json:"allowCredentials"`
		UserVerification string                `json:"userVerification"`
		Attestation      string                `json:"attestation"`
		Selection        struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
	} `json:"publicKey"`
}

func parseOptions(t *testing.T, raw []byte) publicKeyOptions {
	t.Helper()
	var o publicKeyOptions
	if err := json.Unmarshal(raw, &o); err != nil || o.PublicKey.Challenge == "" {
		t.Fatalf("options %s: %v", raw, err)
	}
	return o
}

func (a *authenticator) clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": a.origin, "crossOrigin": false})
	return b
}

func (a *authenticator) authData(flags byte) []byte {
	rp := sha256.Sum256([]byte(a.rpID))
	out := append([]byte{}, rp[:]...)
	out = append(out, flags)
	return binary.BigEndian.AppendUint32(out, a.counter)
}

// cbor helpers: just what a "none" attestation needs.
func cborHead(major byte, n int) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	default:
		return []byte{major<<5 | 25, byte(n >> 8), byte(n)}
	}
}

func cborBytes(b []byte) []byte { return append(cborHead(2, len(b)), b...) }
func cborText(s string) []byte  { return append(cborHead(3, len(s)), s...) }

func (a *authenticator) coseKey() []byte {
	pub, err := a.key.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		a.t.Fatal(err)
	}
	x, y := pub[1:33], pub[33:]
	out := []byte{0xA5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21}
	out = append(out, cborBytes(x)...)
	out = append(out, 0x22)
	return append(out, cborBytes(y)...)
}

// create answers registration options.
func (a *authenticator) create(options []byte) []byte {
	o := parseOptions(a.t, options)
	user, err := b64.DecodeString(o.PublicKey.User.ID)
	if err != nil {
		a.t.Fatalf("user.id: %v", err)
	}
	a.user = user
	ad := a.authData(a.flags | flagAT)
	ad = append(ad, make([]byte, 16)...) // AAGUID
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(a.id)))
	ad = append(ad, a.id...)
	ad = append(ad, a.coseKey()...)
	att := []byte{0xA3}
	att = append(att, cborText("fmt")...)
	att = append(att, cborText("none")...)
	att = append(att, cborText("attStmt")...)
	att = append(att, 0xA0)
	att = append(att, cborText("authData")...)
	att = append(att, cborBytes(ad)...)
	return a.credential(map[string]any{
		"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", o.PublicKey.Challenge)),
		"attestationObject": b64.EncodeToString(att),
		"transports":        []string{"internal"},
	})
}

// get answers sign-in options.
func (a *authenticator) get(options []byte) []byte {
	o := parseOptions(a.t, options)
	return a.sign(o.PublicKey.Challenge, a.key)
}

func (a *authenticator) sign(challenge string, key *ecdsa.PrivateKey) []byte {
	cd := a.clientData("webauthn.get", challenge)
	ad := a.authData(a.flags)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	return a.credential(map[string]any{
		"clientDataJSON":    b64.EncodeToString(cd),
		"authenticatorData": b64.EncodeToString(ad),
		"signature":         b64.EncodeToString(sig),
		"userHandle":        b64.EncodeToString(a.user),
	})
}

func (a *authenticator) credential(response map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"authenticatorAttachment": "platform", "response": response, "clientExtensionResults": map[string]any{},
	})
	return b
}

type kit struct {
	*identitytest.Kit
	p *identity.Principal
	a *identity.Account
}

func newKit(t *testing.T) *kit {
	t.Helper()
	cfg := identity.Config{AppURL: origin, AppName: "Nitro"}
	k := identitytest.New(t, cfg, identity.WithPasskeys(passkey.MustNew(passkey.FromIdentity(cfg))))
	m := identity.Meta{IP: "203.0.113.7", UserAgent: "test"}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw, Name: "Ana"}, m); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)); err != nil {
		t.Fatal(err)
	}
	cr, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, m)
	if err != nil {
		t.Fatal(err)
	}
	p, err := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	return &kit{Kit: k, p: p, a: cr.Account}
}

var meta = identity.Meta{IP: "203.0.113.7", UserAgent: "test"}

func (k *kit) register(t *testing.T, a *authenticator) (*identity.Passkey, error) {
	t.Helper()
	pc, err := k.ID.BeginPasskeyRegistration(ctx, k.p)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	return k.ID.FinishPasskeyRegistration(ctx, k.p, pc.Ceremony, "Phone", a.create(pc.Options), meta)
}

func (k *kit) login(t *testing.T, answer func(options []byte) []byte) (*identity.Credentials, error) {
	t.Helper()
	pc, err := k.ID.BeginPasskeyLogin(ctx)
	if err != nil {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	return k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: answer(pc.Options)}, meta)
}

func TestRegisterAndSignIn(t *testing.T) {
	k := newKit(t)
	pc, err := k.ID.BeginPasskeyRegistration(ctx, k.p)
	if err != nil {
		t.Fatal(err)
	}
	o := parseOptions(t, pc.Options).PublicKey
	if o.RP.ID != "app.test" || o.RP.Name != "Nitro" || o.User.ID != b64.EncodeToString([]byte(k.a.ID)) ||
		o.User.Name != "ana@example.com" || o.User.DisplayName != "Ana" || o.Attestation != "none" ||
		o.Selection.ResidentKey != "required" || o.Selection.UserVerification != "required" || len(o.Exclude) != 0 {
		t.Fatalf("creation options: %s", pc.Options)
	}
	a := newAuthenticator(t)
	pk, err := k.ID.FinishPasskeyRegistration(ctx, k.p, pc.Ceremony, "Phone", a.create(pc.Options), meta)
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration: %v", err)
	}
	if pk.CredentialID != b64.EncodeToString(a.id) || !pk.Synced || pk.Name != "Phone" {
		t.Fatalf("passkey: %+v", pk)
	}
	// The next registration excludes it.
	pc, _ = k.ID.BeginPasskeyRegistration(ctx, k.p)
	if ex := parseOptions(t, pc.Options).PublicKey.Exclude; len(ex) != 1 || ex[0].ID != pk.CredentialID {
		t.Fatalf("excludeCredentials: %s", pc.Options)
	}

	lc, err := k.ID.BeginPasskeyLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lo := parseOptions(t, lc.Options).PublicKey
	if lo.RPID != "app.test" || lo.UserVerification != "required" || len(lo.Allow) != 0 {
		t.Fatalf("request options: %s", lc.Options)
	}
	cr, err := k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: lc.Ceremony, Response: a.get(lc.Options)}, meta)
	if err != nil {
		t.Fatalf("LoginPasskey: %v", err)
	}
	if cr.Account.ID != k.a.ID || len(cr.Session.AMR) != 1 || cr.Session.AMR[0] != identity.AMRPasskey {
		t.Fatalf("session: %+v", cr.Session)
	}
	// Synced passkeys keep a zero counter: signing in again is fine.
	if _, err := k.login(t, a.get); err != nil {
		t.Fatalf("second sign-in: %v", err)
	}
}

func TestSignInAttacks(t *testing.T) {
	k := newKit(t)
	a := newAuthenticator(t)
	if _, err := k.register(t, a); err != nil {
		t.Fatal(err)
	}
	invalid := func(name string, answer func([]byte) []byte) {
		t.Helper()
		if _, err := k.login(t, answer); !errors.Is(err, identity.ErrPasskeyInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	with := func(fn func(*authenticator)) func([]byte) []byte {
		return func(o []byte) []byte {
			c := *a
			fn(&c)
			return c.get(o)
		}
	}
	invalid("phishing origin", with(func(c *authenticator) { c.origin = "https://app.test.evil.example" }))
	invalid("other RP ID", with(func(c *authenticator) { c.rpID = "evil.test" }))
	invalid("no user verification", with(func(c *authenticator) { c.flags &^= flagUV }))
	invalid("no user presence", with(func(c *authenticator) { c.flags &^= flagUP }))
	invalid("backup eligibility flipped", with(func(c *authenticator) { c.flags &^= flagBE | flagBS }))
	invalid("forged key", func(o []byte) []byte {
		other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return a.sign(parseOptions(t, o).PublicKey.Challenge, other)
	})
	invalid("challenge of another ceremony", func([]byte) []byte {
		other, _ := k.ID.BeginPasskeyLogin(ctx)
		return a.get(other.Options)
	})
	invalid("tampered signature", func(o []byte) []byte {
		var m map[string]any
		_ = json.Unmarshal(a.get(o), &m)
		r := m["response"].(map[string]any)
		sig, _ := b64.DecodeString(r["signature"].(string))
		sig[len(sig)-1] ^= 1
		r["signature"] = b64.EncodeToString(sig)
		b, _ := json.Marshal(m)
		return b
	})
	invalid("garbage", func([]byte) []byte { return []byte(`{"id":"x"}`) })

	// A captured response cannot be replayed with a new ceremony either.
	var captured []byte
	if _, err := k.login(t, func(o []byte) []byte { captured = a.get(o); return captured }); err != nil {
		t.Fatal(err)
	}
	invalid("replayed response", func([]byte) []byte { return captured })
}

func TestCounterDetectsClones(t *testing.T) {
	k := newKit(t)
	a := newAuthenticator(t)
	a.flags = flagUP | flagUV // a security key: not synced, real counter
	a.counter = 1
	pk, err := k.register(t, a)
	if err != nil || pk.Synced {
		t.Fatalf("register: %+v %v", pk, err)
	}
	a.counter = 5
	if _, err := k.login(t, a.get); err != nil {
		t.Fatal(err)
	}
	clone := *a // same key, stale counter
	if _, err := k.login(t, clone.get); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("cloned authenticator: %v", err)
	}
	a.counter = 6
	if _, err := k.login(t, a.get); err != nil {
		t.Fatalf("genuine authenticator: %v", err)
	}
}

func TestRegistrationAttacks(t *testing.T) {
	k := newKit(t)
	invalid := func(name string, fn func(*authenticator)) {
		t.Helper()
		a := newAuthenticator(t)
		fn(a)
		if _, err := k.register(t, a); !errors.Is(err, identity.ErrPasskeyInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	invalid("phishing origin", func(a *authenticator) { a.origin = "https://evil.test" })
	invalid("other RP ID", func(a *authenticator) { a.rpID = "evil.test" })
	invalid("no user verification", func(a *authenticator) { a.flags &^= flagUV })

	// The same authenticator twice.
	a := newAuthenticator(t)
	if _, err := k.register(t, a); err != nil {
		t.Fatal(err)
	}
	if _, err := k.register(t, a); !errors.Is(err, identity.ErrPasskeyExists) {
		t.Fatalf("registered twice: %v", err)
	}
	// An assertion is not an attestation.
	pc, _ := k.ID.BeginPasskeyRegistration(ctx, k.p)
	if _, err := k.ID.FinishPasskeyRegistration(ctx, k.p, pc.Ceremony, "", a.sign(parseOptions(t, pc.Options).PublicKey.Challenge, a.key), meta); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("assertion as attestation: %v", err)
	}
}

func TestHTTPSignIn(t *testing.T) {
	cfg := identity.Config{AppURL: "http://localhost:3000", Development: true}
	k := identitytest.New(t, cfg, identity.WithPasskeys(passkey.MustNew(passkey.FromIdentity(cfg))))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	c := identitytest.NewClient(t, identitytest.Serve(t, app))
	c.Headers["Sec-Fetch-Site"] = "same-origin"
	if r := c.Do("POST", "/auth/register", map[string]any{"email": "ana@example.com", "password": pw}); r.Status != 202 {
		t.Fatalf("register: %d %s", r.Status, r.Raw)
	}
	k.ID.Flush()
	c.Do("POST", "/auth/verify-email", map[string]any{"token": k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)})
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}); r.Status != 200 {
		t.Fatalf("login: %d %s", r.Status, r.Raw)
	}
	a := newAuthenticator(t)
	a.origin, a.rpID = "http://localhost:3000", "localhost"
	options := func(r *identitytest.Response) []byte {
		b, _ := json.Marshal(r.Body["options"])
		return b
	}
	r := c.Do("POST", "/auth/passkeys/begin", nil)
	var cred any
	_ = json.Unmarshal(a.create(options(r)), &cred)
	if r := c.Do("POST", "/auth/passkeys", map[string]any{"ceremony": r.Str("ceremony"), "credential": cred, "name": "Laptop"}); r.Status != 201 {
		t.Fatalf("add passkey: %d %s", r.Status, r.Raw)
	}

	c2 := identitytest.NewClient(t, c.Base)
	r = c2.Do("POST", "/auth/login/passkey/begin", nil)
	_ = json.Unmarshal(a.get(options(r)), &cred)
	r = c2.Do("POST", "/auth/login/passkey/finish", map[string]any{"ceremony": r.Str("ceremony"), "credential": cred})
	if r.Status != 200 || r.Str("access_token") == "" || r.Str("refresh_token") == "" {
		t.Fatalf("passkey sign-in: %d %s", r.Status, r.Raw)
	}
}

func TestConfig(t *testing.T) {
	c := passkey.FromIdentity(identity.Config{AppURL: "https://app.example.com:8443/x", TrustedOrigins: []string{"https://www.example.com/"}})
	if c.RPID != "app.example.com" || c.RPDisplayName != "nitro-identity" ||
		strings.Join(c.RPOrigins, ",") != "https://app.example.com:8443,https://www.example.com" {
		t.Fatalf("FromIdentity = %+v", c)
	}
	if c := passkey.FromIdentity(identity.Config{Issuer: "acme"}); c.RPDisplayName != "acme" || c.RPID != "" {
		t.Fatalf("FromIdentity without AppURL = %+v", c)
	}
	if _, err := passkey.New(passkey.Config{}); err == nil {
		t.Fatal("New without RPID")
	}
	if _, err := passkey.New(passkey.Config{RPID: "example.com", RPOrigins: []string{"https://example.com"}, Attachment: "usb"}); err == nil {
		t.Fatal("bad Attachment")
	}
	for _, att := range []string{"", "platform", "cross-platform"} {
		if _, err := passkey.New(passkey.Config{RPID: "example.com", RPOrigins: []string{"https://example.com"}, Attachment: att}); err != nil {
			t.Fatalf("Attachment %q: %v", att, err)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("MustNew did not panic")
		}
	}()
	passkey.MustNew(passkey.Config{})
}
