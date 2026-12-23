package sqlstore_test

import (
	"context"
	"errors"
	"fmt"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/audit"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/audit/audittest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/oauthserver"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/oauthserver/oauthservertest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/scim"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/scim/scimtest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso/ssotest"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

var ctx = context.Background()

func openSQLite(t *testing.T) *sqladapter.DB {
	t.Helper()
	db, err := sqladapter.OpenTestFile(ctx, t.TempDir()+"/identity.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

var pgSeq atomic.Int64

// openPostgres returns a database and a fresh table prefix per call, so each
// suite case starts empty; skipped without NITRO_TEST_POSTGRES_URL.
func openPostgres(t *testing.T) (*sqladapter.DB, string) {
	t.Helper()
	url := os.Getenv("NITRO_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("NITRO_TEST_POSTGRES_URL not set")
	}
	db, err := sqladapter.Open(ctx, "postgresql", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	prefix := fmt.Sprintf("t%d_%d_", time.Now().UnixNano()%1_000_000, pgSeq.Add(1))
	t.Cleanup(func() {
		for _, tbl := range []string{"oauth_clients", "oauth_codes", "oauth_devices", "scim_configs", "scim_resources", "sso_connections", "sso_domains", "sso_assertions", "audit_log", "audit", "recovery_codes", "role_assignments", "sessions", "tokens", "api_keys", "invitations", "orgs", "challenges", "passkeys", "identities", "accounts", "schema_migrations"} {
			_, _ = sqlstore.StdDB(db).ExecContext(context.Background(), "DROP TABLE IF EXISTS "+prefix+tbl+" CASCADE")
		}
	})
	return db, prefix
}

func TestSQLiteConformance(t *testing.T) {
	identitytest.StoreSuite(t, func(t *testing.T) identity.Store {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db)
	})
}

func TestPostgresConformance(t *testing.T) {
	identitytest.StoreSuite(t, func(t *testing.T) identity.Store {
		db, prefix := openPostgres(t)
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db, sqlstore.WithPrefix(prefix))
	})
}

func TestMigrateIsIdempotentAndPrefixed(t *testing.T) {
	db := openSQLite(t)
	for range 2 {
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix("idp_")); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := sqlstore.StdDB(db).QueryRowContext(ctx, "SELECT COUNT(*) FROM idp_accounts").Scan(&n); err != nil {
		t.Fatalf("prefixed table: %v", err)
	}
	if _, err := sqlstore.Migrations(sqlstore.SQLite, "Bad-Prefix;"); err == nil {
		t.Fatal("invalid prefix accepted")
	}
	if _, err := sqlstore.Migrations("oracle", "auth_"); err == nil {
		t.Fatal("unknown dialect accepted")
	}
}

// TestFlowsOnSQL runs the main flows end to end on SQLite.
func TestFlowsOnSQL(t *testing.T) {
	db := openSQLite(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	flows(t, sqlstore.New(db))
}

func TestFlowsOnPostgres(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	flows(t, sqlstore.New(db, sqlstore.WithPrefix(prefix)))
}

func flows(t *testing.T, store identity.Store) {
	t.Helper()
	var profiles []string
	k := identitytest.New(t, identity.Config{Audit: true}, identity.WithStore(store), identity.WithHooks(identity.Hooks{
		OnRegister: func(_ context.Context, a *identity.Account) error { profiles = append(profiles, a.ID); return nil },
	}))
	const pw = "correct horse battery"
	m := identity.Meta{IP: "203.0.113.1", UserAgent: "test"}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw, Name: "Ana"}, m); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)); err != nil {
		t.Fatal(err)
	}
	c, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindToken}, m)
	if err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(time.Minute)
	c2, err := k.ID.Refresh(ctx, c.RefreshToken, m)
	if err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(time.Minute)
	if _, err := k.ID.Refresh(ctx, c.RefreshToken, m); err == nil {
		t.Fatal("refresh reuse accepted")
	}
	if _, err := k.ID.AuthenticateBearer(ctx, c2.AccessToken); err == nil {
		t.Fatal("session survived refresh reuse")
	}
	c3, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindCookie}, m)
	if err != nil {
		t.Fatal(err)
	}
	p, err := k.ID.AuthenticateCookie(ctx, c3.CookieValue)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.ChangePassword(ctx, p, pw, "a brand new passphrase", m); err != nil {
		t.Fatal(err)
	}
	ev, err := k.ID.Activity(ctx, p, 10)
	if err != nil || len(ev) < 4 || ev[0].Type != identity.EventPasswordChanged {
		t.Fatalf("activity = %v, %v", ev, err)
	}
	if len(profiles) != 1 {
		t.Fatalf("OnRegister calls: %d", len(profiles))
	}
}

