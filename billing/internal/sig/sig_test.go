package sig

import (
	"strings"
	"testing"
	"time"
)

func TestSignVerify(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	h := Sign(body, "s3cret", now)
	if !Verify(body, h, "s3cret", now, 0) || !Verify(body, h, "s3cret", now.Add(4*time.Minute), 0) {
		t.Fatal("valid signature refused")
	}
	other := Sign(body, "other", now)
	rotated := h + "," + strings.Split(other, ",")[1]
	for name, c := range map[string]struct {
		body           string
		header, secret string
		at             time.Time
		ok             bool
	}{
		"rotation":     {string(body), "t=" + strings.TrimPrefix(strings.Split(rotated, ",")[0], "t=") + "," + strings.Split(other, ",")[1] + "," + strings.Split(h, ",")[1], "s3cret", now, true},
		"wrong secret": {string(body), h, "nope", now, false},
		"no secret":    {string(body), h, "", now, false},
		"tampered":     {`{"id":"evt_2"}`, h, "s3cret", now, false},
		"old":          {string(body), h, "s3cret", now.Add(6 * time.Minute), false},
		"future":       {string(body), h, "s3cret", now.Add(-6 * time.Minute), false},
		"no v1":        {string(body), "t=1800000000", "s3cret", now, false},
		"no t":         {string(body), strings.Split(h, ",")[1], "s3cret", now, false},
		"garbage":      {string(body), "x", "s3cret", now, false},
		"huge":         {string(body), h + strings.Repeat(",v1=0", 1000), "s3cret", now, false},
		"zero t":       {string(body), "t=0," + strings.Split(h, ",")[1], "s3cret", time.Unix(0, 0), false},
	} {
		if got := Verify([]byte(c.body), c.header, c.secret, c.at, 0); got != c.ok {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func FuzzVerify(f *testing.F) {
	now := time.Unix(1_800_000_000, 0)
	f.Add([]byte("{}"), Sign([]byte("{}"), "k", now))
	f.Add([]byte("x"), "t=1,v1=00")
	f.Fuzz(func(t *testing.T, body []byte, header string) {
		ok := Verify(body, header, "k", now, 0)
		if ok && !Verify(body, Sign(body, "k", now), "k", now, 0) {
			t.Fatal("inconsistent")
		}
		if ok && Verify(append(body, '!'), header, "k", now, 0) {
			t.Fatal("signature covers no body")
		}
	})
}
