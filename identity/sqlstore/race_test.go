package sqlstore_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/identity/sqlstore/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2/identitytest"
)

// Races on the SQL stores (S3, T-21): every one-time secret wins once
// under 16 concurrent callers. Run with -race -count=50 on Postgres.
const racers = 16

func eachSQL(t *testing.T, fn func(t *testing.T, store identity.Store)) {
	t.Run("sqlite", func(t *testing.T) {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		fn(t, sqlstore.New(db))
	})
	t.Run("postgresql", func(t *testing.T) {
		db, prefix := openPostgres(t)
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
			t.Fatal(err)
		}
		fn(t, sqlstore.New(db, sqlstore.WithPrefix(prefix)))
	})
}

// race runs fn racers times at once and counts the nil errors.
func race(fn func() error) int {
	var wins atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range racers {
		wg.Go(func() {
			<-start
			if fn() == nil {
				wins.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	return int(wins.Load())
}

const racePW = "correct horse battery"

func raceKit(t *testing.T, store identity.Store, cfg identity.Config) *identitytest.Kit {
	t.Helper()
	cfg.SkipEmailVerification = true
	k := identitytest.New(t, cfg, identity.WithStore(store))
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: racePW}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRaceRefreshRotation(t *testing.T) {
	eachSQL(t, func(t *testing.T, store identity.Store) {
		k := raceKit(t, store, identity.Config{})
		c, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: racePW, Kind: identity.KindToken}, identity.Meta{})
		if err != nil {
			t.Fatal(err)
		}
		if n := race(func() error { _, err := k.ID.Refresh(ctx, c.RefreshToken, identity.Meta{}); return err }); n != 1 {
			t.Fatalf("%d refreshes of one token succeeded", n)
		}
	})
}

func TestRaceMFACodes(t *testing.T) {
	eachSQL(t, func(t *testing.T, store identity.Store) {
		k := raceKit(t, store, identity.Config{})
		m := identity.Meta{}
		// enroll turns TOTP on for email; challenges signs in racers times.
		enroll := func(email string) (string, []string) {
			if email != "ana@example.com" {
				if err := k.ID.Register(ctx, identity.RegisterInput{Email: email, Password: racePW}, m); err != nil {
					t.Fatal(err)
				}
			}
			cr, err := k.ID.Login(ctx, identity.LoginInput{Email: email, Password: racePW}, m)
			if err != nil {
				t.Fatal(err)
			}
			p, _ := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
			setup, err := k.ID.StartTOTP(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			codes, err := k.ID.ConfirmTOTP(ctx, p, setup.SetupToken, identitytest.TOTPCode(t, setup.Secret, k.Clock.Now()), m)
			if err != nil {
				t.Fatal(err)
			}
			return setup.Secret, codes
		}
		challenges := func(email string) chan string {
			out := make(chan string, racers)
			for range racers {
				_, err := k.ID.Login(ctx, identity.LoginInput{Email: email, Password: racePW}, m)
				var ch *identity.MFAChallenge
				if !errors.As(err, &ch) {
					t.Fatalf("login: %v", err)
				}
				out <- ch.Challenge
			}
			return out
		}
		secret, _ := enroll("ana@example.com")
		_, recovery := enroll("bia@example.com")
		k.Clock.Advance(30 * time.Second)
		code := identitytest.TOTPCode(t, secret, k.Clock.Now())
		ana := challenges("ana@example.com")
		if n := race(func() error { _, err := k.ID.LoginMFA(ctx, <-ana, code, m); return err }); n != 1 {
			t.Fatalf("one TOTP code signed in %d times", n)
		}
		bia := challenges("bia@example.com")
		if n := race(func() error { _, err := k.ID.LoginMFA(ctx, <-bia, recovery[0], m); return err }); n != 1 {
			t.Fatalf("one recovery code signed in %d times", n)
		}
	})
}

func TestRaceEmailLinks(t *testing.T) {
	eachSQL(t, func(t *testing.T, store identity.Store) {
		k := raceKit(t, store, identity.Config{EmailLogin: true, MailPerAddress: 50})
		if err := k.ID.RequestEmailLogin(ctx, "ana@example.com"); err != nil {
			t.Fatal(err)
		}
		k.ID.Flush()
		link := k.Mailer.Token("ana@example.com", identity.MailLoginLink)
		if n := race(func() error {
			_, err := k.ID.LoginEmail(ctx, identity.EmailLoginInput{Token: link}, identity.Meta{})
			return err
		}); n != 1 {
			t.Fatalf("one sign-in link used %d times", n)
		}
		if err := k.ID.ForgotPassword(ctx, "ana@example.com"); err != nil {
			t.Fatal(err)
		}
		k.ID.Flush()
		reset := k.Mailer.Token("ana@example.com", identity.MailResetPassword)
		if n := race(func() error { return k.ID.ResetPassword(ctx, reset, "another long passphrase", identity.Meta{}) }); n != 1 {
			t.Fatalf("one reset link used %d times", n)
		}
	})
}