func TestMFAOnSQL(t *testing.T) {
	db := openSQLite(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	mfaFlow(t, sqlstore.New(db))
}

func TestMFAOnPostgres(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	mfaFlow(t, sqlstore.New(db, sqlstore.WithPrefix(prefix)))
}

func mfaFlow(t *testing.T, store identity.Store) {
	t.Helper()
	k := identitytest.New(t, identity.Config{SkipEmailVerification: true}, identity.WithStore(store))
	const pw = "correct horse battery"
	m := identity.Meta{}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw}, m); err != nil {
		t.Fatal(err)
	}
	cr, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, m)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	setup, err := k.ID.StartTOTP(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := k.ID.ConfirmTOTP(ctx, p, setup.SetupToken, identitytest.TOTPCode(t, setup.Secret, k.Clock.Now()), m)
	if err != nil || len(codes) != identity.RecoveryCodeCount {
		t.Fatalf("confirm: %v %v", codes, err)
	}
	k.Clock.Advance(30 * time.Second)
	challenge := func() string {
		t.Helper()
		_, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, m)
		var ch *identity.MFAChallenge
		if !errors.As(err, &ch) {
			t.Fatalf("login: %v", err)
		}
		return ch.Challenge
	}
	code := identitytest.TOTPCode(t, setup.Secret, k.Clock.Now())
	cr, err = k.ID.LoginMFA(ctx, challenge(), code, m)
	if err != nil || !slices.Contains(cr.Session.AMR, identity.AMROTP) {
		t.Fatalf("login/mfa: %v %v", cr, err)
	}
	if _, err := k.ID.LoginMFA(ctx, challenge(), code, m); !errors.Is(err, identity.ErrMFAInvalidCode) {
		t.Fatalf("replay: %v", err)
	}
	if _, err := k.ID.LoginMFA(ctx, challenge(), codes[0], m); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if _, err := k.ID.LoginMFA(ctx, challenge(), codes[0], m); !errors.Is(err, identity.ErrMFAInvalidCode) {
		t.Fatalf("recovery code reused: %v", err)
	}
	p2, _ := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	k.Clock.Advance(30 * time.Second)
	if err := k.ID.DisableTOTP(ctx, p2, identitytest.TOTPCode(t, setup.Secret, k.Clock.Now()), m); err != nil {
		t.Fatal(err)
	}
	st, _ := k.ID.MFA(ctx, p2)
	if st.TOTP || st.RecoveryCodesLeft != 0 {
		t.Fatalf("after disable: %+v", st)
	}
}

func TestEmailLoginOnSQL(t *testing.T) {
	db := openSQLite(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	emailLoginFlow(t, sqlstore.New(db))
}

func TestEmailLoginOnPostgres(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	emailLoginFlow(t, sqlstore.New(db, sqlstore.WithPrefix(prefix)))
}

func emailLoginFlow(t *testing.T, store identity.Store) {
	t.Helper()
	k := identitytest.New(t, identity.Config{SkipEmailVerification: true, EmailLogin: true, MailPerAddress: 50}, identity.WithStore(store))
	m := identity.Meta{}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: "correct horse battery"}, m); err != nil {
		t.Fatal(err)
	}
	ask := func() (string, string) {
		t.Helper()
		if err := k.ID.RequestEmailLogin(ctx, "ana@example.com"); err != nil {
			t.Fatal(err)
		}
		k.ID.Flush()
		msgs := k.Mailer.To("ana@example.com", identity.MailLoginLink)
		return k.Mailer.Token("ana@example.com", identity.MailLoginLink), msgs[len(msgs)-1].Code
	}
	// Many rounds: repeated codes must not collide with old rows.
	for i := 0; i < 20; i++ {
		link, code := ask()
		var cr *identity.Credentials
		var err error
		if i%2 == 0 {
			cr, err = k.ID.LoginEmail(ctx, identity.EmailLoginInput{Email: "ana@example.com", Code: code}, m)
		} else {
			cr, err = k.ID.LoginEmail(ctx, identity.EmailLoginInput{Token: link}, m)
		}
		if err != nil || !slices.Equal(cr.Session.AMR, []string{identity.AMREmail}) {
			t.Fatalf("round %d: %v %v", i, cr, err)
		}
		if _, err := k.ID.LoginEmail(ctx, identity.EmailLoginInput{Token: link}, m); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("round %d, link reused: %v", i, err)
		}
		if _, err := k.ID.LoginEmail(ctx, identity.EmailLoginInput{Email: "ana@example.com", Code: code}, m); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("round %d, code reused: %v", i, err)
		}
	}
}

func TestOAuthConformance(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		oauthservertest.StoreSuite(t, func(t *testing.T) oauthserver.Store {
			db := openSQLite(t)
			if err := sqlstore.Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db).OAuth()
		})
	})
	t.Run("postgres", func(t *testing.T) {
		oauthservertest.StoreSuite(t, func(t *testing.T) oauthserver.Store {
			db, prefix := openPostgres(t)
			if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db, sqlstore.WithPrefix(prefix)).OAuth()
		})
	})
}

func TestScimConformance(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		scimtest.StoreSuite(t, func(t *testing.T) scim.Store {
			db := openSQLite(t)
			if err := sqlstore.Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db).Scim()
		})
	})
	t.Run("postgres", func(t *testing.T) {
		scimtest.StoreSuite(t, func(t *testing.T) scim.Store {
			db, prefix := openPostgres(t)
			if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db, sqlstore.WithPrefix(prefix)).Scim()
		})
	})
}

func TestSSOConformance(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		ssotest.StoreSuite(t, func(t *testing.T) sso.Store {
			db := openSQLite(t)
			if err := sqlstore.Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db).SSO()
		})
	})
	t.Run("postgres", func(t *testing.T) {
		ssotest.StoreSuite(t, func(t *testing.T) sso.Store {
			db, prefix := openPostgres(t)
			if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db, sqlstore.WithPrefix(prefix)).SSO()
		})
	})
}

func TestAuditConformance(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		audittest.StoreSuite(t, func(t *testing.T) audit.Store {
			db := openSQLite(t)
			if err := sqlstore.Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db).Audit()
		})
	})
	t.Run("postgres", func(t *testing.T) {
		audittest.StoreSuite(t, func(t *testing.T) audit.Store {
			db, prefix := openPostgres(t)
			if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
				t.Fatal(err)
			}
			return sqlstore.New(db, sqlstore.WithPrefix(prefix)).Audit()
		})
	})
}
