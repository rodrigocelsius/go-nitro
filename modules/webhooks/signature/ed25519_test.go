package signature_test

import (
	"crypto/ed25519"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
)

type ed25519Key = ed25519.PublicKey

func TestEd25519(t *testing.T) {
	sk, pk := signature.NewSigningKey()
	if !strings.HasPrefix(sk, "whsk_") || !strings.HasPrefix(pk, "whpk_") {
		t.Fatalf("keys %q %q", sk, pk)
	}
	priv, err := signature.ParseSigningKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := signature.ParsePublicKey(pk)
	if err != nil || signature.PublicKeyOf(priv) != pk {
		t.Fatalf("public key: %v", err)
	}
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"type":"invoice.paid"}`)
	secret, _ := signature.ParseSecret(signature.NewSecret())
	h := http.Header{}
	h.Set(signature.HeaderID, "msg_1")
	h.Set(signature.HeaderTimestamp, "1700000000")
	// Both kinds in one header: each verifier takes its own version.
	h.Set(signature.HeaderSignature, signature.Sign(secret, "msg_1", now, body)+" "+signature.SignEd25519(priv, "msg_1", now, body))
	if err := signature.VerifyEd25519(append([]ed25519Key{}, pub), h.Get, body, 0, now); err != nil {
		t.Fatalf("v1a: %v", err)
	}
	if err := signature.Verify([][]byte{secret}, h.Get, body, 0, now); err != nil {
		t.Fatalf("v1 next to v1a: %v", err)
	}
	_, other := signature.NewSigningKey()
	otherPub, _ := signature.ParsePublicKey(other)
	if err := signature.VerifyEd25519([]ed25519Key{otherPub}, h.Get, body, 0, now); err != signature.ErrNoMatch {
		t.Fatalf("other key: %v", err)
	}
	if err := signature.VerifyEd25519([]ed25519Key{pub}, h.Get, []byte(`{}`), 0, now); err != signature.ErrNoMatch {
		t.Fatalf("tampered: %v", err)
	}
	if err := signature.VerifyEd25519([]ed25519Key{pub}, h.Get, body, 0, now.Add(time.Hour)); err != signature.ErrTimestamp {
		t.Fatalf("old: %v", err)
	}
	// An HMAC signature is not taken as v1a, and the reverse.
	h.Set(signature.HeaderSignature, signature.Sign(secret, "msg_1", now, body))
	if err := signature.VerifyEd25519([]ed25519Key{pub}, h.Get, body, 0, now); err != signature.ErrNoMatch {
		t.Fatalf("v1 as v1a: %v", err)
	}
	for _, bad := range []string{"", "whsk_", "whsk_AAAA", pk, "whsec_" + sk[5:]} {
		if _, err := signature.ParseSigningKey(bad); err == nil {
			t.Errorf("ParseSigningKey(%q) accepted", bad)
		}
	}
	for _, bad := range []string{"", "whpk_", "whpk_AAAA", sk} {
		if _, err := signature.ParsePublicKey(bad); err == nil {
			t.Errorf("ParsePublicKey(%q) accepted", bad)
		}
	}
}

func FuzzVerifyEd25519(f *testing.F) {
	_, pk := signature.NewSigningKey()
	pub, _ := signature.ParsePublicKey(pk)
	f.Add("msg_1", "1700000000", "v1a,AAAA", []byte("{}"))
	f.Add("msg_1", "1700000000", "v1a,"+strings.Repeat("A", 88), []byte("{}"))
	f.Fuzz(func(t *testing.T, id, ts, sig string, body []byte) {
		h := http.Header{}
		h.Set(signature.HeaderID, id)
		h.Set(signature.HeaderTimestamp, ts)
		h.Set(signature.HeaderSignature, sig)
		if signature.VerifyEd25519([]ed25519Key{pub}, h.Get, body, 0, time.Unix(1_700_000_000, 0)) == nil {
			t.Fatal("forged signature accepted")
		}
	})
}
