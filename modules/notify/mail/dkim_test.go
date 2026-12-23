package mail

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"testing"
	"time"
)

// verifyDKIM checks the first DKIM-Signature of msg with pub, written from
// RFC 6376 apart from the signer: it is checked against RFC 8463's example
// first.
func verifyDKIM(t *testing.T, msg []byte, pub crypto.PublicKey) error {
	t.Helper()
	head, body, _ := bytes.Cut(msg, []byte("\r\n\r\n"))
	fields := headerFields(string(head))
	var sig *headerField
	for i := range fields {
		if strings.EqualFold(fields[i].name, "DKIM-Signature") {
			sig = &fields[i]
			break
		}
	}
	if sig == nil {
		return errors.New("no DKIM-Signature")
	}
	tags := map[string]string{}
	for _, kv := range strings.Split(sig.value, ";") {
		k, v, _ := strings.Cut(kv, "=")
		tags[strings.TrimSpace(k)] = regexp.MustCompile(`\s+`).ReplaceAllString(v, "")
	}
	bh := sha256.Sum256(RelaxedBody(body))
	if base64.StdEncoding.EncodeToString(bh[:]) != tags["bh"] {
		return errors.New("body hash differs")
	}
	var canon strings.Builder
	used := map[int]bool{}
	for _, name := range strings.Split(tags["h"], ":") {
		name = strings.TrimSpace(name)
		for i := len(fields) - 1; i >= 0; i-- {
			if !used[i] && &fields[i] != sig && strings.EqualFold(fields[i].name, name) {
				used[i] = true
				canon.WriteString(relaxedHeader(fields[i].name, fields[i].value))
				break
			}
		}
	}
	unsigned := regexp.MustCompile(`(^|;)(\s*b=)[^;]*`).ReplaceAllString(sig.value, "$1$2")
	canon.WriteString(strings.TrimSuffix(relaxedHeader(sig.name, unsigned), "\r\n"))
	digest := sha256.Sum256([]byte(canon.String()))
	b, err := base64.StdEncoding.DecodeString(tags["b"])
	if err != nil {
		return err
	}
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], b)
	case ed25519.PublicKey:
		if !ed25519.Verify(k, digest[:], b) {
			return errors.New("ed25519 signature differs")
		}
		return nil
	}
	return errors.New("unknown key")
}

// RFC 8463, appendix A: the Ed25519 example.
func TestDKIMVerifierMatchesRFC8463(t *testing.T) {
	pub, _ := base64.StdEncoding.DecodeString("11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=")
	msg := strings.ReplaceAll(`DKIM-Signature: v=1; a=ed25519-sha256; c=relaxed/relaxed;
 d=football.example.com; i=@football.example.com;
 q=dns/txt; s=brisbane; t=1528637909; h=from : to :
 subject : date : message-id : from : subject : date;
 bh=2jUSOH9NhtVGCQWNr9BrIAPreKQjO6Sn7XIkfJVOzv8=;
 b=/gCrinpcQOoIfuHNQIbq4pgh9kyIK3AQUdt9OdqQehSwhEIug4D11BusFa3bT3FY5OsU7ZbnKELq+eXdp1Q1Dw==
From: Joe SixPack <joe@football.example.com>
To: Suzie Q <suzie@shopping.example.net>
Subject: Is dinner ready?
Date: Fri, 11 Jul 2003 21:00:37 -0700 (PDT)
Message-ID: <20030712040037.46341.5F8J@football.example.com>

Hi.

We lost the game.  Are you hungry yet?

Joe.
`, "\n", "\r\n")
	if err := verifyDKIM(t, []byte(msg), ed25519.PublicKey(pub)); err != nil {
		t.Fatal(err)
	}
	if err := verifyDKIM(t, []byte(strings.Replace(msg, "hungry", "Hungry", 1)), ed25519.PublicKey(pub)); err == nil {
		t.Fatal("a changed body verified")
	}
}

