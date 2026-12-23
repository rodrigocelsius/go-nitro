package identity

import (
	"context"
	"errors"
	"strings"
	"time"
)

// account loads the principal's account; a vanished account ends the session.
func (id *Identity) account(ctx context.Context, p *Principal) (*Account, error) {
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	a, err := id.store.AccountByID(ctx, p.AccountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrSessionRevoked
	}
	if err != nil {
		return nil, internal(err)
	}
	return a, nil
}

// currentSession loads the principal's session fresh from the store (never
// the bearer cache): sudo and revocation decisions need the latest state.
func (id *Identity) currentSession(ctx context.Context, p *Principal) (*Session, error) {
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	s, err := id.liveSession(ctx, p.SessionID)
	if err != nil {
		return nil, err
	}
	if s.AccountID != p.AccountID {
		return nil, ErrSessionRevoked
	}
	return s, nil
}

// requireSudo fails with ErrReauthRequired outside the sudo window.
func (id *Identity) requireSudo(ctx context.Context, p *Principal) (*Session, error) {
	s, err := id.currentSession(ctx, p)
	if err != nil {
		return nil, err
	}
	if !s.Sudo(id.now()) {
		return nil, ErrReauthRequired
	}
	return s, nil
}

// Me returns the caller's account and roles in the active tenant.
func (id *Identity) Me(ctx context.Context, p *Principal) (*Account, []string, error) {
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	roles, err := id.principalRoles(ctx, a.ID, p.TenantID, p)
	if err != nil {
		return nil, nil, internal(err)
	}
	return a, roles, nil
}

// UpdateMe changes the caller's display name.
func (id *Identity) UpdateMe(ctx context.Context, p *Principal, name string) (*Account, error) {
	ctx, sp := span(ctx, "update_me")
	defer sp.End()
	n, ok := normalizeName(name)
	if !ok {
		return nil, invalidInput("name is too long or has invalid characters")
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if a.Name == n {
		return a, nil
	}
	a.Name, a.UpdatedAt = n, id.now()
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventProfileUpdated, AccountID: a.ID, SessionID: p.SessionID})
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return a, nil
}

// checkPassword verifies the caller's password, counting failures against
// the account so a stolen session cannot brute-force it.
func (id *Identity) checkPassword(ctx context.Context, a *Account, password string) error {
	key := "password:" + a.ID
	if blocked, retry, err := id.limiter.Exceeded(ctx, key, id.cfg.LoginMaxFailures); err != nil {
		return internal(err)
	} else if blocked {
		return tooMany(retry)
	}
	pw, ok := NormalizePassword(password)
	if ok && len(password) <= id.cfg.Password.maxBytes() {
		if match, _, err := id.hasher.Verify(pw, a.PasswordHash); err == nil && match {
			_ = id.limiter.Reset(ctx, key)
			return nil
		}
	}
	_, _, _ = id.limiter.Allow(ctx, key, id.cfg.LoginMaxFailures, id.cfg.LoginFailureWindow)
	return ErrInvalidCredentials
}

// ConfirmPassword re-authenticates the caller and opens the sudo window on
// the current session; it returns when the window closes.
func (id *Identity) ConfirmPassword(ctx context.Context, p *Principal, password string, m Meta) (time.Time, error) {
	ctx, sp := span(ctx, "confirm_password")
	defer sp.End()
	a, err := id.account(ctx, p)
	if err != nil {
		return time.Time{}, err
	}
	if err := id.checkPassword(ctx, a, password); err != nil {
		return time.Time{}, err
	}
	var until time.Time
	for range 3 {
		s, err := id.currentSession(ctx, p)
		if err != nil {
			return time.Time{}, err
		}
		until = id.now().Add(id.cfg.SudoTTL)
		s.SudoUntil = until
		err = id.store.UpdateSession(ctx, s)
		if errors.Is(err, ErrStaleSession) {
			continue
		}
		if err != nil {
			return time.Time{}, internal(err)
		}
		id.emit(ctx, Event{Type: EventSudoConfirmed, AccountID: a.ID, SessionID: s.ID, IP: m.IP, UserAgent: m.UserAgent})
		return until, nil
	}
	return time.Time{}, internal(ErrStaleSession)
}

