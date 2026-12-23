package notify

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// sealer encrypts chat URLs (and, in N4, device tokens) at rest: AES-256-GCM with a key derived
// (HKDF-SHA256) from Config.Secret and the row id as associated data,
// so a sealed value copied to another row does not open.
type sealer struct{ aead cipher.AEAD }

const sealPrefix = "v1."

var errSealed = errors.New("notify: cannot open a sealed value (was NOTIFY_SECRET changed?)")

func newSealer(secret string) (*sealer, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "nitro-notify:sealed", 32)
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

// sealData seals a Sensitive notification's data: a JSON string, so the
// column keeps holding JSON. "notification:" + its id is the associated
// data (no other sealed value of notify opens in its place).
func (s *sealer) sealData(raw []byte, id string) []byte {
	out, _ := json.Marshal(s.seal(string(raw), "notification:"+id))
	return out
}

// openData returns the data of nt, opening it when its type is Sensitive.
func (n *Notify) openData(nt *Notification) error {
	t, ok := n.types.Get(nt.Type)
	if !ok || !t.Sensitive {
		return nil
	}
	var sealed string
	if err := json.Unmarshal(nt.Data, &sealed); err != nil {
		return errSealed
	}
	plain, err := n.sealer.open(sealed, "notification:"+nt.ID)
	if err != nil {
		return err
	}
	nt.Data = json.RawMessage(plain)
	return nil
}
