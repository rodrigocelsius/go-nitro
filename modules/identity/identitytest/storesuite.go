package identitytest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
)

// StoreSuite checks that a Store implementation honors the identity.Store
// contract. newStore must return an empty store for each call.
//
//	func TestStore(t *testing.T) {
//	    identitytest.StoreSuite(t, func(t *testing.T) identity.Store { return mystore.New(openDB(t)) })
//	}
func StoreSuite(t *testing.T, newStore func(t *testing.T) identity.Store) {
	ctx := context.Background()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	newAccount := func(t *testing.T, s identity.Store, email string) *identity.Account {
		t.Helper()
		a := &identity.Account{
			ID: nitrouuid.NewString(), Email: email, Name: "Ana", PasswordHash: "$argon2id$x", // #nosec G101 -- a placeholder in the store conformance suite
			Status: identity.StatusActive, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.CreateAccount(ctx, a); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		return a
	}
	newSession := func(t *testing.T, s identity.Store, accountID string) *identity.Session {
		t.Helper()
		sess := &identity.Session{
			ID: nitrouuid.NewString(), AccountID: accountID, Kind: identity.KindToken, SecretHash: "h1",
			AMR: []string{"pwd", "otp"}, UserAgent: "ua", IP: "203.0.113.9", CreatedAt: now, LastUsedAt: now,
			IdleExpiresAt: now.Add(time.Hour), AbsExpiresAt: now.Add(2 * time.Hour), SudoUntil: now.Add(time.Minute),
		}
		if err := s.CreateSession(ctx, sess); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		return sess
	}

	t.Run("Accounts", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		got, err := s.AccountByEmail(ctx, "ana@example.com")
		if err != nil || got.ID != a.ID || got.Name != "Ana" || got.PasswordHash != a.PasswordHash || got.Status != identity.StatusActive || got.EmailVerifiedAt != nil {
			t.Fatalf("AccountByEmail = %+v, %v", got, err)
		}
		if !got.CreatedAt.Equal(now) {
			t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, now)
		}
		if _, err := s.AccountByID(ctx, nitrouuid.NewString()); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing id: %v", err)
		}
		if _, err := s.AccountByEmail(ctx, "nobody@example.com"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing email: %v", err)
		}
		dup := &identity.Account{ID: nitrouuid.NewString(), Email: "ana@example.com", Status: identity.StatusActive, CreatedAt: now, UpdatedAt: now}
		if err := s.CreateAccount(ctx, dup); !errors.Is(err, identity.ErrDuplicateEmail) {
			t.Fatalf("duplicate email: %v", err)
		}
		verified := now.Add(time.Minute)
		// AuthzVersion is ignored: only role changes move it.
		got.Name, got.EmailVerifiedAt, got.SessionsSince, got.AuthzVersion = "Ana Maria", &verified, verified, 7
		got.LastSignInAt, got.TenantID, got.Status, got.Email = &verified, "t1", identity.StatusDisabled, "ana2@example.com"
		if err := s.UpdateAccount(ctx, got); err != nil {
			t.Fatal(err)
		}
		re, _ := s.AccountByID(ctx, a.ID)
		if re.Name != "Ana Maria" || re.EmailVerifiedAt == nil || !re.EmailVerifiedAt.Equal(verified) || !re.SessionsSince.Equal(verified) ||
			re.AuthzVersion != 0 || re.TenantID != "t1" || re.Status != identity.StatusDisabled || re.Email != "ana2@example.com" ||
			re.LastSignInAt == nil {
			t.Fatalf("after update: %+v", re)
		}
		if _, err := s.AccountByEmail(ctx, "ana@example.com"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("old email still resolves")
		}
		b := newAccount(t, s, "bob@example.com")
		b.Email = "ana2@example.com"
		if err := s.UpdateAccount(ctx, b); !errors.Is(err, identity.ErrDuplicateEmail) {
			t.Fatalf("update onto a taken email: %v", err)
		}
	})

	t.Run("Tokens", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		mk := func(hash string, purpose identity.TokenPurpose, exp time.Time) {
			if err := s.CreateToken(ctx, &identity.Token{ID: nitrouuid.NewString(), AccountID: a.ID, Purpose: purpose, Hash: hash, Payload: "p-" + hash, ExpiresAt: exp, CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		mk("h1", identity.PurposeResetPassword, now.Add(time.Hour))
		mk("h2", identity.PurposeResetPassword, now.Add(time.Hour))
		mk("v1", identity.PurposeVerifyEmail, now.Add(time.Hour))
		if _, err := s.ConsumeToken(ctx, identity.PurposeResetPassword, "h1", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("superseded token consumed")
		}
		if _, err := s.ConsumeToken(ctx, identity.PurposeVerifyEmail, "h2", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("token consumed for another purpose")
		}
		tok, err := s.ConsumeToken(ctx, identity.PurposeResetPassword, "h2", now)
		if err != nil || tok.AccountID != a.ID || tok.Payload != "p-h2" || tok.UsedAt == nil {
			t.Fatalf("ConsumeToken = %+v, %v", tok, err)
		}
		if _, err := s.ConsumeToken(ctx, identity.PurposeResetPassword, "h2", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("token consumed twice")
		}
		// A new token of one purpose leaves the others alone.
		if _, err := s.ConsumeToken(ctx, identity.PurposeVerifyEmail, "v1", now.Add(time.Hour)); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("expired token consumed")
		}
		mk("v2", identity.PurposeVerifyEmail, now.Add(time.Hour))
		mk("r3", identity.PurposeResetPassword, now.Add(time.Hour))
		if err := s.DeleteTokens(ctx, a.ID, identity.PurposeResetPassword); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConsumeToken(ctx, identity.PurposeResetPassword, "r3", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("deleted token consumed")
		}
		if _, err := s.ConsumeToken(ctx, identity.PurposeVerifyEmail, "v2", now); err != nil {
			t.Fatalf("DeleteTokens removed another purpose: %v", err)
		}

		// Concurrent consumption has one winner.
		mk("c1", identity.PurposeMagicLink, now.Add(time.Hour))
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.ConsumeToken(ctx, identity.PurposeMagicLink, "c1", now); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("token consumed %d times concurrently", wins)
		}
	})

	t.Run("Sessions", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		sess := newSession(t, s, a.ID)
		if sess.Version != 1 {
			t.Fatalf("CreateSession version = %d", sess.Version)
		}
		got, err := s.SessionByID(ctx, sess.ID)
		if err != nil || got.AccountID != a.ID || got.Kind != identity.KindToken || got.SecretHash != "h1" ||
			!slices.Equal(got.AMR, []string{"pwd", "otp"}) || got.UserAgent != "ua" || got.IP != "203.0.113.9" ||
			!got.IdleExpiresAt.Equal(sess.IdleExpiresAt) || !got.AbsExpiresAt.Equal(sess.AbsExpiresAt) ||
			!got.SudoUntil.Equal(sess.SudoUntil) || got.RevokedAt != nil || got.Version != 1 {
			t.Fatalf("SessionByID = %+v, %v", got, err)
		}
		stale := *got
		got.SecretHash, got.PrevSecretHash, got.RotatedAt = "h2", "h1", now.Add(time.Second)
		if err := s.UpdateSession(ctx, got); err != nil || got.Version != 2 {
			t.Fatalf("UpdateSession = %v (version %d)", err, got.Version)
		}
		if err := s.UpdateSession(ctx, &stale); !errors.Is(err, identity.ErrStaleSession) {
			t.Fatalf("stale update = %v", err)
		}
		re, _ := s.SessionByID(ctx, sess.ID)
		if re.SecretHash != "h2" || re.PrevSecretHash != "h1" || !re.RotatedAt.Equal(now.Add(time.Second)) {
			t.Fatalf("after update: %+v", re)
		}
		if _, err := s.SessionByID(ctx, nitrouuid.NewString()); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing session: %v", err)
		}
		delegator := newAccount(t, s, "del@example.com")
		del := &identity.Session{ID: nitrouuid.NewString(), AccountID: delegator.ID, Kind: identity.KindToken, ClientID: "cli_1",
			Scopes: []string{"read", "write"}, TenantID: "t1", CreatedAt: now, LastUsedAt: now, IdleExpiresAt: now.Add(time.Hour), AbsExpiresAt: now.Add(time.Hour)}
		if err := s.CreateSession(ctx, del); err != nil {
			t.Fatalf("CreateSession delegated: %v", err)
		}
		if d, err := s.SessionByID(ctx, del.ID); err != nil || d.ClientID != "cli_1" || !slices.Equal(d.Scopes, []string{"read", "write"}) {
			t.Fatalf("delegated session = %+v, %v", d, err)
		}
		ghost := &identity.Session{ID: nitrouuid.NewString(), Version: 1}
		if err := s.UpdateSession(ctx, ghost); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("update missing session: %v", err)
		}

		s2 := newSession(t, s, a.ID)
		s3 := newSession(t, s, a.ID)
		other := newAccount(t, s, "bob@example.com")
		os := newSession(t, s, other.ID)
		list, err := s.ListSessions(ctx, a.ID)
		if err != nil || len(list) != 3 {
			t.Fatalf("ListSessions = %d, %v", len(list), err)
		}
		n, err := s.RevokeSessions(ctx, a.ID, s3.ID, identity.RevokeLogoutAll, now)
		if err != nil || n != 2 {
			t.Fatalf("RevokeSessions = %d, %v", n, err)
		}
		r2, _ := s.SessionByID(ctx, s2.ID)
		if r2.RevokedAt == nil || r2.RevokeReason != identity.RevokeLogoutAll || r2.Version <= 1 {
			t.Fatalf("revoked session: %+v", r2)
		}
		if list, _ := s.ListSessions(ctx, a.ID); len(list) != 1 || list[0].ID != s3.ID {
			t.Fatalf("after revoke: %d sessions", len(list))
		}
		if o, _ := s.SessionByID(ctx, os.ID); o.RevokedAt != nil {
			t.Fatal("another account's session was revoked")
		}
		if n, _ := s.RevokeSessions(ctx, a.ID, "", identity.RevokeLogoutAll, now); n != 1 {
			t.Fatalf("second revoke = %d", n)
		}
	})

	t.Run("TenantSessions", func(t *testing.T) {
		s := newStore(t)
		ts, ok := s.(identity.TenantSessionStore)
		if !ok {
			t.Skip("store does not implement identity.TenantSessionStore")
		}
		a := newAccount(t, s, "ana@example.com")
		b := newAccount(t, s, "bob@example.com")
		inTenant := func(accountID, tenant string) *identity.Session {
			x := newSession(t, s, accountID)
			x.TenantID = tenant
			if err := s.UpdateSession(ctx, x); err != nil {
				t.Fatalf("UpdateSession: %v", err)
			}
			return x
		}
		a1, a2, aOther := inTenant(a.ID, "t1"), inTenant(a.ID, "t1"), inTenant(a.ID, "t2")
		b1 := inTenant(b.ID, "t1")
		ids, err := ts.RevokeTenantSessions(ctx, "t1", a.ID, identity.RevokeEnded, now)
		want := []string{a1.ID, a2.ID}
		slices.Sort(want)
		if err != nil || !slices.Equal(ids, want) {
			t.Fatalf("RevokeTenantSessions(account) = %v, %v; want %v", ids, err, want)
		}
		if r, _ := s.SessionByID(ctx, a1.ID); r.RevokedAt == nil || r.RevokeReason != identity.RevokeEnded {
			t.Fatalf("revoked session: %+v", r)
		}
		for _, x := range []*identity.Session{aOther, b1} {
			if r, _ := s.SessionByID(ctx, x.ID); r.RevokedAt != nil {
				t.Fatalf("session %s (tenant %s) was revoked", x.ID, x.TenantID)
			}
		}
		ids, err = ts.RevokeTenantSessions(ctx, "t1", "", identity.RevokeEnded, now)
		if err != nil || !slices.Equal(ids, []string{b1.ID}) {
			t.Fatalf("RevokeTenantSessions(tenant) = %v, %v", ids, err)
		}
		if ids, err := ts.RevokeTenantSessions(ctx, "t1", "", identity.RevokeEnded, now); err != nil || len(ids) != 0 {
			t.Fatalf("second revoke = %v, %v", ids, err)
		}
	})

	t.Run("Roles", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		for _, r := range [][2]string{{"viewer", ""}, {"admin", "t1"}, {"seller", "t2"}, {"viewer", ""}} {
			if err := s.AssignRole(ctx, a.ID, r[0], r[1]); err != nil {
				t.Fatal(err)
			}
		}
		check := func(tenant string, want ...string) {
			t.Helper()
			got, err := s.RolesOf(ctx, a.ID, tenant)
			slices.Sort(got)
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("RolesOf(%q) = %v, %v; want %v", tenant, got, err, want)
			}
		}
		check("", "viewer")
		check("t1", "admin", "viewer")
		check("t2", "seller", "viewer")
		acc, _ := s.AccountByID(ctx, a.ID)
		if acc.AuthzVersion != 3 {
			t.Fatalf("AuthzVersion = %d, want 3 (repeated assignment is a no-op)", acc.AuthzVersion)
		}
		if err := s.UnassignRole(ctx, a.ID, "admin", "t1"); err != nil {
			t.Fatal(err)
		}
		check("t1", "viewer")
		if ts, err := s.TenantsOf(ctx, a.ID); err != nil || !slices.Equal(ts, []string{"t2"}) {
			t.Fatalf("TenantsOf = %v, %v", ts, err)
		}
		_ = s.AssignRole(ctx, a.ID, "viewer", "t0")
		_ = s.AssignRole(ctx, a.ID, "admin", "t2")
		if ts, _ := s.TenantsOf(ctx, a.ID); !slices.Equal(ts, []string{"t0", "t2"}) {
			t.Fatalf("TenantsOf = %v (sorted, distinct)", ts)
		}
		if err := s.AssignRole(ctx, nitrouuid.NewString(), "admin", ""); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("role for a missing account: %v", err)
		}
	})

	t.Run("Events", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		for i := range 5 {
			e := identity.Event{Type: identity.EventLoginSucceeded, AccountID: a.ID, SessionID: "s", IP: "1.2.3.4", UserAgent: "ua", At: now.Add(time.Duration(i) * time.Hour), Reason: "r", TenantID: "t1"}
			if err := s.RecordEvent(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		other := newAccount(t, s, "bob@example.com")
		_ = s.RecordEvent(ctx, identity.Event{Type: identity.EventLogout, AccountID: other.ID, At: now})
		ev, err := s.ListEvents(ctx, a.ID, 3)
		if err != nil || len(ev) != 3 || !ev[0].At.Equal(now.Add(4*time.Hour)) || ev[0].Type != identity.EventLoginSucceeded || ev[0].IP != "1.2.3.4" || ev[0].Reason != "r" || ev[0].TenantID != "t1" {
			t.Fatalf("ListEvents = %+v, %v", ev, err)
		}
		n, err := s.PruneEvents(ctx, now.Add(2*time.Hour))
		if err != nil || n != 3 {
			t.Fatalf("PruneEvents = %d, %v", n, err)
		}
		if ev, _ := s.ListEvents(ctx, a.ID, 10); len(ev) != 3 {
			t.Fatalf("after prune: %d", len(ev))
		}
	})

	t.Run("MFA", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		stale, _ := s.AccountByID(ctx, a.ID)
		for _, c := range []struct {
			step int64
			want bool
		}{{100, true}, {100, false}, {99, false}, {101, true}} {
			if ok, err := s.AdvanceMFAStep(ctx, a.ID, c.step); err != nil || ok != c.want {
				t.Fatalf("AdvanceMFAStep(%d) = %v, %v", c.step, ok, err)
			}
		}
		var wins sync.WaitGroup
		var mu sync.Mutex
		won := 0
		for range 16 {
			wins.Add(1)
			go func() {
				defer wins.Done()
				if ok, _ := s.AdvanceMFAStep(ctx, a.ID, 200); ok {
					mu.Lock()
					won++
					mu.Unlock()
				}
			}()
		}
		wins.Wait()
		if won != 1 {
			t.Fatalf("%d goroutines advanced to the same step", won)
		}
		if _, err := s.AdvanceMFAStep(ctx, nitrouuid.NewString(), 1); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing account: %v", err)
		}
		// A stale copy written back keeps the anti-replay step and the authz version.
		_ = s.AssignRole(ctx, a.ID, "admin", "")
		enabled := now
		stale.MFASecret, stale.MFAEnabledAt, stale.Name = "sealed", &enabled, "Ana"
		if err := s.UpdateAccount(ctx, stale); err != nil {
			t.Fatal(err)
		}
		got, _ := s.AccountByID(ctx, a.ID)
		if got.MFALastStep != 200 || got.AuthzVersion != 1 || got.MFASecret != "sealed" || got.MFAEnabledAt == nil || !got.MFAEnabledAt.Equal(now) || got.Name != "Ana" {
			t.Fatalf("after a stale UpdateAccount: %+v", got)
		}

		if err := s.ReplaceRecoveryCodes(ctx, a.ID, []string{"h1", "h2", "h3"}, now); err != nil {
			t.Fatal(err)
		}
		use := func(h string, want bool) {
			t.Helper()
			if ok, err := s.UseRecoveryCode(ctx, a.ID, h, now); err != nil || ok != want {
				t.Fatalf("UseRecoveryCode(%s) = %v, %v; want %v", h, ok, err, want)
			}
		}
		use("h2", true)
		use("h2", false)
		use("nope", false)
		if n, _ := s.RecoveryCodesLeft(ctx, a.ID); n != 2 {
			t.Fatalf("left = %d", n)
		}
		other := newAccount(t, s, "bob@example.com")
		if ok, _ := s.UseRecoveryCode(ctx, other.ID, "h1", now); ok {
			t.Fatal("another account used ana's code")
		}
		_ = s.ReplaceRecoveryCodes(ctx, a.ID, []string{"h9"}, now)
		won = 0
		for range 16 {
			wins.Add(1)
			go func() {
				defer wins.Done()
				if ok, _ := s.UseRecoveryCode(ctx, a.ID, "h9", now); ok {
					mu.Lock()
					won++
					mu.Unlock()
				}
			}()
		}
		wins.Wait()
		if won != 1 {
			t.Fatalf("a recovery code was used %d times", won)
		}
		use("h1", false) // replaced
		_ = s.ReplaceRecoveryCodes(ctx, a.ID, nil, now)
		if n, _ := s.RecoveryCodesLeft(ctx, a.ID); n != 0 {
			t.Fatalf("left after removal = %d", n)
		}
		if err := s.ReplaceRecoveryCodes(ctx, nitrouuid.NewString(), []string{"x"}, now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("codes for a missing account: %v", err)
		}
	})

	t.Run("DeleteAccountCascades", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		sess := newSession(t, s, a.ID)
		_ = s.CreateToken(ctx, &identity.Token{ID: nitrouuid.NewString(), AccountID: a.ID, Purpose: identity.PurposeVerifyEmail, Hash: "x", ExpiresAt: now.Add(time.Hour), CreatedAt: now})
		_ = s.AssignRole(ctx, a.ID, "admin", "")
		_ = s.RecordEvent(ctx, identity.Event{Type: identity.EventLogout, AccountID: a.ID, At: now})
		_ = s.ReplaceRecoveryCodes(ctx, a.ID, []string{"rc"}, now)
		if err := s.DeleteAccount(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AccountByID(ctx, a.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("account survived")
		}
		if _, err := s.SessionByID(ctx, sess.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("session survived")
		}
		if _, err := s.ConsumeToken(ctx, identity.PurposeVerifyEmail, "x", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatal("token survived")
		}
		if roles, _ := s.RolesOf(ctx, a.ID, ""); len(roles) != 0 {
			t.Fatal("roles survived")
		}
		if ev, _ := s.ListEvents(ctx, a.ID, 10); len(ev) != 0 {
			t.Fatal("events survived")
		}
		if n, _ := s.RecoveryCodesLeft(ctx, a.ID); n != 0 {
			t.Fatal("recovery codes survived")
		}
		if err := s.DeleteAccount(ctx, a.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("second delete: %v", err)
		}
		// The address is free again.
		newAccount(t, s, "ana@example.com")
	})

	t.Run("ExternalIdentities", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		b := newAccount(t, s, "bia@example.com")
		x1 := &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: a.ID, Provider: "google", Subject: "g-1", Email: "ana@gmail.com", CreatedAt: now}
		x2 := &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: a.ID, Provider: "github", Subject: "1", CreatedAt: now.Add(time.Second)}
		for _, x := range []*identity.ExternalIdentity{x2, x1} {
			if err := s.CreateExternalIdentity(ctx, x); err != nil {
				t.Fatalf("CreateExternalIdentity: %v", err)
			}
		}
		dup := &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: b.ID, Provider: "google", Subject: "g-1", CreatedAt: now}
		if err := s.CreateExternalIdentity(ctx, dup); !errors.Is(err, identity.ErrDuplicateIdentity) {
			t.Fatalf("same subject twice: %v", err)
		}
		// The same subject at another provider is another identity.
		if err := s.CreateExternalIdentity(ctx, &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: b.ID, Provider: "gitlab", Subject: "g-1", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateExternalIdentity(ctx, &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: nitrouuid.NewString(), Provider: "google", Subject: "g-2", CreatedAt: now}); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("unknown account: %v", err)
		}
		got, err := s.ExternalIdentityBySubject(ctx, "google", "g-1")
		if err != nil || got.ID != x1.ID || got.AccountID != a.ID || got.Email != "ana@gmail.com" || !got.CreatedAt.Equal(now) {
			t.Fatalf("BySubject = %+v, %v", got, err)
		}
		if _, err := s.ExternalIdentityBySubject(ctx, "google", "G-1"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("subjects are case-sensitive: %v", err)
		}
		list, err := s.ExternalIdentitiesOf(ctx, a.ID)
		if err != nil || len(list) != 2 || list[0].ID != x1.ID || list[1].ID != x2.ID {
			t.Fatalf("IdentitiesOf = %+v, %v", list, err)
		}
		if err := s.DeleteExternalIdentity(ctx, b.ID, x1.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("delete another account's link: %v", err)
		}
		if err := s.DeleteExternalIdentity(ctx, a.ID, x1.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ExternalIdentityBySubject(ctx, "google", "g-1"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("after delete: %v", err)
		}
		if err := s.DeleteAccount(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ExternalIdentityBySubject(ctx, "github", "1"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("link survived the account: %v", err)
		}
		// Rolled back with the transaction.
		boom := errors.New("boom")
		_ = s.InTx(ctx, func(ctx context.Context) error {
			if err := s.CreateExternalIdentity(ctx, &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: b.ID, Provider: "google", Subject: "g-9", CreatedAt: now}); err != nil {
				return err
			}
			return boom
		})
		if _, err := s.ExternalIdentityBySubject(ctx, "google", "g-9"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("link survived rollback: %v", err)
		}
	})

	t.Run("Passkeys", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		b := newAccount(t, s, "bia@example.com")
		k1 := &identity.Passkey{ID: nitrouuid.NewString(), AccountID: a.ID, CredentialID: "cred-1", Name: "Phone", Credential: `{"k":1}`, Synced: true, CreatedAt: now}
		k2 := &identity.Passkey{ID: nitrouuid.NewString(), AccountID: a.ID, CredentialID: "cred-2", Name: "Key", Credential: `{"k":2}`, CreatedAt: now.Add(time.Second)}
		for _, k := range []*identity.Passkey{k2, k1} {
			if err := s.CreatePasskey(ctx, k); err != nil {
				t.Fatalf("CreatePasskey: %v", err)
			}
		}
		dup := &identity.Passkey{ID: nitrouuid.NewString(), AccountID: b.ID, CredentialID: "cred-1", Credential: "{}", CreatedAt: now}
		if err := s.CreatePasskey(ctx, dup); !errors.Is(err, identity.ErrDuplicatePasskey) {
			t.Fatalf("duplicate credential id: %v", err)
		}
		if err := s.CreatePasskey(ctx, &identity.Passkey{ID: nitrouuid.NewString(), AccountID: nitrouuid.NewString(), CredentialID: "cred-3", Credential: "{}", CreatedAt: now}); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("no account: %v", err)
		}
		got, err := s.PasskeyByCredentialID(ctx, "cred-1")
		if err != nil || got.ID != k1.ID || got.AccountID != a.ID || got.Name != "Phone" || got.Credential != `{"k":1}` || !got.Synced || got.LastUsedAt != nil || !got.CreatedAt.Equal(now) {
			t.Fatalf("PasskeyByCredentialID = %+v, %v", got, err)
		}
		if _, err := s.PasskeyByCredentialID(ctx, "CRED-1"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("lookup is case-sensitive: %v", err)
		}
		list, err := s.PasskeysOf(ctx, a.ID)
		if err != nil || len(list) != 2 || list[0].ID != k1.ID || list[1].ID != k2.ID {
			t.Fatalf("PasskeysOf = %+v, %v", list, err)
		}
		used := now.Add(time.Minute)
		got.Credential, got.Synced, got.LastUsedAt, got.Name = `{"k":9}`, false, &used, "Old phone"
		if err := s.UpdatePasskey(ctx, got); err != nil {
			t.Fatal(err)
		}
		got, _ = s.PasskeyByCredentialID(ctx, "cred-1")
		if got.Credential != `{"k":9}` || got.Synced || got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) || got.Name != "Old phone" {
			t.Fatalf("after UpdatePasskey: %+v", got)
		}
		if err := s.UpdatePasskey(ctx, &identity.Passkey{ID: nitrouuid.NewString(), Credential: "{}"}); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("update missing: %v", err)
		}
		if err := s.DeletePasskey(ctx, b.ID, k1.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("delete another account's passkey: %v", err)
		}
		if err := s.DeletePasskey(ctx, a.ID, k1.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PasskeyByCredentialID(ctx, "cred-1"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("after delete: %v", err)
		}
		boom := errors.New("boom")
		_ = s.InTx(ctx, func(ctx context.Context) error {
			if err := s.CreatePasskey(ctx, &identity.Passkey{ID: nitrouuid.NewString(), AccountID: b.ID, CredentialID: "cred-9", Credential: "{}", CreatedAt: now}); err != nil {
				return err
			}
			return boom
		})
		if _, err := s.PasskeyByCredentialID(ctx, "cred-9"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("passkey survived rollback: %v", err)
		}
		// A duplicate inside a transaction leaves it usable.
		if err := s.InTx(ctx, func(ctx context.Context) error {
			if err := s.CreatePasskey(ctx, &identity.Passkey{ID: nitrouuid.NewString(), AccountID: b.ID, CredentialID: "cred-2", Credential: "{}", CreatedAt: now}); !errors.Is(err, identity.ErrDuplicatePasskey) {
				t.Errorf("duplicate in tx: %v", err)
			}
			return s.CreatePasskey(ctx, &identity.Passkey{ID: nitrouuid.NewString(), AccountID: b.ID, CredentialID: "cred-5", Credential: "{}", CreatedAt: now})
		}); err != nil {
			t.Fatalf("tx after duplicate: %v", err)
		}
		if err := s.DeleteAccount(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PasskeyByCredentialID(ctx, "cred-2"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("passkey survived the account: %v", err)
		}
	})

	t.Run("Challenges", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		login := &identity.Challenge{ID: nitrouuid.NewString(), Purpose: identity.PurposePasskeyLogin, Hash: "h-login", State: `{"c":1}`, ExpiresAt: now.Add(5 * time.Minute), CreatedAt: now}
		reg := &identity.Challenge{ID: nitrouuid.NewString(), Purpose: identity.PurposePasskeyRegister, Hash: "h-reg", AccountID: a.ID, SessionID: "sid-1", State: `{"c":2}`, ExpiresAt: now.Add(5 * time.Minute), CreatedAt: now}
		old := &identity.Challenge{ID: nitrouuid.NewString(), Purpose: identity.PurposePasskeyLogin, Hash: "h-old", State: "{}", ExpiresAt: now.Add(time.Minute), CreatedAt: now}
		for _, c := range []*identity.Challenge{login, reg, old} {
			if err := s.CreateChallenge(ctx, c); err != nil {
				t.Fatalf("CreateChallenge: %v", err)
			}
		}
		got, err := s.ConsumeChallenge(ctx, "h-reg", now.Add(time.Minute))
		if err != nil || got.ID != reg.ID || got.Purpose != identity.PurposePasskeyRegister || got.AccountID != a.ID || got.SessionID != "sid-1" || got.State != `{"c":2}` || !got.ExpiresAt.Equal(reg.ExpiresAt) {
			t.Fatalf("ConsumeChallenge = %+v, %v", got, err)
		}
		if _, err := s.ConsumeChallenge(ctx, "h-reg", now.Add(time.Minute)); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("second consume: %v", err)
		}
		if _, err := s.ConsumeChallenge(ctx, "h-old", now.Add(time.Minute)); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("expired challenge: %v", err)
		}
		// Creating another challenge sweeps the expired ones.
		if err := s.CreateChallenge(ctx, &identity.Challenge{ID: nitrouuid.NewString(), Purpose: identity.PurposePasskeyLogin, Hash: "h-new", State: "{}", ExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConsumeChallenge(ctx, "h-login", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("expired challenge was not swept: %v", err)
		}
		// One winner under concurrency.
		if err := s.CreateChallenge(ctx, &identity.Challenge{ID: nitrouuid.NewString(), Purpose: identity.PurposePasskeyLogin, Hash: "h-race", State: "{}", ExpiresAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.ConsumeChallenge(ctx, "h-race", now); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d winners, want 1", wins)
		}
		// Account deletion takes its ceremonies.
		if err := s.CreateChallenge(ctx, &identity.Challenge{ID: nitrouuid.NewString(), Purpose: identity.PurposePasskeyRegister, Hash: "h-acct", AccountID: a.ID, State: "{}", ExpiresAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteAccount(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConsumeChallenge(ctx, "h-acct", now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("challenge survived the account: %v", err)
		}
	})

	t.Run("Organizations", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		b := newAccount(t, s, "bia@example.com")
		o := &identity.Organization{ID: nitrouuid.NewString(), Name: "Acme", CreatedBy: a.ID, CreatedAt: now, UpdatedAt: now}
		if err := s.CreateOrg(ctx, o); err != nil {
			t.Fatal(err)
		}
		got, err := s.OrgByID(ctx, o.ID)
		if err != nil || got.Name != "Acme" || got.CreatedBy != a.ID || !got.CreatedAt.Equal(now) {
			t.Fatalf("OrgByID = %+v, %v", got, err)
		}
		if _, err := s.OrgByID(ctx, nitrouuid.NewString()); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing org: %v", err)
		}
		if _, err := s.OrgByID(ctx, "not-a-uuid"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("bad id: %v", err)
		}
		got.Name, got.UpdatedAt = "Acme Inc", now.Add(time.Hour)
		if err := s.UpdateOrg(ctx, got); err != nil {
			t.Fatal(err)
		}
		if got, _ = s.OrgByID(ctx, o.ID); got.Name != "Acme Inc" || !got.UpdatedAt.Equal(now.Add(time.Hour)) {
			t.Fatalf("after UpdateOrg: %+v", got)
		}
		if err := s.UpdateOrg(ctx, &identity.Organization{ID: nitrouuid.NewString(), Name: "x"}); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("update missing: %v", err)
		}
		for _, r := range []struct{ acc, role, tenant string }{{b.ID, "member", o.ID}, {a.ID, "owner", o.ID}, {a.ID, "admin", o.ID}, {a.ID, "admin", ""}} {
			if err := s.AssignRole(ctx, r.acc, r.role, r.tenant); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := s.TenantRoles(ctx, o.ID)
		if err != nil || len(rows) != 3 {
			t.Fatalf("TenantRoles = %+v, %v", rows, err)
		}
		first := a.ID
		if b.ID < a.ID {
			first = b.ID
		}
		if rows[0].AccountID != first || rows[0].TenantID != o.ID {
			t.Fatalf("TenantRoles order: %+v", rows)
		}
		if first == a.ID && (rows[0].Role != "admin" || rows[1].Role != "owner") {
			t.Fatalf("roles not sorted: %+v", rows)
		}
	})

	t.Run("OrganizationLifecycle", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		o := &identity.Organization{ID: nitrouuid.NewString(), Name: "Acme", Slug: "acme", CreatedBy: a.ID, CreatedAt: now, UpdatedAt: now}
		if err := s.CreateOrg(ctx, o); err != nil {
			t.Fatal(err)
		}
		dup := &identity.Organization{ID: nitrouuid.NewString(), Name: "Other", Slug: "acme", CreatedAt: now, UpdatedAt: now}
		if err := s.CreateOrg(ctx, dup); !errors.Is(err, identity.ErrDuplicateSlug) {
			t.Fatalf("duplicate slug = %v", err)
		}
		// Organizations without a slug never clash.
		for range 2 {
			if err := s.CreateOrg(ctx, &identity.Organization{ID: nitrouuid.NewString(), Name: "Legacy", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatalf("empty slugs: %v", err)
			}
		}
		if got, err := s.OrgBySlug(ctx, "acme"); err != nil || got.ID != o.ID || got.Slug != "acme" {
			t.Fatalf("OrgBySlug = %+v, %v", got, err)
		}
		if _, err := s.OrgBySlug(ctx, "ghost"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing slug = %v", err)
		}
		if _, err := s.OrgBySlug(ctx, ""); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("empty slug = %v", err)
		}
		other := &identity.Organization{ID: nitrouuid.NewString(), Name: "Beta", Slug: "beta", CreatedAt: now, UpdatedAt: now}
		if err := s.CreateOrg(ctx, other); err != nil {
			t.Fatal(err)
		}
		other.Slug = "acme"
		if err := s.UpdateOrg(ctx, other); !errors.Is(err, identity.ErrDuplicateSlug) {
			t.Fatalf("update to a taken slug = %v", err)
		}
		if err := s.AssignRole(ctx, a.ID, "owner", o.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateInvitation(ctx, &identity.Invitation{ID: nitrouuid.NewString(), OrgID: o.ID, Email: "x@example.com", Role: "member", Hash: "inv-h", ExpiresAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateAPIKey(ctx, &identity.APIKey{ID: nitrouuid.NewString(), OrgID: o.ID, Name: "k", Hash: "key-h", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		del := now.Add(time.Minute)
		got, _ := s.OrgByID(ctx, o.ID)
		got.DeletedAt, got.DeletedBy = &del, a.ID
		got.DeletedRoles = []identity.RoleAssignment{{AccountID: a.ID, Role: "owner", TenantID: o.ID}}
		if err := s.UpdateOrg(ctx, got); err != nil {
			t.Fatal(err)
		}
		got, err := s.OrgByID(ctx, o.ID)
		if err != nil {
			t.Fatalf("OrgByID after delete: %v", err)
		}
		if got.DeletedAt == nil || !got.DeletedAt.Equal(del) || got.DeletedBy != a.ID || len(got.DeletedRoles) != 1 || got.DeletedRoles[0].Role != "owner" {
			t.Fatalf("deleted org = %+v", got)
		}
		if list, err := s.DeletedOrgs(ctx, now, now.Add(time.Hour), 10); err != nil || len(list) != 1 || list[0].ID != o.ID {
			t.Fatalf("DeletedOrgs = %d, %v", len(list), err)
		}
		if list, _ := s.DeletedOrgs(ctx, now.Add(2*time.Minute), now.Add(time.Hour), 10); len(list) != 0 {
			t.Fatalf("DeletedOrgs after the deletion = %d", len(list))
		}
		if list, _ := s.DeletedOrgs(ctx, time.Time{}, del, 10); len(list) != 0 {
			t.Fatalf("DeletedOrgs before is exclusive: %d", len(list))
		}
		if err := s.PurgeOrg(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.OrgByID(ctx, o.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("purged org = %v", err)
		}
		if rows, _ := s.TenantRoles(ctx, o.ID); len(rows) != 0 {
			t.Fatalf("roles left = %d", len(rows))
		}
		if _, err := s.InvitationByHash(ctx, "inv-h"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("invitation left = %v", err)
		}
		if _, err := s.APIKeyByHash(ctx, "key-h"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("api key left = %v", err)
		}
		if err := s.PurgeOrg(ctx, o.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("purge twice = %v", err)
		}
		// The slug is free again.
		if err := s.CreateOrg(ctx, &identity.Organization{ID: nitrouuid.NewString(), Name: "New", Slug: "acme", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("reuse slug = %v", err)
		}
	})

	t.Run("ListOrgs", func(t *testing.T) {
		s := newStore(t)
		l, ok := s.(identity.OrgLister)
		if !ok {
			t.Skip("the store does not implement OrgLister")
		}
		var ids []string
		for i := range 4 {
			// Two share a creation time: the id breaks the tie.
			at := now.Add(time.Duration(i/2) * time.Minute)
			o := &identity.Organization{ID: nitrouuid.NewString(), Name: "Org", CreatedAt: at, UpdatedAt: at}
			if err := s.CreateOrg(ctx, o); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, o.ID)
		}
		slices.Sort(ids[:2])
		slices.Sort(ids[2:])
		page := func(after string, limit int) []string {
			t.Helper()
			list, err := l.ListOrgs(ctx, after, limit)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, o := range list {
				out = append(out, o.ID)
			}
			return out
		}
		if got := page("", 3); !slices.Equal(got, ids[:3]) {
			t.Fatalf("first page = %v, want %v", got, ids[:3])
		}
		if got := page(ids[0], 2); !slices.Equal(got, ids[1:3]) {
			t.Fatalf("second page = %v, want %v", got, ids[1:3])
		}
		if got := page(nitrouuid.NewString(), 10); len(got) != 0 {
			t.Fatalf("unknown cursor = %v", got)
		}
		del := now.Add(time.Hour)
		gone, err := s.OrgByID(ctx, ids[1])
		if err != nil {
			t.Fatal(err)
		}
		gone.DeletedAt = &del
		if err := s.UpdateOrg(ctx, gone); err != nil {
			t.Fatal(err)
		}
		if got := page("", 10); !slices.Equal(got, []string{ids[0], ids[2], ids[3]}) {
			t.Fatalf("deleted organizations are listed: %v", got)
		}
	})

	t.Run("Invitations", func(t *testing.T) {
		s := newStore(t)
		a := newAccount(t, s, "ana@example.com")
		o := &identity.Organization{ID: nitrouuid.NewString(), Name: "Acme", CreatedAt: now, UpdatedAt: now}
		o2 := &identity.Organization{ID: nitrouuid.NewString(), Name: "Other", CreatedAt: now, UpdatedAt: now}
		for _, x := range []*identity.Organization{o, o2} {
			if err := s.CreateOrg(ctx, x); err != nil {
				t.Fatal(err)
			}
		}
		inv := func(org, email, hash string, at time.Time) *identity.Invitation {
			return &identity.Invitation{ID: nitrouuid.NewString(), OrgID: org, Email: email, Role: "member", Hash: hash, InvitedBy: a.ID, ExpiresAt: at.Add(time.Hour), CreatedAt: at}
		}
		i1 := inv(o.ID, "bia@example.com", "h1", now)
		i2 := inv(o.ID, "cid@example.com", "h2", now.Add(time.Second))
		i3 := inv(o2.ID, "bia@example.com", "h3", now)
		for _, x := range []*identity.Invitation{i2, i1, i3} {
			if err := s.CreateInvitation(ctx, x); err != nil {
				t.Fatal(err)
			}
		}
		list, err := s.InvitationsOf(ctx, o.ID)
		if err != nil || len(list) != 2 || list[0].ID != i1.ID || list[1].ID != i2.ID {
			t.Fatalf("InvitationsOf = %+v, %v", list, err)
		}
		// A new invitation to the same address replaces the pending one.
		i4 := inv(o.ID, "bia@example.com", "h4", now.Add(2*time.Second))
		if err := s.CreateInvitation(ctx, i4); err != nil {
			t.Fatal(err)
		}
		if _, err := s.InvitationByHash(ctx, "h1"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("replaced invitation: %v", err)
		}
		if _, err := s.InvitationByHash(ctx, "h3"); err != nil {
			t.Fatalf("other org's invitation: %v", err)
		}
		got, err := s.InvitationByHash(ctx, "h4")
		if err != nil || got.ID != i4.ID || got.OrgID != o.ID || got.Email != "bia@example.com" || got.Role != "member" || got.InvitedBy != a.ID || got.AcceptedAt != nil || !got.ExpiresAt.Equal(now.Add(2*time.Second+time.Hour)) {
			t.Fatalf("InvitationByHash = %+v, %v", got, err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if ok, err := s.AcceptInvitation(ctx, i4.ID, now); err == nil && ok {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d winners accepting one invitation", wins)
		}
		if got, _ := s.InvitationByHash(ctx, "h4"); got.AcceptedAt == nil {
			t.Fatal("AcceptedAt not set")
		}
		if list, _ := s.InvitationsOf(ctx, o.ID); len(list) != 1 || list[0].ID != i2.ID {
			t.Fatalf("accepted still pending: %+v", list)
		}
		if err := s.DeleteInvitation(ctx, o.ID, i4.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("delete accepted: %v", err)
		}
		if err := s.DeleteInvitation(ctx, o2.ID, i2.ID); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("delete through another org: %v", err)
		}
		if err := s.DeleteInvitation(ctx, o.ID, i2.ID); err != nil {
			t.Fatal(err)
		}
		if list, _ := s.InvitationsOf(ctx, o.ID); len(list) != 0 {
			t.Fatalf("after delete: %+v", list)
		}
	})

	t.Run("APIKeys", func(t *testing.T) {
		s := newStore(t)
		o := &identity.Organization{ID: nitrouuid.NewString(), Name: "Acme", CreatedAt: now, UpdatedAt: now}
		o2 := &identity.Organization{ID: nitrouuid.NewString(), Name: "Other", CreatedAt: now, UpdatedAt: now}
		for _, x := range []*identity.Organization{o, o2} {
			if err := s.CreateOrg(ctx, x); err != nil {
				t.Fatal(err)
			}
		}
		exp := now.Add(24 * time.Hour)
		k1 := &identity.APIKey{ID: nitrouuid.NewString(), OrgID: o.ID, Name: "CI", Hash: "kh1", Hint: "abcd", Permissions: []string{"posts.read", "posts.write"}, CreatedBy: "acc", ExpiresAt: &exp, CreatedAt: now}
		k2 := &identity.APIKey{ID: nitrouuid.NewString(), OrgID: o.ID, Name: "Bot", Hash: "kh2", Permissions: []string{"posts.read"}, CreatedAt: now.Add(time.Second)}
		for _, k := range []*identity.APIKey{k2, k1} {
			if err := s.CreateAPIKey(ctx, k); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.APIKeyByHash(ctx, "kh1")
		if err != nil || got.ID != k1.ID || got.OrgID != o.ID || got.Name != "CI" || got.Hint != "abcd" || !slices.Equal(got.Permissions, k1.Permissions) ||
			got.CreatedBy != "acc" || got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) || got.RevokedAt != nil || got.LastUsedAt != nil {
			t.Fatalf("APIKeyByHash = %+v, %v", got, err)
		}
		if _, err := s.APIKeyByHash(ctx, "nope"); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("missing key: %v", err)
		}
		list, err := s.APIKeysOf(ctx, o.ID)
		if err != nil || len(list) != 2 || list[0].ID != k1.ID || list[1].ID != k2.ID {
			t.Fatalf("APIKeysOf = %+v, %v", list, err)
		}
		if err := s.TouchAPIKey(ctx, k2.ID, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.APIKeyByHash(ctx, "kh2"); got.LastUsedAt == nil || !got.LastUsedAt.Equal(now.Add(time.Minute)) {
			t.Fatalf("LastUsedAt = %v", got.LastUsedAt)
		}
		if err := s.RevokeAPIKey(ctx, o2.ID, k1.ID, now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("revoke through another org: %v", err)
		}
		if err := s.RevokeAPIKey(ctx, o.ID, k1.ID, now); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeAPIKey(ctx, o.ID, k1.ID, now); !errors.Is(err, identity.ErrRecordNotFound) {
			t.Fatalf("revoke twice: %v", err)
		}
		if got, _ := s.APIKeyByHash(ctx, "kh1"); got.RevokedAt == nil {
			t.Fatal("RevokedAt not set")
		}
		if list, _ := s.APIKeysOf(ctx, o.ID); len(list) != 1 || list[0].ID != k2.ID {
			t.Fatalf("revoked still listed: %+v", list)
		}
	})

	t.Run("Transactions", func(t *testing.T) {
		s := newStore(t)
		keep := newAccount(t, s, "keep@example.com")
		boom := errors.New("boom")
		committed := false
		err := s.InTx(ctx, func(ctx context.Context) error {
			_ = s.CreateSession(ctx, &identity.Session{ID: nitrouuid.NewString(), AccountID: keep.ID, Kind: identity.KindCookie, CreatedAt: now, LastUsedAt: now, IdleExpiresAt: now, AbsExpiresAt: now})
			k, _ := s.AccountByID(ctx, keep.ID)
			k.Name = "changed"
			if err := s.UpdateAccount(ctx, k); err != nil {
				return err
			}
			if err := s.AssignRole(ctx, keep.ID, "admin", ""); err != nil {
				return err
			}
			domain.AfterCommit(ctx, func(context.Context) { committed = true })
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("InTx = %v", err)
		}
		if committed {
			t.Fatal("AfterCommit ran on rollback")
		}
		k, _ := s.AccountByID(ctx, keep.ID)
		if k.Name != "Ana" || k.AuthzVersion != 0 {
			t.Fatalf("update survived rollback: %+v", k)
		}
		if list, _ := s.ListSessions(ctx, keep.ID); len(list) != 0 {
			t.Fatal("session survived rollback")
		}
		if err := s.InTx(ctx, func(ctx context.Context) error {
			domain.AfterCommit(ctx, func(context.Context) { committed = true })
			k.Name = "committed"
			return s.UpdateAccount(ctx, k)
		}); err != nil {
			t.Fatal(err)
		}
		if k2, _ := s.AccountByID(ctx, keep.ID); k2.Name != "committed" || !committed {
			t.Fatalf("commit: %+v, AfterCommit %v", k2, committed)
		}
	})
}