// ChangePassword replaces the caller's password after checking the current
// one. Every other session is signed out and the current one is renewed
// under a new id; the returned credentials replace the client's.
func (id *Identity) ChangePassword(ctx context.Context, p *Principal, current, next string, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "change_password")
	defer sp.End()
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if err := id.checkPassword(ctx, a, current); err != nil {
		return nil, err
	}
	if err := id.cfg.Password.Check(ctx, next, a.Email, a.Name); err != nil {
		return nil, err
	}
	pw, _ := NormalizePassword(next)
	hash, err := id.hasher.Hash(pw)
	if err != nil {
		return nil, internal(err)
	}
	old, err := id.currentSession(ctx, p)
	if err != nil {
		return nil, err
	}
	var creds *Credentials
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		now := id.now()
		a.PasswordHash, a.SessionsSince, a.UpdatedAt = hash, now, now
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		if _, err := id.store.RevokeSessions(ctx, a.ID, "", RevokePasswordChg, now); err != nil {
			return err
		}
		if err := id.store.DeleteTokens(ctx, a.ID, PurposeResetPassword); err != nil {
			return err
		}
		c, err := id.startSession(ctx, a, old.Kind, old.Remember, old.AMR, m)
		if err != nil {
			return err
		}
		creds = c
		id.sendMail(ctx, MailPasswordChanged, a.Email, a.Name, "", "")
		id.emit(ctx, Event{Type: EventPasswordChanged, AccountID: a.ID, SessionID: c.Session.ID, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	id.cache.forgetAccount(a.ID)
	if err != nil {
		return nil, internal(err)
	}
	return creds, nil
}

// ChangeEmail starts an address change (sudo required): a confirmation link
// goes to the new address; nothing changes until it is used. A taken
// address answers nil too, without a link, so it reveals nothing.
func (id *Identity) ChangeEmail(ctx context.Context, p *Principal, newEmail string, m Meta) error {
	ctx, sp := span(ctx, "change_email")
	defer sp.End()
	email := NormalizeEmail(newEmail)
	if email == "" {
		return invalidInput("a valid email address is required")
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return err
	}
	if email == a.Email {
		return invalidInput("this is already your email address")
	}
	if _, err := id.store.AccountByEmail(ctx, email); err == nil {
		return nil
	} else if !errors.Is(err, ErrRecordNotFound) {
		return internal(err)
	}
	if !id.allowMail(ctx, email) {
		return nil
	}
	return internal(id.store.InTx(ctx, func(ctx context.Context) error {
		secret, err := id.issueToken(ctx, a, PurposeChangeEmail, id.cfg.ChangeEmailTTL, email)
		if err != nil {
			return err
		}
		id.sendMail(ctx, MailConfirmEmailChange, email, a.Name, id.cfg.link(id.cfg.Links.ConfirmEmail, secret), email)
		id.emit(ctx, Event{Type: EventEmailChangeAsked, AccountID: a.ID, SessionID: p.SessionID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	}))
}

// ConfirmEmailChange redeems a change link: the account takes the new
// address (verified) and the old address is told.
func (id *Identity) ConfirmEmailChange(ctx context.Context, token string) error {
	ctx, sp := span(ctx, "confirm_email_change")
	defer sp.End()
	var a *Account
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		t, err := id.consume(ctx, PurposeChangeEmail, token)
		if err != nil {
			return err
		}
		a, err = id.store.AccountByID(ctx, t.AccountID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrTokenInvalid
		}
		if err != nil {
			return err
		}
		oldEmail, newEmail := a.Email, NormalizeEmail(t.Payload)
		if newEmail == "" {
			return ErrTokenInvalid
		}
		now := id.now()
		a.Email, a.EmailVerifiedAt, a.UpdatedAt = newEmail, &now, now
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			if errors.Is(err, ErrDuplicateEmail) {
				return ErrEmailTaken
			}
			return err
		}
		id.sendMail(ctx, MailEmailChanged, oldEmail, a.Name, "", newEmail)
		id.emit(ctx, Event{Type: EventEmailChanged, AccountID: a.ID, Email: newEmail, Reason: "from " + oldEmail})
		return nil
	})
	if err != nil {
		return internal(err)
	}
	id.cache.forgetAccount(a.ID)
	return nil
}

// Sessions lists the caller's active sessions, newest first.
func (id *Identity) Sessions(ctx context.Context, p *Principal) ([]*Session, error) {
	all, err := id.store.ListSessions(ctx, p.AccountID)
	if err != nil {
		return nil, internal(err)
	}
	now := id.now()
	out := all[:0]
	for _, s := range all {
		if s.Active(now) {
			out = append(out, s)
		}
	}
	return out, nil
}

// RevokeSession signs out one of the caller's sessions (ErrNotFound for a
// session of another account, so ids cannot be probed).
func (id *Identity) RevokeSession(ctx context.Context, p *Principal, sid string, m Meta) error {
	ctx, sp := span(ctx, "revoke_session")
	defer sp.End()
	s, err := id.store.SessionByID(ctx, sid)
	if errors.Is(err, ErrRecordNotFound) || (err == nil && (s.AccountID != p.AccountID || s.RevokedAt != nil)) {
		return ErrNotFound
	}
	if err != nil {
		return internal(err)
	}
	if err := id.revoke(ctx, sid, RevokeUser); err != nil {
		return err
	}
	id.emit(ctx, Event{Type: EventSessionRevoked, AccountID: p.AccountID, SessionID: sid, IP: m.IP, UserAgent: m.UserAgent, Reason: RevokeUser})
	return nil
}

