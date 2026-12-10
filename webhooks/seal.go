package webhooks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// sealer encrypts endpoint secrets at rest: AES-256-GCM with a key derived
// (HKDF-SHA256) from Config.Secret and the endpoint id as associated data,
// so a sealed value copied to another endpoint does not open.
type sealer struct{ aead cipher.AEAD }

const sealPrefix = "v1."

var errSealed = errors.New("webhooks: cannot open a sealed secret (was WEBHOOKS_SECRET changed?)")

func newSealer(secret string) (*sealer, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "nitro-webhooks:endpoint-secret", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead}, nil
}

func (s *sealer) seal(plain, aad string) string {
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce)
	out := s.aead.Seal(nonce, nonce, []byte(plain), []byte(aad))
	return sealPrefix + base64.RawURLEncoding.EncodeToString(out)
}

func (s *sealer) open(sealed, aad string) (string, error) {
	rest, ok := strings.CutPrefix(sealed, sealPrefix)
	if !ok || strings.ContainsAny(rest, "\r\n") { // one sealed value, one form
		return "", errSealed
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(b) < s.aead.NonceSize() {
		return "", errSealed
	}
	n := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, b[:n], b[n:], []byte(aad))
	if err != nil {
		return "", errSealed
	}
	return string(plain), nil
}
