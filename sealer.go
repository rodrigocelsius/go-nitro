package nitro

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// Sealer encrypts small secrets kept in the database (TOTP seeds, API keys of
// third parties) with AES-256-GCM. The key is derived from a master secret by
// HKDF-SHA256 with a salt and a purpose, so each use gets its own key and a
// database leak alone reveals nothing.
//
//	s, err := nitro.NewSealer(os.Getenv("IDENTITY_SECRET"), "myapp", "myapp:totp")
//	sealed, err := s.Seal([]byte(seed)) // base64, safe for a text column
//	seed, err := s.Open(sealed)
//
// To rotate the master secret, Open with a Sealer of the old secret and Seal
// with one of the new (re-encrypt every stored value).
type Sealer struct{ aead cipher.AEAD }

// ErrSealedValue is returned when a value does not open (wrong secret, purpose or tampering).
var ErrSealedValue = errors.New("nitro: sealed value does not open")

// NewSealer derives the key for purpose from secret (at least 32 bytes).
func NewSealer(secret, salt, purpose string) (*Sealer, error) {
	if len(secret) < 32 {
		return nil, errors.New("nitro: sealer secret too short (minimum 32 bytes)")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), []byte(salt), purpose, 32)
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
	return &Sealer{aead: aead}, nil
}

// Seal returns nonce+ciphertext in unpadded standard base64.
func (s *Sealer) Seal(plain []byte) (string, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, plain, nil)), nil
}

// Open reverses Seal.
func (s *Sealer) Open(sealed string) ([]byte, error) {
	b, err := base64.RawStdEncoding.DecodeString(sealed)
	n := s.aead.NonceSize()
	if err != nil || len(b) < n {
		return nil, ErrSealedValue
	}
	out, err := s.aead.Open(nil, b[:n], b[n:], nil)
	if err != nil {
		return nil, ErrSealedValue
	}
	return out, nil
}
