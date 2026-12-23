// Package webpush pushes to browsers with the Web Push protocol (RFC 8030),
// encrypted per RFC 8291 (aes128gcm) and identified with VAPID (RFC 8292),
// as a notify.PushSender for devices of kind "webpush":
//
//	priv, pub, _ := webpush.GenerateKeys() // once; keep priv secret
//	push, _ := webpush.New(webpush.Config{PrivateKey: priv, Subject: "mailto:ops@example.com"})
//	n, _ := notify.New(cfg, notify.WithPush(push), …)
//
// The browser subscribes with the public key (GET /notifications/devices/config)
// and registers the subscription JSON as the device token. Subscriptions
// the push service answers 404 or 410 for are removed.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
)

// Kind of the devices this sender serves.
const Kind = "webpush"

// Config of the application server.
type Config struct {
	// PrivateKey is the VAPID key: a P-256 scalar, base64url (GenerateKeys).
	PrivateKey string `env:"WEBPUSH_VAPID_PRIVATE_KEY"`
	// Subject is a contact for the push service: mailto: or https: URL.
	Subject string `env:"WEBPUSH_SUBJECT"`
	// TTL is how long the push service keeps an undelivered message
	// (default 24h).
	TTL time.Duration
	// Development accepts any endpoint host, http:// and private
	// addresses (a local fake push service). Never in production.
	Development bool
	HTTPClient  *http.Client
}

