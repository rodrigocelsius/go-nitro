package webpush_test

import (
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
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/webpush/v3"
)

var b64 = base64.RawURLEncoding

// browser is the user agent side: its keys and the decryption of RFC 8291.
type browser struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T) *browser {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return &browser{key: k, auth: auth}
}

func (b *browser) subscription(endpoint string) string {
	raw, _ := json.Marshal(map[string]any{"endpoint": endpoint, "keys": map[string]string{
		"p256dh": b64.EncodeToString(b.key.PublicKey().Bytes()), "auth": b64.EncodeToString(b.auth)}})
	return string(raw)
}

func (b *browser) decrypt(t *testing.T, body []byte) []byte {
	salt, rs, idlen := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	asPub, ct := body[21:21+idlen], body[21+idlen:]
	if rs != 4096 || idlen != 65 {
		t.Fatalf("header rs=%d idlen=%d", rs, idlen)
	}
	as, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := b.key.ECDH(as)
	prkKey, _ := hkdf.Extract(sha256.New, secret, b.auth)
	ikm, _ := hkdf.Expand(sha256.New, prkKey, "WebPush: info\x00"+string(b.key.PublicKey().Bytes())+string(asPub), 32)
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatal("no last-record delimiter")
	}
	return plain[:len(plain)-1]
}

func verifyVAPID(t *testing.T, header, origin string) {
	t.Helper()
	tPart, kPart, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	if !ok {
		t.Fatalf("header %q", header)
	}
	pub, _ := b64.DecodeString(kPart)
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pub)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tPart, ".")
	sig, _ := b64.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("VAPID signature invalid")
	}
	claims, _ := b64.DecodeString(parts[1])
	var c map[string]any
	_ = json.Unmarshal(claims, &c)
	if c["aud"] != origin || c["sub"] != "mailto:ops@example.com" {
		t.Fatalf("claims %v", c)
	}
}

func TestPushEndToEnd(t *testing.T) {
	priv, pub, err := webpush.GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	br := newBrowser(t)
	var got []byte
	status := 201
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") != "86400" {
			w.WriteHeader(400)
			return
		}
		verifyVAPID(t, r.Header.Get("Authorization"), "http://"+r.Host)
		body, _ := io.ReadAll(r.Body)
		got = br.decrypt(t, body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	s, err := webpush.New(webpush.Config{PrivateKey: priv, Subject: "mailto:ops@example.com", Development: true})
	if err != nil {
		t.Fatal(err)
	}
	if s.PublicKey() != pub {
		t.Fatal("public key")
	}
	sub := br.subscription(srv.URL + "/push/abc")
	if err := s.ValidateToken(sub); err != nil {
		t.Fatal(err)
	}
	m := &notify.Message{Notification: &notify.Notification{ID: "ntf_1", Type: "msg.new"}, Title: "Hi", Body: "There", URL: "https://app.example.com/m/1"}
	if err := s.Push(context.Background(), sub, m); err != nil {
		t.Fatal(err)
	}
	var p map[string]string
	if json.Unmarshal(got, &p) != nil || p["title"] != "Hi" || p["body"] != "There" || p["notification_id"] != "ntf_1" {
		t.Fatalf("payload %s", got)
	}
	big := *m
	big.Body = strings.Repeat("x", 10000)
	if err := s.Push(context.Background(), sub, &big); err != nil || len(got) > 4096-17 {
		t.Fatalf("big payload %v %d", err, len(got))
	}
	for st, check := range map[int]func(error) bool{
		410: func(e error) bool { return errors.Is(e, notify.ErrDeviceGone) },
		404: func(e error) bool { return errors.Is(e, notify.ErrDeviceGone) },
		503: func(e error) bool { return e != nil && !notify.IsPermanent(e) },
		403: notify.IsPermanent,
	} {
		status = st
		if err := s.Push(context.Background(), sub, m); !check(err) || err != nil && strings.Contains(err.Error(), "/push/abc") {
			t.Errorf("%d: %v", st, err)
		}
	}
}

func TestValidation(t *testing.T) {
	priv, _, _ := webpush.GenerateKeys()
	s, err := webpush.New(webpush.Config{PrivateKey: priv, Subject: "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	br := newBrowser(t)
	if err := s.ValidateToken(br.subscription("https://fcm.googleapis.com/fcm/send/abc")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		br.subscription("https://evil.example.com/push"),
		br.subscription("http://fcm.googleapis.com/fcm/send/abc"),
		br.subscription("https://127.0.0.1/push"),
		`{"endpoint":"https://fcm.googleapis.com/x","keys":{"p256dh":"AAAA","auth":"AAAAAAAAAAAAAAAAAAAAAA"}}`,
		`not json`,
	} {
		if s.ValidateToken(bad) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, cfg := range []webpush.Config{{PrivateKey: "x", Subject: "mailto:a@b.c"}, {PrivateKey: priv, Subject: "ops@example.com"}} {
		if _, err := webpush.New(cfg); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
}
