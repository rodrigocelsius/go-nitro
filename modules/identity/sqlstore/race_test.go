package sqlstore_test

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

// Races on the SQL stores (T-21): every one-time secret wins once
// under 16 concurrent callers. Run with -race -count=50 on Postgres.
const racers = 16

func eachSQL(t *testing.T, fn func(t *testing.T, store identity.Store)) {
	t.Run("memory", func(t *testing.T) { fn(t, identity.NewMemoryStore()) })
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

// TestRaceLastOwner: two owners taking each other's owner role at once
// never leave the organization without one.
func TestRaceLastOwner(t *testing.T) {
	eachSQL(t, func(t *testing.T, store identity.Store) {
		az := authz.MustNew(authz.Define(identity.OrgResources()...), authz.Roles{"owner": {"*"}, "viewer": {}})
		k := identitytest.New(t, identity.Config{SkipEmailVerification: true}, identity.WithStore(store), identity.WithAuthorizer(az),
			identity.WithOrganizations("owner"))
		m := identity.Meta{}
		signIn := func(email string) *identity.Principal {
			t.Helper()
			c, err := k.ID.Login(ctx, identity.LoginInput{Email: email, Password: racePW, Kind: identity.KindToken}, m)
			if err != nil {
				t.Fatal(err)
			}
			p, err := k.ID.AuthenticateBearer(ctx, c.AccessToken)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		for _, e := range []string{"ana@example.com", "bia@example.com"} {
			if err := k.ID.Register(ctx, identity.RegisterInput{Email: e, Password: racePW}, m); err != nil {
				t.Fatal(err)
			}
		}
		ana := signIn("ana@example.com")
		org, err := k.ID.CreateOrg(ctx, ana, "Acme", m)
		if err != nil {
			t.Fatal(err)
		}
		ana = signIn("ana@example.com")
		if _, err := k.ID.Invite(ctx, ana, org.ID, identity.InviteInput{Email: "bia@example.com", Role: "owner"}, m); err != nil {
			t.Fatal(err)
		}
		k.ID.Flush()
		bia := signIn("bia@example.com")
		if _, err := k.ID.AcceptInvitation(ctx, bia, k.Mailer.Token("bia@example.com", identity.MailInvitation), m); err != nil {
			t.Fatal(err)
		}
		a, _ := k.ID.AccountByEmail(ctx, "ana@example.com")
		b, _ := k.ID.AccountByEmail(ctx, "bia@example.com")
		ana, bia = signIn("ana@example.com"), signIn("bia@example.com")
		for range 10 {
			var wg sync.WaitGroup
			wg.Go(func() { _ = k.ID.RemoveMemberRole(ctx, ana, org.ID, b.ID, "owner") })
			wg.Go(func() { _ = k.ID.RemoveMemberRole(ctx, bia, org.ID, a.ID, "owner") })
			wg.Wait()
			ra, _ := store.RolesOf(ctx, a.ID, org.ID)
			rb, _ := store.RolesOf(ctx, b.ID, org.ID)
			if !slices.Contains(ra, "owner") && !slices.Contains(rb, "owner") {
				t.Fatalf("no owner left: ana %v, bia %v", ra, rb)
			}
			// Back to two owners for the next round.
			for _, id := range []string{a.ID, b.ID} {
				_ = k.ID.AssignRole(ctx, id, "owner", org.ID)
			}
			// The same through SetMemberRoleFor.
			wg.Go(func() { _ = k.ID.SetMemberRoleFor(ctx, org.ID, a.ID, "viewer", m) })
			wg.Go(func() { _ = k.ID.SetMemberRoleFor(ctx, org.ID, b.ID, "viewer", m) })
			wg.Wait()
			ra, _ = store.RolesOf(ctx, a.ID, org.ID)
			rb, _ = store.RolesOf(ctx, b.ID, org.ID)
			if !slices.Contains(ra, "owner") && !slices.Contains(rb, "owner") {
				t.Fatalf("no owner left after SetMemberRoleFor: ana %v, bia %v", ra, rb)
			}
			for _, id := range []string{a.ID, b.ID} {
				_ = k.ID.SetMemberRoleFor(ctx, org.ID, id, "owner", m)
			}
		}
	})
}
