package webhooks

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Remembering records inbound webhook ids for replay protection. Store
// implements it (MemoryStore, sqlstore), so ids survive restarts and are
// shared across replicas when the app passes its SQL store.
type Remembering interface {
	Remember(ctx context.Context, key string, expires, now time.Time) (bool, error)
}

// VerifyOption tunes VerifyStandard and VerifyHMAC.
type VerifyOption func(*verifyOptions)

type verifyOptions struct {
	tolerance time.Duration
	seen      Remembering
	maxBody   int
	now       func() time.Time
	secrets   []string
	idHeader  string
}

// Tolerance is how far an inbound webhook-timestamp may be from now
// (default 5 minutes). Ids are remembered for twice as long.
func Tolerance(d time.Duration) VerifyOption { return func(o *verifyOptions) { o.tolerance = d } }

// RememberIn keeps seen webhook ids in r (default: memory of this process).
func RememberIn(r Remembering) VerifyOption { return func(o *verifyOptions) { o.seen = r } }

// MaxBody refuses larger bodies with 413 (default 1 MiB).
func MaxBody(n int) VerifyOption { return func(o *verifyOptions) { o.maxBody = n } }

// VerifyClock replaces time.Now (tests).
func VerifyClock(now func() time.Time) VerifyOption { return func(o *verifyOptions) { o.now = now } }

// AlsoSecrets accepts signatures made with more secrets, while the sender
// rotates.
func AlsoSecrets(secrets ...string) VerifyOption {
	return func(o *verifyOptions) { o.secrets = append(o.secrets, secrets...) }
}

// ReplayHeader names the header with the delivery id that VerifyHMAC
// remembers (for instance X-GitHub-Delivery); without it VerifyHMAC has no
// replay protection, as the scheme signs no timestamp.
func ReplayHeader(name string) VerifyOption { return func(o *verifyOptions) { o.idHeader = name } }

func verifyOpts(opts []VerifyOption) verifyOptions {
	o := verifyOptions{tolerance: signature.DefaultTolerance, maxBody: 1 << 20, now: time.Now}
	for _, fn := range opts {
		fn(&o)
	}
	if o.seen == nil {
		o.seen = NewMemoryStore()
	}
	return o
}

// scope keeps ids of different senders apart in a shared store.
func scope(kind string, secrets [][]byte) string {
	h := sha256.New()
	for _, s := range secrets {
		h.Write(s)
	}
	return kind + ":" + hex.EncodeToString(h.Sum(nil)[:8]) + ":"
}

func remember(c *nitro.Ctx, o *verifyOptions, key string, now time.Time) error {
	if key == "" || len(key) > 256 || !utf8.ValidString(key) {
		return ErrSignatureInvalid
	}
	fresh, err := o.seen.Remember(c.Context(), key, now.Add(2*o.tolerance), now)
	if err != nil {
		return err
	}
	if !fresh {
		return ErrReplayed
	}
	return nil
}

// VerifyStandard is a middleware that accepts only Standard Webhooks
// signed with secret (whsec_…): signature over id.timestamp.body compared in
// constant time, timestamp within Tolerance, and each webhook-id accepted
// once (409 WEBHOOK_REPLAYED after). It panics on a malformed secret.
//
//	app.Post("/hooks/partner", h, webhooks.VerifyStandard(os.Getenv("PARTNER_SECRET")))
func VerifyStandard(secret string, opts ...VerifyOption) nitro.Handler {
	o := verifyOpts(opts)
	var keys [][]byte
	for _, s := range append([]string{secret}, o.secrets...) {
		k, err := signature.ParseSecret(s)
		if err != nil {
			panic("webhooks: VerifyStandard: " + err.Error())
		}
		keys = append(keys, k)
	}
	prefix := scope("std", keys)
	return func(c *nitro.Ctx) error {
		body := c.Body()
		if len(body) > o.maxBody {
			return ErrPayloadTooLarge
		}
		now := o.now()
		if err := signature.Verify(keys, func(k string) string { return c.Header(k) }, body, o.tolerance, now); err != nil {
			return ErrSignatureInvalid
		}
		return remember(c, &o, prefix+c.Header("webhook-id"), now)
	}
}

// VerifyStandardKey is VerifyStandard for senders that sign with Ed25519
// (v1a): publicKey is their whpk_… key (AlsoSecrets adds more public keys).
// It panics on a malformed key.
func VerifyStandardKey(publicKey string, opts ...VerifyOption) nitro.Handler {
	o := verifyOpts(opts)
	var keys []ed25519.PublicKey
	var raw [][]byte
	for _, s := range append([]string{publicKey}, o.secrets...) {
		k, err := signature.ParsePublicKey(s)
		if err != nil {
			panic("webhooks: VerifyStandardKey: " + err.Error())
		}
		keys, raw = append(keys, k), append(raw, k)
	}
	prefix := scope("v1a", raw)
	return func(c *nitro.Ctx) error {
		body := c.Body()
		if len(body) > o.maxBody {
			return ErrPayloadTooLarge
		}
		now := o.now()
		if err := signature.VerifyEd25519(keys, func(k string) string { return c.Header(k) }, body, o.tolerance, now); err != nil {
			return ErrSignatureInvalid
		}
		return remember(c, &o, prefix+c.Header("webhook-id"), now)
	}
}

// VerifyHMAC is a middleware for providers that sign the raw body with
// HMAC-SHA256 in one header, hex or base64 encoded after a prefix:
//
//	app.Post("/hooks/github", h, webhooks.VerifyHMAC("X-Hub-Signature-256", "sha256=", secret,
//	    webhooks.ReplayHeader("X-GitHub-Delivery")))
//
// It panics on an empty header name or secret.
func VerifyHMAC(header, prefix, secret string, opts ...VerifyOption) nitro.Handler {
	o := verifyOpts(opts)
	if header == "" || secret == "" {
		panic("webhooks: VerifyHMAC needs a header name and a secret")
	}
	var keys [][]byte
	for _, s := range append([]string{secret}, o.secrets...) {
		keys = append(keys, []byte(s))
	}
	ids := scope("hmac", keys)
	return func(c *nitro.Ctx) error {
		body := c.Body()
		if len(body) > o.maxBody {
			return ErrPayloadTooLarge
		}
		got, ok := strings.CutPrefix(strings.TrimSpace(c.Header(header)), prefix)
		if !ok || got == "" || len(got) > 512 {
			return ErrSignatureInvalid
		}
		match := false
		for _, k := range keys {
			m := hmac.New(sha256.New, k)
			m.Write(body)
			sum := m.Sum(nil)
			// Both comparisons always run: no early exit on the encoding.
			h := hmac.Equal([]byte(strings.ToLower(got)), []byte(hex.EncodeToString(sum)))
			b := hmac.Equal([]byte(got), []byte(base64.StdEncoding.EncodeToString(sum)))
			match = match || h || b
		}
		if !match {
			return ErrSignatureInvalid
		}
		if o.idHeader == "" {
			return nil
		}
		return remember(c, &o, ids+c.Header(o.idHeader), o.now())
	}
}
