package signature

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

// Asymmetric signatures (Standard Webhooks "v1a"): the sender signs with an
// Ed25519 private key and publishes the public key, so receivers hold no
// secret and cannot forge messages.
const (
	// SigningKeyPrefix marks a private key: "whsk_" and the 64-byte key in base64.
	SigningKeyPrefix = "whsk_"
	// PublicKeyPrefix marks a public key: "whpk_" and the 32-byte key in base64.
	PublicKeyPrefix = "whpk_"
)

// NewSigningKey returns a random Ed25519 key pair as whsk_… and whpk_….
func NewSigningKey() (signingKey, publicKey string) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return SigningKeyPrefix + base64.StdEncoding.EncodeToString(priv), PublicKeyPrefix + base64.StdEncoding.EncodeToString(pub)
}

// ParseSigningKey reads a whsk_… private key.
func ParseSigningKey(s string) (ed25519.PrivateKey, error) {
	rest, ok := strings.CutPrefix(s, SigningKeyPrefix)
	k, err := base64.StdEncoding.DecodeString(rest)
	if !ok || err != nil || len(k) != ed25519.PrivateKeySize {
		return nil, ErrInvalidSecret
	}
	return ed25519.PrivateKey(k), nil
}

// ParsePublicKey reads a whpk_… public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	rest, ok := strings.CutPrefix(s, PublicKeyPrefix)
	k, err := base64.StdEncoding.DecodeString(rest)
	if !ok || err != nil || len(k) != ed25519.PublicKeySize {
		return nil, ErrInvalidSecret
	}
	return ed25519.PublicKey(k), nil
}

// PublicKeyOf returns the whpk_… public key of a signing key.
func PublicKeyOf(k ed25519.PrivateKey) string {
	return PublicKeyPrefix + base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
}

func signedContent(id string, ts int64, body []byte) []byte {
	b := make([]byte, 0, len(id)+len(body)+24)
	b = append(b, id...)
	b = append(b, '.')
	b = strconv.AppendInt(b, ts, 10)
	b = append(b, '.')
	return append(b, body...)
}

// SignEd25519 returns the "v1a,<base64>" signature of a message.
func SignEd25519(k ed25519.PrivateKey, id string, ts time.Time, body []byte) string {
	return "v1a," + base64.StdEncoding.EncodeToString(ed25519.Sign(k, signedContent(id, ts.Unix(), body)))
}

// VerifyEd25519 is Verify for v1a signatures: any one of keys may have
// signed it.
func VerifyEd25519(keys []ed25519.PublicKey, get func(string) string, body []byte, tolerance time.Duration, now time.Time) error {
	return verify(get, tolerance, now, "v1a", func(id string, ts int64, sig []byte) bool {
		if len(sig) != ed25519.SignatureSize {
			return false
		}
		msg := signedContent(id, ts, body)
		for _, k := range keys {
			if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, msg, sig) {
				return true
			}
		}
		return false
	})
}
