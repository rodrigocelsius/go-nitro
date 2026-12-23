// Package otp implements TOTP (RFC 6238, HMAC-SHA1, 6 digits, 30-second
// steps) and recovery codes. It is storage-free: callers keep the secret
// and the last accepted step, and reject steps not above it (anti-replay).
package otp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- TOTP is HMAC-SHA1 (RFC 6238); authenticator apps expect it
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"net/url"
	"strings"
	"time"
)

const (
	// Digits of a code.
	Digits = 6
	// Period of a step.
	Period = 30 * time.Second
	// Skew is the number of steps accepted before and after the current one.
	Skew = 1
	// SecretSize is the size of generated secrets (160 bits, RFC 4226).
	SecretSize = 20
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random secret.
func NewSecret() ([]byte, error) {
	s := make([]byte, SecretSize)
	if _, err := rand.Read(s); err != nil {
		return nil, err
	}
	return s, nil
}

// EncodeSecret returns the base32 form users type into authenticator apps.
func EncodeSecret(secret []byte) string { return b32.EncodeToString(secret) }

// DecodeSecret parses EncodeSecret's output (spaces and case ignored).
func DecodeSecret(s string) ([]byte, error) {
	s = strings.ToUpper(strings.ReplaceAll(strings.TrimRight(s, "="), " ", ""))
	b, err := b32.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, errors.New("otp: invalid secret")
	}
	return b, nil
}

// URI is the otpauth:// URI for QR codes (Key URI Format).
func URI(secret []byte, issuer, account string) string {
	label := url.PathEscape(account)
	if issuer != "" {
		label = url.PathEscape(issuer) + ":" + label
	}
	q := url.Values{}
	q.Set("secret", EncodeSecret(secret))
	if issuer != "" {
		q.Set("issuer", issuer)
	}
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// Step returns the time step of t.
func Step(t time.Time) int64 { return t.Unix() / int64(Period/time.Second) }

// Code returns the code of secret at step (HOTP, RFC 4226).
func Code(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step)) // #nosec G115 -- step is Unix time / 30, never negative
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	out := make([]byte, Digits)
	for i := Digits - 1; i >= 0; i-- {
		out[i] = byte('0' + v%10)
		v /= 10
	}
	return string(out)
}

// NormalizeCode strips spaces and dashes; ok is false unless 6 digits remain.
func NormalizeCode(code string) (string, bool) {
	code = strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code))
	if len(code) != Digits {
		return "", false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return "", false
		}
	}
	return code, true
}

// Verify checks code at t within ±Skew steps and returns the matching step.
// Steps not above lastStep are refused, so a code works once; store the
// returned step atomically (compare-and-set) before trusting it.
func Verify(secret []byte, code string, t time.Time, lastStep int64) (int64, bool) {
	code, ok := NormalizeCode(code)
	if !ok || len(secret) == 0 {
		return 0, false
	}
	now := Step(t)
	var match int64
	found := 0
	for s := now - Skew; s <= now+Skew; s++ {
		// Compare every candidate: the time taken does not reveal which step matched.
		eq := subtle.ConstantTimeCompare([]byte(Code(secret, s)), []byte(code))
		if eq == 1 && s > lastStep && found == 0 {
			match, found = s, 1
		}
	}
	return match, found == 1
}

// Recovery codes: 10 characters of Crockford base32 shown as xxxxx-xxxxx
// (50 bits). Normalization folds case and the look-alikes i/l → 1, o → 0.
const recoveryAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

// NewRecoveryCodes returns n random codes.
func NewRecoveryCodes(n int) ([]string, error) {
	out := make([]string, 0, n)
	buf := make([]byte, 10)
	for range n {
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		var b strings.Builder
		for i, x := range buf {
			if i == 5 {
				b.WriteByte('-')
			}
			b.WriteByte(recoveryAlphabet[x&31])
		}
		out = append(out, b.String())
	}
	return out, nil
}

// NormalizeRecoveryCode returns the canonical xxxxx-xxxxx form, or false.
func NormalizeRecoveryCode(code string) (string, bool) {
	var b strings.Builder
	n := 0
	for _, r := range strings.ToLower(code) {
		switch r {
		case ' ', '-', '\t':
			continue
		case 'i', 'l':
			r = '1'
		case 'o':
			r = '0'
		}
		if r > 127 || !strings.ContainsRune(recoveryAlphabet, r) {
			return "", false
		}
		if n == 5 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
		n++
		if n > 10 {
			return "", false
		}
	}
	if n != 10 {
		return "", false
	}
	return b.String(), true
}
