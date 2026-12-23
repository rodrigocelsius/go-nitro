package fcm_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/notify/fcm/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

func credentials(t *testing.T) ([]byte, *rsa.PublicKey) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	raw, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "demo-project", "private_key": pemKey,
		"client_email": "push@demo-project.iam.gserviceaccount.com", "token_uri": "https://evil.example.com/token"})
	return raw, &key.PublicKey
}

func TestPush(t *testing.T) {
	creds, pub := credentials(t)
	var tokens atomic.Int32
	var last map[string]any
	reply := func() (int, string) { return 200, `{"name":"projects/demo-project/messages/1"}` }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/token" {
			form, _ := url.ParseQuery(string(raw))
			parts := strings.Split(form.Get("assertion"), ".")
			sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
			sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
			if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) != nil || !strings.Contains(string(claims), "firebase.messaging") {
				w.WriteHeader(401)
				return
			}
			tokens.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"at-1","expires_in":3600}`))
			return
		}
		if r.URL.Path != "/v1/projects/demo-project/messages:send" || r.Header.Get("Authorization") != "Bearer at-1" {
			w.WriteHeader(403)
			return
		}
		last = nil
		_ = json.Unmarshal(raw, &last)
		st, body := reply()
		w.WriteHeader(st)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	s, err := fcm.New(fcm.Config{Credentials: creds, BaseURL: srv.URL, TokenURL: srv.URL + "/token"})
	if err != nil {
		t.Fatal(err)
	}
	m := &notify.Message{Notification: &notify.Notification{ID: "ntf_1", Type: "msg.new"}, Title: "Hi", Body: "There", URL: "https://app.example.com/m/1"}
	tok := strings.Repeat("a", 30) + ":APA91b"
	for range 2 {
		if err := s.Push(context.Background(), tok, m); err != nil {
			t.Fatal(err)
		}
	}
	msg := last["message"].(map[string]any)
	if tokens.Load() != 1 || msg["token"] != tok || msg["notification"].(map[string]any)["title"] != "Hi" ||
		msg["data"].(map[string]any)["url"] != "https://app.example.com/m/1" {
		t.Fatalf("tokens %d sent %v", tokens.Load(), last)
	}
	cases := map[string]func(error) bool{
		`{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`: func(e error) bool { return errors.Is(e, notify.ErrDeviceGone) },
		`{"error":{"status":"INVALID_ARGUMENT","message":"The registration token is not a valid FCM registration token"}}`: func(e error) bool {
			return errors.Is(e, notify.ErrDeviceGone)
		},
		`{"error":{"status":"INVALID_ARGUMENT","message":"bad payload"}}`: notify.IsPermanent,
		`{"error":{"status":"UNAVAILABLE"}}`:                              func(e error) bool { return e != nil && !notify.IsPermanent(e) },
	}
	statuses := map[string]int{}
	for body := range cases {
		statuses[body] = 400
		if strings.Contains(body, "NOT_FOUND") {
			statuses[body] = 404
		}
		if strings.Contains(body, "UNAVAILABLE") {
			statuses[body] = 503
		}
	}
	for body, check := range cases {
		reply = func() (int, string) { return statuses[body], body }
		if err := s.Push(context.Background(), tok, m); !check(err) {
			t.Errorf("%s: %v", body, err)
		}
	}
	if s.ValidateToken("short") == nil || s.ValidateToken(tok+" x") == nil || s.ValidateToken(tok) != nil {
		t.Fatal("token validation")
	}
	if _, err := fcm.New(fcm.Config{Credentials: []byte(`{"type":"authorized_user"}`)}); err == nil {
		t.Fatal("user credentials accepted")
	}
}
