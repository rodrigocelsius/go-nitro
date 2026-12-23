package identity_test

import (
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

// Benchmarks of the hot paths: password hashing (the cost is the point),
// and what every request pays: a bearer token or an API key.

func BenchmarkArgon2idHash(b *testing.B) {
	h := identity.DefaultArgon2id()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := h.Hash("correct horse battery staple"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkArgon2idVerifyParallel(b *testing.B) {
	h := identity.DefaultArgon2id()
	enc, _ := h.Hash("correct horse battery staple")
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if ok, _, _ := h.Verify("correct horse battery staple", enc); !ok {
				b.Fatal("mismatch")
			}
		}
	})
}

func benchKit(b *testing.B) (*identitytest.Kit, *identity.Credentials) {
	k := identitytest.New(b, identity.Config{SkipEmailVerification: true})
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw}, identity.Meta{}); err != nil {
		b.Fatal(err)
	}
	c, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindToken}, identity.Meta{})
	if err != nil {
		b.Fatal(err)
	}
	return k, c
}

func BenchmarkAuthenticateBearer(b *testing.B) {
	k, c := benchKit(b)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := k.ID.AuthenticateBearer(ctx, c.AccessToken); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkAuthenticateCookie(b *testing.B) {
	k := identitytest.New(b, identity.Config{SkipEmailVerification: true})
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw}, identity.Meta{})
	c, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindCookie}, identity.Meta{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := k.ID.AuthenticateCookie(ctx, c.CookieValue); err != nil {
				b.Fatal(err)
			}
		}
	})
}
