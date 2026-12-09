package signature

import (
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Test vector of the Standard Webhooks specification.
const (
	specSecret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	specID     = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	specTS     = 1614265330
	specBody   = `{"test": 2432232314}`
	specSig    = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
)

func headers(id string, ts int64, sig string) func(string) string {
	h := http.Header{}
	h.Set(HeaderID, id)
	h.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	h.Set(HeaderSignature, sig)
	return h.Get
}

func TestSpecVector(t *testing.T) {
	k, err := ParseSecret(specSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := Sign(k, specID, time.Unix(specTS, 0), []byte(specBody)); got != specSig {
		t.Fatalf("Sign = %s, want %s", got, specSig)
	}
	now := time.Unix(specTS, 0)
	if err := Verify([][]byte{k}, headers(specID, specTS, specSig), []byte(specBody), 0, now); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	// Several signatures, unknown versions and garbage are skipped.
	multi := "v1a,abc v2,xyz v1,!!! " + specSig
	if err := Verify([][]byte{k}, headers(specID, specTS, multi), []byte(specBody), 0, now); err != nil {
		t.Fatalf("multi: %v", err)
	}
}

func TestVerifyFailures(t *testing.T) {
	k, _ := ParseSecret(specSecret)
	other, _ := ParseSecret(NewSecret())
	now := time.Unix(specTS, 0)
	body := []byte(specBody)
	cases := map[string]struct {
		secrets [][]byte
		get     func(string) string
		body    []byte
		now     time.Time
		want    error
	}{
		"wrong secret":    {[][]byte{other}, headers(specID, specTS, specSig), body, now, ErrNoMatch},
		"tampered body":   {[][]byte{k}, headers(specID, specTS, specSig), []byte(`{"test": 1}`), now, ErrNoMatch},
		"other id":        {[][]byte{k}, headers("msg_other", specTS, specSig), body, now, ErrNoMatch},
		"other timestamp": {[][]byte{k}, headers(specID, specTS+1, specSig), body, now.Add(time.Second), ErrNoMatch},
		"too old":         {[][]byte{k}, headers(specID, specTS, specSig), body, now.Add(5*time.Minute + time.Second), ErrTimestamp},
		"from the future": {[][]byte{k}, headers(specID, specTS, specSig), body, now.Add(-5*time.Minute - time.Second), ErrTimestamp},
		"no headers":      {[][]byte{k}, http.Header{}.Get, body, now, ErrMissingHeaders},
		"bad timestamp": {[][]byte{k}, func(n string) string {
			return map[string]string{HeaderID: specID, HeaderTimestamp: "1e9", HeaderSignature: specSig}[n]
		}, body, now, ErrTimestamp},
		"no secrets":        {nil, headers(specID, specTS, specSig), body, now, ErrNoMatch},
		"empty secret":      {[][]byte{{}}, headers(specID, specTS, specSig), body, now, ErrNoMatch},
		"signature too big": {[][]byte{k}, headers(specID, specTS, strings.Repeat("v1,a ", 1000)+specSig), body, now, ErrMissingHeaders},
		"truncated sig":     {[][]byte{k}, headers(specID, specTS, specSig[:20]), body, now, ErrNoMatch},
	}
	for name, c := range cases {
		if err := Verify(c.secrets, c.get, c.body, 0, c.now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// Past the 16th signature nothing is read.
	if err := Verify([][]byte{k}, headers(specID, specTS, strings.Repeat("v1,AAAA ", 16)+specSig), body, 0, now); !errors.Is(err, ErrNoMatch) {
		t.Errorf("17th signature: %v", err)
	}
	// A tolerance widens the window.
	if err := Verify([][]byte{k}, headers(specID, specTS, specSig), body, time.Hour, now.Add(30*time.Minute)); err != nil {
		t.Errorf("tolerance: %v", err)
	}
}

func TestRotation(t *testing.T) {
	oldK, _ := ParseSecret(NewSecret())
	newK, _ := ParseSecret(NewSecret())
	now := time.Now()
	body := []byte(`{"a":1}`)
	h := SignatureHeader([][]byte{newK, oldK}, "msg_1", now, body)
	if len(strings.Fields(h)) != 2 {
		t.Fatalf("header %q", h)
	}
	for _, k := range [][]byte{oldK, newK} {
		if err := Verify([][]byte{k}, headers("msg_1", now.Unix(), h), body, 0, now); err != nil {
			t.Fatalf("receiver with one of the secrets: %v", err)
		}
	}
}

func TestSecrets(t *testing.T) {
	s := NewSecret()
	k, err := ParseSecret(s)
	if err != nil || len(k) != 24 || !strings.HasPrefix(s, SecretPrefix) || s == NewSecret() {
		t.Fatalf("NewSecret %q: %v %d", s, err, len(k))
	}
	if k, err := ParseSecret("plain"); err != nil || string(k) != "plain" {
		t.Fatalf("raw: %q %v", k, err)
	}
	for _, bad := range []string{"", "whsec_", "whsec_!!"} {
		if _, err := ParseSecret(bad); !errors.Is(err, ErrInvalidSecret) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func FuzzVerify(f *testing.F) {
	f.Add(specID, strconv.Itoa(specTS), specSig, []byte(specBody))
	f.Add("", "", "", []byte{})
	f.Add("x", "-1", "v1,", []byte("x"))
	k, _ := ParseSecret(specSecret)
	f.Fuzz(func(t *testing.T, id, ts, sig string, body []byte) {
		get := func(n string) string {
			return map[string]string{HeaderID: id, HeaderTimestamp: ts, HeaderSignature: sig}[n]
		}
		if Verify([][]byte{k}, get, body, 0, time.Unix(specTS, 0)) != nil {
			return
		}
		// Accepted: some v1 value must decode to the HMAC of this message.
		want := mac(k, id, mustInt(ts), body)
		for _, f := range strings.Fields(sig) {
			if v, ok := strings.CutPrefix(f, "v1,"); ok {
				if got, err := base64.StdEncoding.DecodeString(v); err == nil && hmac.Equal(got, want) {
					return
				}
			}
		}
		t.Fatalf("accepted a forged signature %q", sig)
	})
}

func mustInt(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