// Sender implements notify.PushSender.
type Sender struct {
	cfg    Config
	key    *ecdsa.PrivateKey
	public string // uncompressed point, base64url
	http   *http.Client
	safe   safehttp.Options
	now    func() time.Time
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func unb64(s string) ([]byte, error) {
	s = strings.TrimRight(s, "=")
	if strings.ContainsAny(s, "+/") {
		return base64.RawStdEncoding.DecodeString(s)
	}
	return base64.RawURLEncoding.DecodeString(s)
}

// GenerateKeys returns a new VAPID key pair, base64url.
func GenerateKeys() (private, public string, err error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return b64(k.Bytes()), b64(k.PublicKey().Bytes()), nil
}

// New validates cfg.
func New(cfg Config) (*Sender, error) {
	raw, err := unb64(cfg.PrivateKey)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("webpush: PrivateKey (WEBPUSH_VAPID_PRIVATE_KEY) must be a base64url P-256 key (webpush.GenerateKeys)")
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, fmt.Errorf("webpush: PrivateKey: %w", err)
	}
	if !strings.HasPrefix(cfg.Subject, "mailto:") && !strings.HasPrefix(cfg.Subject, "https://") {
		return nil, errors.New("webpush: Subject (WEBPUSH_SUBJECT) must be a mailto: or https: URL")
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 24 * time.Hour
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	s := &Sender{cfg: cfg, key: key, public: b64(pub), now: time.Now,
		safe: safehttp.Options{Timeout: 15 * time.Second, AllowHTTP: cfg.Development, AllowPrivate: cfg.Development}}
	s.http = cfg.HTTPClient
	if s.http == nil {
		s.http = safehttp.Client(s.safe)
	}
	return s, nil
}

func (*Sender) Kind() string { return Kind }

// PublicKey is the VAPID public key browsers subscribe with
// (applicationServerKey).
func (s *Sender) PublicKey() string { return s.public }

// Subscription is what PushManager.subscribe() returns (toJSON()).
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// pushHosts are the browsers' push services.
var pushHosts = []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com", ".notify.windows.com", ".push.apple.com"}

func knownHost(h string) bool {
	for _, p := range pushHosts {
		if h == p || strings.HasPrefix(p, ".") && strings.HasSuffix(h, p) {
			return true
		}
	}
	return false
}

func (s *Sender) parse(token string) (*Subscription, *ecdh.PublicKey, []byte, error) {
	var sub Subscription
	if err := json.Unmarshal([]byte(token), &sub); err != nil {
		return nil, nil, nil, errors.New("not a push subscription JSON")
	}
	u, err := safehttp.ValidateURL(sub.Endpoint, s.safe)
	if err != nil {
		return nil, nil, nil, err
	}
	if !s.cfg.Development && (u.Scheme != "https" || !knownHost(u.Hostname())) {
		return nil, nil, nil, errors.New("endpoint is not a known push service")
	}
	p, err := unb64(sub.Keys.P256dh)
	if err != nil {
		return nil, nil, nil, errors.New("keys.p256dh: not base64url")
	}
	ua, err := ecdh.P256().NewPublicKey(p)
	if err != nil {
		return nil, nil, nil, errors.New("keys.p256dh: not a P-256 point")
	}
	auth, err := unb64(sub.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return nil, nil, nil, errors.New("keys.auth: 16 bytes, base64url")
	}
	return &sub, ua, auth, nil
}

// ValidateToken checks a subscription JSON.
func (s *Sender) ValidateToken(token string) error {
	_, _, _, err := s.parse(token)
	return err
}

// recordSize of the single aes128gcm record.
const recordSize = 4096

// maxPayload fits one record: rs − 16 (tag) − 1 (delimiter).
const maxPayload = recordSize - 17

// encrypt implements RFC 8291 with the given ephemeral key and salt.
func encrypt(plain []byte, ua *ecdh.PublicKey, auth []byte, as *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	secret, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPub := as.PublicKey().Bytes()
	prkKey, err := hkdf.Extract(sha256.New, secret, auth)
	if err != nil {
		return nil, err
	}
	keyInfo := "WebPush: info\x00" + string(ua.Bytes()) + string(asPub)
	ikm, err := hkdf.Expand(sha256.New, prkKey, keyInfo, 32)
	if err != nil {
		return nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Write(salt)
	_ = binary.Write(&out, binary.BigEndian, uint32(recordSize))
	out.WriteByte(byte(len(asPub))) // #nosec G115 -- an uncompressed P-256 point: always 65 bytes
	out.Write(asPub)
	out.Write(gcm.Seal(nil, nonce, append(append([]byte{}, plain...), 0x02), nil))
	return out.Bytes(), nil
}

// vapid returns the Authorization header for endpoint's origin.
func (s *Sender) vapid(endpoint *url.URL) (string, error) {
	head := b64([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{"aud": endpoint.Scheme + "://" + endpoint.Host,
		"exp": s.now().Add(12 * time.Hour).Unix(), "sub": s.cfg.Subject})
	signing := head + "." + b64(claims)
	sum := sha256.Sum256([]byte(signing))
	r, ss, err := ecdsa.Sign(rand.Reader, s.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	ss.FillBytes(sig[32:])
	return "vapid t=" + signing + "." + b64(sig) + ", k=" + s.public, nil
}

// payload is what the service worker receives (event.data.json()).
type payload struct {
	Title          string `json:"title"`
	Body           string `json:"body"`
	URL            string `json:"url,omitempty"`
	NotificationID string `json:"notification_id"`
	Type           string `json:"type"`
}

// Push sends m to one subscription.
func (s *Sender) Push(ctx context.Context, token string, m *notify.Message) error {
	sub, ua, auth, err := s.parse(token)
	if err != nil {
		return fmt.Errorf("%w: %v", notify.ErrDeviceGone, err)
	}
	p := payload{Title: m.Title, Body: m.Body, URL: m.URL, NotificationID: m.Notification.ID, Type: m.Notification.Type}
	plain, _ := json.Marshal(p)
	for len(plain) > maxPayload && len(p.Body) > 0 {
		r := []rune(p.Body)
		p.Body = string(r[:len(r)/2])
		plain, _ = json.Marshal(p)
	}
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	body, err := encrypt(plain, ua, auth, as, salt)
	if err != nil {
		return notify.Permanent(err)
	}
	endpoint, _ := url.Parse(sub.Endpoint)
	authz, err := s.vapid(endpoint)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return notify.Permanent(err)
	}
	req.Header.Set("Authorization", authz)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(s.cfg.TTL.Seconds())))
	req.Header.Set("Urgency", "normal")
	resp, err := s.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the endpoint URL is a capability: keep it out of errors
		}
		if errors.Is(err, safehttp.ErrBlockedAddress) {
			return fmt.Errorf("%w: %v", notify.ErrDeviceGone, err)
		}
		return fmt.Errorf("webpush: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	err = fmt.Errorf("webpush: HTTP %d", resp.StatusCode)
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return fmt.Errorf("%w: %v", notify.ErrDeviceGone, err)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return err
	}
	return notify.Permanent(err)
}
