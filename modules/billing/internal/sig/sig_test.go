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

func TestDecimal(t *testing.T) {
	for minor, s := range map[int64]string{4900: "49.00", 5: "0.05", 0: "0.00", 123456: "1234.56", -150: "-1.50"} {
		if got := Decimal(minor); got != s {
			t.Errorf("Decimal(%d) = %s", minor, got)
		}
	}
	for s, want := range map[string]int64{"49": 4900, "49.9": 4990, "49.90": 4990, "0.01": 1, "1234.56": 123456} {
		if got, err := ParseDecimal(s); err != nil || got != want {
			t.Errorf("ParseDecimal(%s) = %d %v", s, got, err)
		}
	}
	for _, bad := range []string{"", "-1", "1.234", "1e3", "abc", ".5", "1.2.3", "9999999999999999"} {
		if _, err := ParseDecimal(bad); err == nil {
			t.Errorf("ParseDecimal(%q) accepted", bad)
		}
	}
}

// FuzzParseDecimal: an accepted amount is non-negative and formats back to
// the same value.
func FuzzParseDecimal(f *testing.F) {
	for _, s := range []string{"49.90", "0.01", "1e3", "-1", "9223372036854775807", "92233720368547758.07", "1.", "00.10"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, err := ParseDecimal(s)
		if err != nil {
			return
		}
		if v < 0 {
			t.Fatalf("ParseDecimal(%q) = %d", s, v)
		}
		if back, err := ParseDecimal(Decimal(v)); err != nil || back != v {
			t.Fatalf("round trip of %q: %d → %s → %d %v", s, v, Decimal(v), back, err)
		}
	})
}
