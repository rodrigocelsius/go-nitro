package otp_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/otp"
)

// RFC 6238 appendix B, SHA-1: the 6-digit code is the last 6 digits of the
// 8-digit reference value.
func TestRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, v := range []struct {
		unix int64
		want string
	}{
		{59, "94287082"}, {1111111109, "07081804"}, {1111111111, "14050471"},
		{1234567890, "89005924"}, {2000000000, "69279037"}, {20000000000, "65353130"},
	} {
		at := time.Unix(v.unix, 0)
		if got := otp.Code(secret, otp.Step(at)); got != v.want[2:] {
			t.Errorf("T=%d: %s, want %s", v.unix, got, v.want[2:])
		}
		if step, ok := otp.Verify(secret, v.want[2:], at, 0); !ok || step != otp.Step(at) {
			t.Errorf("T=%d: Verify = %d %v", v.unix, step, ok)
		}
	}
}

func TestVerifyWindowAndReplay(t *testing.T) {
	secret, err := otp.NewSecret()
	if err != nil || len(secret) != otp.SecretSize {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	cur := otp.Step(now)
	code := otp.Code(secret, cur)

	step, ok := otp.Verify(secret, code[:3]+" "+code[3:], now, 0)
	if !ok || step != cur {
		t.Fatalf("current code: %d %v", step, ok)
	}
	if _, ok := otp.Verify(secret, code, now, step); ok {
		t.Fatal("replay of the same step accepted")
	}
	// Clock drift: one step either side is accepted, two are not.
	for d, want := range map[int64]bool{-2: false, -1: true, 1: true, 2: false} {
		if _, ok := otp.Verify(secret, otp.Code(secret, cur+d), now, 0); ok != want {
			t.Errorf("drift %d: %v, want %v", d, ok, want)
		}
	}
	// A later code still works after an earlier step was used.
	if s, ok := otp.Verify(secret, otp.Code(secret, cur+1), now, cur); !ok || s != cur+1 {
		t.Fatal("next step refused")
	}
	for _, bad := range []string{"", "12345", "1234567", "12a456", "１２３４５６"} {
		if _, ok := otp.Verify(secret, bad, now, 0); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, ok := otp.Verify(nil, code, now, 0); ok {
		t.Fatal("empty secret accepted")
	}
}

func TestSecretEncodingAndURI(t *testing.T) {
	secret := []byte("12345678901234567890")
	enc := otp.EncodeSecret(secret)
	if enc != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("base32 = %s", enc)
	}
	dec, err := otp.DecodeSecret(strings.ToLower(enc[:8]) + " " + enc[8:])
	if err != nil || string(dec) != string(secret) {
		t.Fatalf("decode: %q %v", dec, err)
	}
	if _, err := otp.DecodeSecret("not base32!"); err == nil {
		t.Fatal("invalid secret decoded")
	}
	u, err := url.Parse(otp.URI(secret, "Acme Inc", "ana@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/Acme Inc:ana@example.com" ||
		q.Get("secret") != enc || q.Get("issuer") != "Acme Inc" || q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Fatalf("URI = %s", u)
	}
	if u := otp.URI(secret, "", "ana"); !strings.HasPrefix(u, "otpauth://totp/ana?") {
		t.Fatalf("URI without issuer = %s", u)
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, err := otp.NewRecoveryCodes(10)
	if err != nil || len(codes) != 10 {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 11 || c[5] != '-' || seen[c] {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
		n, ok := otp.NormalizeRecoveryCode(c)
		if !ok || n != c {
			t.Fatalf("normalize %q = %q %v", c, n, ok)
		}
	}
	for in, want := range map[string]string{
		"ABCDE-FGHJK":   "abcde-fghjk",
		" abcde fghjk ": "abcde-fghjk",
		"abcdefghjk":    "abcde-fghjk",
		"0lO1i-23456":   "01011-23456",
	} {
		if got, ok := otp.NormalizeRecoveryCode(in); !ok || got != want {
			t.Errorf("%q → %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "abcde-fghj", "abcde-fghjkm", "abcde-fghju", "abcde-fghj😀", "abcde_fghjk"} {
		if _, ok := otp.NormalizeRecoveryCode(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func FuzzNormalize(f *testing.F) {
	for _, s := range []string{"123456", "abcde-fghjk", " 12 34 56 ", "0lO1i-23456"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if c, ok := otp.NormalizeCode(s); ok && len(c) != otp.Digits {
			t.Fatalf("code %q", c)
		}
		if c, ok := otp.NormalizeRecoveryCode(s); ok {
			if again, ok2 := otp.NormalizeRecoveryCode(c); !ok2 || again != c || len(c) != 11 {
				t.Fatalf("recovery %q → %q", s, c)
			}
		}
	})
}