// DeleteAccount deletes the caller's account (sudo required). confirmEmail
// must repeat the account's address. Hooks.OnDeleteAccount runs in the same
// transaction so the app removes its data too.
func (id *Identity) DeleteAccount(ctx context.Context, p *Principal, confirmEmail string, m Meta) error {
	ctx, sp := span(ctx, "delete_account")
	defer sp.End()
	if _, err := id.requireSudo(ctx, p); err != nil {
		return err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return err
	}
	if NormalizeEmail(confirmEmail) != a.Email {
		return invalidInput("type your email address to confirm")
	}
	if orgs, err := id.soleOwnerOf(ctx, a.ID); err != nil {
		return internal(err)
	} else if len(orgs) > 0 {
		return ErrLastOwner
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if id.hooks.OnDeleteAccount != nil {
			if err := id.hooks.OnDeleteAccount(ctx, a.clone()); err != nil {
				return err
			}
		}
		if err := id.store.DeleteAccount(ctx, a.ID); err != nil {
			return err
		}
		id.sendMail(ctx, MailAccountDeleted, a.Email, a.Name, "", "")
		id.emit(ctx, Event{Type: EventAccountDeleted, AccountID: a.ID, SessionID: p.SessionID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	id.cache.forgetAccount(a.ID)
	return internal(err)
}

// EndSessions revokes every session of an account, as an administrator:
// the tokens already issued stop working at once, even where a role is
// read from them (an operator demoted, an account suspected to be
// compromised). The account stays active and can sign in again. It
// returns how many sessions it revoked.
func (id *Identity) EndSessions(ctx context.Context, accountID, reason string) (int, error) {
	ctx, sp := span(ctx, "end_sessions")
	defer sp.End()
	var n int
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		a, err := id.store.AccountByID(ctx, accountID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := id.now()
		a.SessionsSince, a.UpdatedAt = now, now
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		if n, err = id.store.RevokeSessions(ctx, a.ID, "", RevokeEnded, now); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventLogoutAll, AccountID: a.ID, Email: a.Email, Reason: reason})
		return nil
	})
	id.cache.forgetAccount(accountID)
	id.azCache.forget(accountID)
	return n, internal(err)
}

// ErrTenantSessionsUnsupported is returned by EndTenantSessions when the
// Store does not implement TenantSessionStore.
var ErrTenantSessionsUnsupported = errors.New("identity: the store cannot revoke sessions by tenant")

// EndTenantSessions revokes the sessions whose active tenant is tenantID:
// every one when accountID is empty (a suspended or deleted tenant), else only
// that account's (its access to the tenant was blocked or removed). Sessions
// of the same accounts in other tenants stay. reason defaults to RevokeEnded.
// Cookie and refresh use stop at once; bearer access tokens stop at their
// next session check (at once on this replica, within SessionCacheTTL on the
// others). It emits EventSessionRevoked per session and returns how many
// sessions it revoked. Joins a transaction of ctx on the same database.
func (id *Identity) EndTenantSessions(ctx context.Context, tenantID, accountID, reason string) (int, error) {
	ctx, sp := span(ctx, "end_tenant_sessions")
	defer sp.End()
	if tenantID == "" {
		return 0, ErrInvalidInput
	}
	ts, ok := id.store.(TenantSessionStore)
	if !ok {
		return 0, ErrTenantSessionsUnsupported
	}
	if reason == "" {
		reason = RevokeEnded
	}
	ids, err := ts.RevokeTenantSessions(ctx, tenantID, accountID, reason, id.now())
	if err != nil {
		return 0, internal(err)
	}
	id.cache.forget(ids...)
	for _, sid := range ids {
		id.emit(ctx, Event{Type: EventSessionRevoked, AccountID: accountID, SessionID: sid, TenantID: tenantID, Reason: reason})
	}
	return len(ids), nil
}

// DisableAccount blocks sign-in and revokes every session (admin action).
func (id *Identity) DisableAccount(ctx context.Context, accountID string) error {
	return id.setStatus(ctx, accountID, StatusDisabled)
}

// EnableAccount lets a disabled account sign in again (admin action).
func (id *Identity) EnableAccount(ctx context.Context, accountID string) error {
	return id.setStatus(ctx, accountID, StatusActive)
}

func (id *Identity) setStatus(ctx context.Context, accountID string, st AccountStatus) error {
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		a, err := id.store.AccountByID(ctx, accountID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if a.Status == st {
			return nil
		}
		now := id.now()
		a.Status, a.UpdatedAt = st, now
		ev := EventAccountEnabled
		if st == StatusDisabled {
			ev = EventAccountDisabled
			a.SessionsSince = now
			if _, err := id.store.RevokeSessions(ctx, a.ID, "", RevokeDisabled, now); err != nil {
				return err
			}
		}
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: ev, AccountID: a.ID, Email: a.Email})
		return nil
	})
	id.cache.forgetAccount(accountID)
	id.azCache.forget(accountID)
	return internal(err)
}

// AccountByEmail finds an account by address (admin tooling, tests).
func (id *Identity) AccountByEmail(ctx context.Context, email string) (*Account, error) {
	a, err := id.store.AccountByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return a, internal(err)
}

// AccountByID finds an account by id (admin tooling, notification
// resolvers). ErrNotFound when there is none.
func (id *Identity) AccountByID(ctx context.Context, accountID string) (*Account, error) {
	a, err := id.store.AccountByID(ctx, accountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return a, internal(err)
}
