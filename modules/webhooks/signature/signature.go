// Package signature signs and verifies webhooks in the Standard Webhooks
// format (https://www.standardwebhooks.com), with no dependencies: use it
// alone to verify webhooks you receive.
//
//	secret, _ := signature.ParseSecret("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
//	err := signature.Verify([][]byte{secret}, r.Header.Get, body, 5*time.Minute, time.Now())
//
// The signed content is "id.timestamp.body"; "v1" is HMAC-SHA256 of it,
// base64-encoded. The webhook-signature header may carry several
// space-separated signatures (secret rotation); one valid "v1" is enough.
package signature

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Header names.
const (
	HeaderID        = "webhook-id"
	HeaderTimestamp = "webhook-timestamp"
	HeaderSignature = "webhook-signature"
)

// SecretPrefix marks a base64-encoded secret.
const SecretPrefix = "whsec_"

// DefaultTolerance is how far the timestamp may be from now.
const DefaultTolerance = 5 * time.Minute

// Limits that keep hostile headers cheap to reject.
const (
	maxIDLen        = 256
	maxSignatureLen = 4096
	maxSignatures   = 16
)

var (
	ErrMissingHeaders = errors.New("signature: missing webhook headers")
	ErrTimestamp      = errors.New("signature: timestamp outside the tolerance")
	ErrNoMatch        = errors.New("signature: no matching signature")
	ErrInvalidSecret  = errors.New("signature: invalid secret")
)

// NewSecret returns a random secret: "whsec_" and 24 bytes in base64.
func NewSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return SecretPrefix + base64.StdEncoding.EncodeToString(b)
}

// ParseSecret reads a "whsec_…" secret (base64) or, without the prefix, uses
// the string's bytes as the key.
func ParseSecret(s string) ([]byte, error) {
	rest, ok := strings.CutPrefix(s, SecretPrefix)
	if !ok {
		if s == "" {
			return nil, ErrInvalidSecret
		}
		return []byte(s), nil
	}
	k, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(k) == 0 {
		return nil, ErrInvalidSecret
	}
	return k, nil
}

func mac(secret []byte, id string, ts int64, body []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(id))
	h.Write([]byte{'.'})
	h.Write([]byte(strconv.FormatInt(ts, 10)))
	h.Write([]byte{'.'})
	h.Write(body)
	return h.Sum(nil)
}

// Sign returns the "v1,<base64>" signature of a message.
func Sign(secret []byte, id string, ts time.Time, body []byte) string {
	return "v1," + base64.StdEncoding.EncodeToString(mac(secret, id, ts.Unix(), body))
}

// SignatureHeader is the webhook-signature value for every secret (space separated).
func SignatureHeader(secrets [][]byte, id string, ts time.Time, body []byte) string {
	parts := make([]string, 0, len(secrets))
	for _, s := range secrets {
		parts = append(parts, Sign(s, id, ts, body))
	}
	return strings.Join(parts, " ")
}

// Verify checks a received webhook: get reads a header (http.Header.Get,
// or a framework's), tolerance bounds the timestamp's distance from now (0
// means DefaultTolerance). Any one of secrets may have signed it.
func Verify(secrets [][]byte, get func(string) string, body []byte, tolerance time.Duration, now time.Time) error {
	return verify(get, tolerance, now, "v1", func(id string, ts int64, got []byte) bool {
		for _, s := range secrets {
			if len(s) > 0 && hmac.Equal(got, mac(s, id, ts, body)) {
				return true
			}
		}
		return false
	})
}

// verify checks the headers and the timestamp, then calls match with each
// decoded signature of version.
func verify(get func(string) string, tolerance time.Duration, now time.Time, version string, match func(id string, ts int64, sig []byte) bool) error {
	id, tsRaw, sigs := get(HeaderID), get(HeaderTimestamp), get(HeaderSignature)
	if id == "" || tsRaw == "" || sigs == "" || len(id) > maxIDLen || len(sigs) > maxSignatureLen {
		return ErrMissingHeaders
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil || len(tsRaw) > 12 {
		return ErrTimestamp
	}
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	if d := now.Unix() - ts; d > int64(tolerance/time.Second) || -d > int64(tolerance/time.Second) {
		return ErrTimestamp
	}
	for i, sig := range strings.Fields(sigs) {
		if i >= maxSignatures {
			break
		}
		v, value, ok := strings.Cut(sig, ",")
		if !ok || v != version {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			continue
		}
		if match(id, ts, got) {
			return nil
		}
	}
	return ErrNoMatch
}