func TestDKIMSignsRenderedMessages(t *testing.T) {
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ep, ek, _ := ed25519.GenerateKey(rand.Reader)
	from := &mail.Address{Name: "Acme Cloud", Address: "alerts@acme.example"}
	e := Email{To: "ops@client.example", Subject: "Disco  em 91%", Text: "Olá,\n\ntrailing   \n\n\n", HTML: "<p>Olá</p>", Unsubscribe: "https://acme.example/u/1", ID: "d-1"}
	for name, c := range map[string]struct {
		key crypto.Signer
		pub crypto.PublicKey
	}{"rsa": {rk, &rk.PublicKey}, "ed25519": {ek, ep}} {
		d := &DKIM{Domain: "acme.example", Selector: "berth", Key: c.key}
		signed, err := d.Sign(Render(from, e, time.Unix(1_800_000_000, 0)), time.Unix(1_800_000_000, 0))
		if err != nil {
			t.Fatal(name, err)
		}
		if err := verifyDKIM(t, signed, c.pub); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, signed)
		}
		if !bytes.Contains(signed, []byte("h=from:to:subject:date:message-id:mime-version:content-type:list-unsubscribe:list-unsubscribe-post;")) {
			t.Fatalf("%s: signed headers: %s", name, bytes.SplitN(signed, []byte("\r\n"), 2)[0])
		}
		// a relay that refolds headers and pads lines keeps it valid (relaxed)
		refolded := bytes.Replace(signed, []byte("\r\nSubject: "), []byte("\r\nSubject:\r\n\t "), 1)
		if err := verifyDKIM(t, refolded, c.pub); err != nil {
			t.Fatalf("%s refolded: %v", name, err)
		}
		tampered := bytes.Replace(signed, []byte("ops@client.example"), []byte("ops@other.example"), 1)
		if verifyDKIM(t, tampered, c.pub) == nil {
			t.Fatalf("%s: a changed To verified", name)
		}
	}
}

func TestDKIMRefusals(t *testing.T) {
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	_, ek, _ := ed25519.GenerateKey(rand.Reader)
	for _, d := range []DKIM{
		{Domain: "acme.example", Selector: "berth", Key: small},
		{Domain: "acme", Selector: "berth", Key: ek},
		{Domain: "acme.example", Selector: "be rth", Key: ek},
		{Domain: "acme.example\r\nBcc: x@y.z", Selector: "berth", Key: ek},
	} {
		if _, err := d.Sign([]byte("From: a@b.c\r\n\r\nhi\r\n"), time.Now()); !errors.Is(err, ErrDKIM) {
			t.Fatalf("%+v: %v", d, err)
		}
		e := Email{To: "a@b.example", Subject: "s", Text: "t", DKIM: &d}
		if !errors.Is(e.Check(), ErrDKIM) {
			t.Fatalf("Check %+v", d)
		}
	}
	if _, err := (&DKIM{Domain: "acme.example", Selector: "s", Key: ek}).Sign([]byte("To: a@b.c\r\n\r\nhi\r\n"), time.Now()); !errors.Is(err, ErrDKIM) {
		t.Fatal("signed without From")
	}
}

func TestDKIMRecord(t *testing.T) {
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	rec, err := DKIMRecord(&rk.PublicKey)
	if err != nil || !strings.HasPrefix(rec, "v=DKIM1; k=rsa; p=") {
		t.Fatal(rec, err)
	}
	der, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(rec, "v=DKIM1; k=rsa; p="))
	if k, err := x509.ParsePKIXPublicKey(der); err != nil || !k.(*rsa.PublicKey).Equal(&rk.PublicKey) {
		t.Fatal("the record does not hold the key", err)
	}
}

func TestRelaxedBody(t *testing.T) {
	for in, want := range map[string]string{
		"":                        "",
		"\r\n\r\n":                "",
		"a  b \t\r\nc":            "a b\r\nc\r\n",
		" x\r\n\r\n\r\n":          " x\r\n",
		"Hi.\r\n\r\nJoe.\r\n\r\n": "Hi.\r\n\r\nJoe.\r\n",
	} {
		if got := string(RelaxedBody([]byte(in))); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
