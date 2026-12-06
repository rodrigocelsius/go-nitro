package identity

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// randomToken returns 256 random bits, base64url without padding (43 chars).
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("identity: crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashSecret is the at-rest form of a token: hex SHA-256. The secrets are 256
// random bits, so an unsalted fast hash is enough: a leaked table cannot be
// replayed and the preimage cannot be brute-forced.
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func equalHash(a, b string) bool {
	return a != "" && len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// validTokenShape rejects input that cannot be a token before any lookup.
func validTokenShape(s string) bool {
	if len(s) != 43 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// sessionToken joins a session id and its secret: "<sid>.<secret>". The id
// selects the row; the secret is compared against its hash.
func sessionToken(sid, secret string) string { return sid + "." + secret }

func splitSessionToken(tok string) (sid, secret string, ok bool) {
	if len(tok) > 128 {
		return "", "", false
	}
	sid, secret, ok = strings.Cut(tok, ".")
	if !ok || sid == "" || len(sid) > 64 || !validTokenShape(secret) {
		return "", "", false
	}
	return sid, secret, true
}

// deriveKey derives a purpose-bound key from the master secret.
func deriveKey(master, purpose string, n int) []byte {
	k, err := hkdf.Key(sha256.New, []byte(master), nil, "nitro-identity:"+purpose, n)
	if err != nil {
		panic("identity: hkdf: " + err.Error())
	}
	return k
}
