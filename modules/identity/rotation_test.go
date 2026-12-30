package identity_test

import (
	"errors"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

const rotatedSecret = "rotated-secret-0123456789-abcdefghijklmnop"

// A deploy with a new Secret and the old one in PreviousSecrets signs nobody
// out and keeps second factors; after ResealMFA the old one can go.
func TestSecretRotation(t *testing.T) {
	for _, alg := range []string{identity.AlgHS256, identity.AlgEdDSA} {
		t.Run(alg, func(t *testing.T) {
			store := identity.NewMemoryStore()
			kit := func(secret string, previous ...string) *identitytest.Kit {
				k := identitytest.New(t, identity.Config{Secret: secret, PreviousSecrets: previous, SigningAlg: alg}, identity.WithStore(store))
				return k
			}
			old := kit(identitytest.Secret)
			a := register(t, old, "ana@example.com")
			before := login(t, old, "ana@example.com", identity.KindToken)
			setup, err := old.ID.StartTOTP(ctx, principal(t, old, before))
			if err != nil {
				t.Fatal(err)
			}
			codes, err := old.ID.ConfirmTOTP(ctx, principal(t, old, before), setup.SetupToken, identitytest.TOTPCode(t, setup.Secret, old.Clock.Now()), meta())
			if err != nil {
				t.Fatal(err)
			}
			// signIn answers the challenge of `from` at `to`.
			signIn := func(from, to *identitytest.Kit, code string) error {
				_, err := from.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindToken}, meta())
				var ch *identity.MFAChallenge
				if !errors.As(err, &ch) {
					t.Fatalf("login: %v", err)
				}
				_, err = to.ID.LoginMFA(ctx, ch.Challenge, code, meta())
				return err
			}
			at := func(k *identitytest.Kit, steps int) string {
				k.Clock.Advance(time.Duration(steps) * 30 * time.Second)
				return identitytest.TOTPCode(t, setup.Secret, k.Clock.Now())
			}

			window := kit(rotatedSecret, identitytest.Secret)
			if _, err := window.ID.AuthenticateBearer(ctx, before.AccessToken); err != nil {
				t.Fatalf("token of the previous secret: %v", err)
			}
			if err := signIn(old, window, at(window, 2)); err != nil {
				t.Fatalf("challenge and TOTP of the previous secret: %v", err)
			}
			if err := signIn(window, window, codes[0]); err != nil {
				t.Fatalf("recovery code of the previous secret: %v", err)
			}
			if err := signIn(window, window, codes[0]); !errors.Is(err, identity.ErrMFAInvalidCode) {
				t.Fatalf("recovery code used twice: %v", err)
			}

			if done, err := window.ID.ResealMFA(ctx, a.ID); err != nil || !done {
				t.Fatalf("ResealMFA: %v %v", done, err)
			}
			if done, err := window.ID.ResealMFA(ctx, a.ID); err != nil || done {
				t.Fatalf("ResealMFA again: %v %v", done, err)
			}

			after := kit(rotatedSecret)
			if _, err := after.ID.AuthenticateBearer(ctx, before.AccessToken); err == nil {
				t.Fatal("a removed secret still signs tokens")
			}
			if err := signIn(after, after, at(after, 4)); err != nil {
				t.Fatalf("TOTP after the rotation: %v", err)
			}
			if err := signIn(after, after, codes[1]); !errors.Is(err, identity.ErrMFAInvalidCode) {
				t.Fatalf("recovery code of a removed secret: %v", err)
			}
		})
	}
}

func TestVerifierPreviousSecrets(t *testing.T) {
	k := identitytest.New(t, identity.Config{SigningAlg: identity.AlgHS256})
	register(t, k, "ana@example.com")
	tok := login(t, k, "ana@example.com", identity.KindToken).AccessToken
	check := func(previous ...string) error {
		v, err := identity.NewVerifier(identity.VerifierConfig{Secret: rotatedSecret, PreviousSecrets: previous, Now: k.Clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		_, err = v.Verify(tok)
		return err
	}
	if err := check(identitytest.Secret); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("verified with an unknown secret")
	}
	if _, err := identity.NewVerifier(identity.VerifierConfig{Secret: rotatedSecret, PreviousSecrets: []string{"short"}}); err == nil {
		t.Fatal("weak previous secret accepted")
	}
}
