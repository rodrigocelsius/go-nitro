package identity

import (
	"context"
	"errors"
	"time"
)

// RegisterInput is the sign-up form.
type RegisterInput struct {
	Email    string
	Password string
	Name     string
}

// Register creates an unverified account and sends the verification link.
// It returns nil for an address that already has an account too (that
// address receives a notice instead), so the response never reveals which
// addresses are registered. Only invalid input and server failures error.
func (id *Identity) Register(ctx context.Context, in RegisterInput, m Meta) error {
	ctx, sp := span(ctx, "register")
	defer sp.End()
	email := NormalizeEmail(in.Email)
	if email == "" {
		return invalidInput("a valid email address is required")
	}
	name, ok := normalizeName(in.Name)
	if !ok {
		return invalidInput("name is too long or has invalid characters")
	}
	if err := id.cfg.Password.Check(ctx, in.Password, email, name); err != nil {
		return err
	}
	pw, _ := NormalizePassword(in.Password)
	// Hash before looking the address up: both paths cost the same.
	hash, err := id.hasher.Hash(pw)
	if err != nil {
		return internal(err)
	}

	existing, err := id.store.AccountByEmail(ctx, email)
	switch {
	case err == nil:
		id.notifyExisting(ctx, existing)
		return nil
	case !errors.Is(err, ErrRecordNotFound):
		return internal(err)
	}

	now := id.now()
	a := &Account{
		ID:           newID(),
		Email:        email,
		Name:         name,
		PasswordHash: hash,
		Status:       StatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateAccount(ctx, a); err != nil {
			return err
		}
		if id.hooks.OnRegister != nil {
			if err := id.hooks.OnRegister(ctx, a.clone()); err != nil {
				return err
			}
		}
		if err := id.sendVerification(ctx, a); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventRegistered, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	if errors.Is(err, ErrDuplicateEmail) {
		// Lost a race with a concurrent registration of the same address.
		return nil
	}
	return internal(err)
}

// notifyExisting answers a sign-up for a registered address: unverified
// accounts get a new verification link, verified ones a notice.
func (id *Identity) notifyExisting(ctx context.Context, a *Account) {
	if !id.allowMail(ctx, a.Email) {
		return
	}
	if !a.EmailVerified() {
		if err := id.sendVerification(ctx, a); err != nil {
			id.log.Error("identity: resend verification", "err", err)
		}
		return
	}
	id.sendMail(ctx, MailAccountExists, a.Email, a.Name, "", "")
}

// issueToken stores a one-time token for a and returns its secret.
func (id *Identity) issueToken(ctx context.Context, a *Account, purpose TokenPurpose, ttl time.Duration, payload string) (string, error) {
	secret := randomToken()
	now := id.now()
	err := id.store.CreateToken(ctx, &Token{
		ID:        newID(),
		AccountID: a.ID,
		Purpose:   purpose,
		Hash:      hashSecret(secret),
		Payload:   payload,
		ExpiresAt: now.Add(ttl),
		CreatedAt: now,
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

func (id *Identity) sendVerification(ctx context.Context, a *Account) error {
	secret, err := id.issueToken(ctx, a, PurposeVerifyEmail, id.cfg.VerifyEmailTTL, "")
	if err != nil {
		return err
	}
	id.sendMail(ctx, MailVerifyEmail, a.Email, a.Name, id.cfg.link(id.cfg.Links.VerifyEmail, secret), "")
	return nil
}

// consume redeems a one-time token secret for purpose.
func (id *Identity) consume(ctx context.Context, purpose TokenPurpose, secret string) (*Token, error) {
	if !validTokenShape(secret) {
		return nil, ErrTokenInvalid
	}
	t, err := id.store.ConsumeToken(ctx, purpose, hashSecret(secret), id.now())
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, internal(err)
	}
	return t, nil
}

// VerifyEmail redeems a verification token.
func (id *Identity) VerifyEmail(ctx context.Context, token string) error {
	ctx, sp := span(ctx, "verify_email")
	defer sp.End()
	return internal(id.store.InTx(ctx, func(ctx context.Context) error {
		t, err := id.consume(ctx, PurposeVerifyEmail, token)
		if err != nil {
			return err
		}
		a, err := id.store.AccountByID(ctx, t.AccountID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrTokenInvalid
		}
		if err != nil {
			return err
		}
		if a.EmailVerified() {
			return nil
		}
		now := id.now()
		a.EmailVerifiedAt, a.UpdatedAt = &now, now
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventEmailVerified, AccountID: a.ID, Email: a.Email})
		return nil
	}))
}

// ResendVerification sends a new link to an unverified account. It returns
// nil whatever the address, so it reveals nothing.
func (id *Identity) ResendVerification(ctx context.Context, email string) error {
	ctx, sp := span(ctx, "resend_verification")
	defer sp.End()
	email = NormalizeEmail(email)
	if email == "" {
		return invalidInput("a valid email address is required")
	}
	a, err := id.store.AccountByEmail(ctx, email)
	if errors.Is(err, ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return internal(err)
	}
	if a.EmailVerified() || !a.Active() || !id.allowMail(ctx, email) {
		return nil
	}
	return internal(id.store.InTx(ctx, func(ctx context.Context) error { return id.sendVerification(ctx, a) }))
}

// LoginInput is the sign-in form.
type LoginInput struct {
	Email    string
	Password string
	Remember bool
	// Kind selects cookie (browser) or token (API/mobile) credentials.
	Kind SessionKind
}

// Login checks the password and starts a session. Unknown address, wrong
// password and disabled account all answer ErrInvalidCredentials after the
// same work; an account that failed too often answers ErrTooManyAttempts.
func (id *Identity) Login(ctx context.Context, in LoginInput, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "login")
	defer sp.End()
	if in.Kind != KindCookie && in.Kind != KindToken {
		in.Kind = KindToken
	}
	a, pw, rehash, err := id.passwordAccount(ctx, in.Email, in.Password, m)
	if err != nil {
		return nil, err
	}
	if !a.EmailVerified() && !id.cfg.SkipEmailVerification {
		return nil, ErrEmailNotVerified
	}
	_ = id.limiter.Reset(ctx, "login:"+NormalizeEmail(in.Email))

	newHash := ""
	if rehash {
		if h, err := id.hasher.Hash(pw); err == nil {
			newHash = h
		}
	}
	if a.MFAEnabled() {
		if newHash != "" {
			a.PasswordHash = newHash
			if err := id.store.UpdateAccount(ctx, a); err != nil {
				return nil, internal(err)
			}
		}
		return nil, id.challenge(a, in.Kind, in.Remember, AMRPassword)
	}
	return id.finishLogin(ctx, a, in.Kind, in.Remember, []string{AMRPassword}, newHash, m)
}

// passwordAccount checks email and password under the login limiter (failures
// count toward LoginMaxFailures and emit EventLoginFailed) and returns the
// active account, the normalized password and whether its hash needs rehashing.
// Any mismatch is ErrInvalidCredentials, timed like a real check.
func (id *Identity) passwordAccount(ctx context.Context, rawEmail, password string, m Meta) (*Account, string, bool, error) {
	email := NormalizeEmail(rawEmail)
	pw, okPW := NormalizePassword(password)
	if email == "" || !okPW || len(password) > id.cfg.Password.maxBytes() {
		return nil, "", false, ErrInvalidCredentials
	}
	key := "login:" + email
	if blocked, retry, err := id.limiter.Exceeded(ctx, key, id.cfg.LoginMaxFailures); err != nil {
		return nil, "", false, internal(err)
	} else if blocked {
		return nil, "", false, tooMany(retry)
	}
	fail := func(accountID, reason string) (*Account, string, bool, error) {
		if _, _, err := id.limiter.Allow(ctx, key, id.cfg.LoginMaxFailures, id.cfg.LoginFailureWindow); err != nil {
			id.log.Error("identity: limiter", "err", err)
		}
		id.emit(ctx, Event{Type: EventLoginFailed, AccountID: accountID, Email: email, IP: m.IP, UserAgent: m.UserAgent, Reason: reason})
		return nil, "", false, ErrInvalidCredentials
	}
	a, err := id.store.AccountByEmail(ctx, email)
	if errors.Is(err, ErrRecordNotFound) {
		_, _, _ = id.hasher.Verify(pw, id.dummy())
		return fail("", "unknown_email")
	}
	if err != nil {
		return nil, "", false, internal(err)
	}
	ok, rehash, err := id.hasher.Verify(pw, a.PasswordHash)
	if err != nil && !errors.Is(err, errMalformedHash) {
		return nil, "", false, internal(err)
	}
	if !ok {
		return fail(a.ID, "bad_password")
	}
	if !a.Active() {
		return fail(a.ID, "disabled")
	}
	return a, pw, rehash, nil
}

// VerifyCredentials checks an account's e-mail and password without starting a
// session, for flows where an existing account proves it is the one being
// linked (an app's own sign-up that finds the e-mail taken). It shares the
// login limiter: failures count toward LoginMaxFailures, and too many answer
// 429. A wrong e-mail, a wrong password and a disabled account are all
// ErrInvalidCredentials. The e-mail need not be verified, and a second factor
// is not asked: the account still needs both to sign in.
func (id *Identity) VerifyCredentials(ctx context.Context, email, password string, m Meta) (*Account, error) {
	ctx, sp := span(ctx, "verify_credentials")
	defer sp.End()
	a, _, _, err := id.passwordAccount(ctx, email, password, m)
	if err != nil {
		return nil, err
	}
	_ = id.limiter.Reset(ctx, "login:"+NormalizeEmail(email))
	return a, nil
}

// finishLogin records the sign-in and starts the session.
func (id *Identity) finishLogin(ctx context.Context, a *Account, kind SessionKind, remember bool, amr []string, newHash string, m Meta) (*Credentials, error) {
	if err := id.checkSignIn(ctx, a, amr); err != nil {
		id.emit(ctx, Event{Type: EventLoginFailed, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: "policy"})
		return nil, err
	}
	var creds *Credentials
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		now := id.now()
		if newHash != "" {
			a.PasswordHash = newHash
		}
		a.LastSignInAt, a.UpdatedAt = &now, now
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		c, err := id.startSession(ctx, a, kind, remember, amr, m)
		if err != nil {
			return err
		}
		creds = c
		id.emit(ctx, Event{Type: EventLoginSucceeded, AccountID: a.ID, SessionID: c.Session.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return creds, nil
}

// Refresh rotates a refresh token and issues a new access token. Presenting
// a token that was already rotated (outside RefreshReuseGrace) means it was
// copied: the session is revoked and EventRefreshReused is published.
// A session delegated to an OAuth client refreshes only through
// RefreshClient.
func (id *Identity) Refresh(ctx context.Context, refreshToken string, m Meta) (*Credentials, error) {
	return id.refresh(ctx, refreshToken, "", m)
}

// RefreshClient is Refresh for an OAuth client's token endpoint: the
// session must have been delegated to clientID.
func (id *Identity) RefreshClient(ctx context.Context, refreshToken, clientID string, m Meta) (*Credentials, error) {
	if clientID == "" {
		return nil, ErrTokenInvalid
	}
	return id.refresh(ctx, refreshToken, clientID, m)
}

func (id *Identity) refresh(ctx context.Context, refreshToken, clientID string, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "refresh")
	defer sp.End()
	sid, secret, ok := splitSessionToken(refreshToken)
	if !ok {
		return nil, ErrTokenInvalid
	}
	s, err := id.liveSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	if s.Kind != KindToken || s.ClientID != clientID {
		return nil, ErrTokenInvalid
	}
	now := id.now()
	h := hashSecret(secret)
	switch {
	case equalHash(s.SecretHash, h):
	case equalHash(s.PrevSecretHash, h):
		if now.Sub(s.RotatedAt) <= id.cfg.RefreshReuseGrace {
			return nil, ErrTokenInvalid
		}
		at := now
		s.RevokedAt, s.RevokeReason = &at, RevokeRefreshReuse
		if err := id.store.UpdateSession(ctx, s); err != nil && !errors.Is(err, ErrStaleSession) {
			return nil, internal(err)
		}
		id.cache.forget(s.ID)
		id.emit(ctx, Event{Type: EventRefreshReused, AccountID: s.AccountID, SessionID: s.ID, IP: m.IP, UserAgent: m.UserAgent})
		return nil, ErrSessionRevoked
	default:
		return nil, ErrTokenInvalid
	}

	a, err := id.store.AccountByID(ctx, s.AccountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrSessionRevoked
	}
	if err != nil {
		return nil, internal(err)
	}
	if !a.Active() || s.CreatedAt.Before(a.SessionsSince) {
		return nil, ErrSessionRevoked
	}

	next := randomToken()
	s.PrevSecretHash, s.SecretHash, s.RotatedAt = s.SecretHash, hashSecret(next), now
	s.LastUsedAt = now
	idle := id.cfg.SessionIdle
	if s.Remember {
		idle = id.cfg.RememberIdle
	}
	s.IdleExpiresAt = now.Add(idle)
	if s.IdleExpiresAt.After(s.AbsExpiresAt) {
		s.IdleExpiresAt = s.AbsExpiresAt
	}
	if m.IP != "" {
		s.IP = clip(m.IP, 64)
	}
	if err := id.store.UpdateSession(ctx, s); err != nil {
		if errors.Is(err, ErrStaleSession) {
			// A concurrent refresh with the same token won the rotation.
			return nil, ErrTokenInvalid
		}
		return nil, internal(err)
	}
	return id.credentials(ctx, a, s, next)
}

// Logout revokes the caller's session.
func (id *Identity) Logout(ctx context.Context, p *Principal, m Meta) error {
	ctx, sp := span(ctx, "logout")
	defer sp.End()
	if err := id.revoke(ctx, p.SessionID, RevokeLogout); err != nil {
		return err
	}
	id.emit(ctx, Event{Type: EventLogout, AccountID: p.AccountID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent})
	return nil
}

// revoke marks one session revoked (no-op when already revoked or gone).
func (id *Identity) revoke(ctx context.Context, sid, reason string) error {
	for range 3 {
		s, err := id.store.SessionByID(ctx, sid)
		if errors.Is(err, ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return internal(err)
		}
		if s.RevokedAt != nil {
			id.cache.forget(sid)
			return nil
		}
		now := id.now()
		s.RevokedAt, s.RevokeReason = &now, reason
		err = id.store.UpdateSession(ctx, s)
		if errors.Is(err, ErrStaleSession) {
			continue
		}
		id.cache.forget(sid)
		return internal(err)
	}
	return internal(ErrStaleSession)
}

// LogoutAll revokes every session of the caller, or every other one when
// keepCurrent is set, and returns how many it revoked.
func (id *Identity) LogoutAll(ctx context.Context, p *Principal, keepCurrent bool, m Meta) (int, error) {
	ctx, sp := span(ctx, "logout_all")
	defer sp.End()
	var n int
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		except := ""
		if keepCurrent {
			except = p.SessionID
		} else {
			a, err := id.store.AccountByID(ctx, p.AccountID)
			if err != nil {
				return err
			}
			a.SessionsSince = id.now()
			if err := id.store.UpdateAccount(ctx, a); err != nil {
				return err
			}
		}
		var err error
		n, err = id.store.RevokeSessions(ctx, p.AccountID, except, RevokeLogoutAll, id.now())
		if err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventLogoutAll, AccountID: p.AccountID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	id.cache.forgetAccount(p.AccountID)
	return n, internal(err)
}

// ForgotPassword e-mails a reset link to an active account. It returns nil
// whatever the address, so it reveals nothing.
func (id *Identity) ForgotPassword(ctx context.Context, email string) error {
	ctx, sp := span(ctx, "forgot_password")
	defer sp.End()
	email = NormalizeEmail(email)
	if email == "" {
		return invalidInput("a valid email address is required")
	}
	a, err := id.store.AccountByEmail(ctx, email)
	if errors.Is(err, ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return internal(err)
	}
	if !a.Active() || !id.allowMail(ctx, email) {
		return nil
	}
	return internal(id.store.InTx(ctx, func(ctx context.Context) error {
		secret, err := id.issueToken(ctx, a, PurposeResetPassword, id.cfg.ResetPasswordTTL, "")
		if err != nil {
			return err
		}
		id.sendMail(ctx, MailResetPassword, a.Email, a.Name, id.cfg.link(id.cfg.Links.ResetPassword, secret), "")
		return nil
	}))
}

// ResetPassword redeems a reset token: it sets the password, marks the
// address verified (the link proved ownership) and signs out every session.
func (id *Identity) ResetPassword(ctx context.Context, token, password string, m Meta) error {
	ctx, sp := span(ctx, "reset_password")
	defer sp.End()
	if !validTokenShape(token) {
		return ErrTokenInvalid
	}
	// Generic policy first, so a weak password does not burn the token.
	if err := id.cfg.Password.Check(ctx, password, "", ""); err != nil {
		return err
	}
	pw, _ := NormalizePassword(password)
	hash, err := id.hasher.Hash(pw)
	if err != nil {
		return internal(err)
	}
	var a *Account
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		t, err := id.consume(ctx, PurposeResetPassword, token)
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
		if !a.Active() {
			return ErrTokenInvalid
		}
		if err := id.cfg.Password.Check(ctx, password, a.Email, a.Name); err != nil {
			return err
		}
		now := id.now()
		a.PasswordHash, a.SessionsSince, a.UpdatedAt = hash, now, now
		if a.EmailVerifiedAt == nil {
			a.EmailVerifiedAt = &now
		}
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		if _, err := id.store.RevokeSessions(ctx, a.ID, "", RevokePasswordReset, now); err != nil {
			return err
		}
		if err := id.store.DeleteTokens(ctx, a.ID, PurposeResetPassword); err != nil {
			return err
		}
		id.sendMail(ctx, MailPasswordChanged, a.Email, a.Name, "", "")
		id.emit(ctx, Event{Type: EventPasswordReset, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	if err != nil {
		return internal(err)
	}
	_ = id.limiter.Reset(ctx, "login:"+a.Email)
	id.cache.forgetAccount(a.ID)
	return nil
}

// AccountInput is an account created by the app itself (CreateAccount).
type AccountInput struct {
	Email    string
	Name     string
	Password string // checked by the password policy; empty: no password (passwordless, federated or set later)
	// EmailVerified creates the account with the address already confirmed (the
	// app verified it some other way); otherwise a verification e-mail is sent.
	EmailVerified bool
}

// CreateAccount creates an account for the app's own flows (first platform
// admin, the owner of a provisioned tenant). Unlike Register it reports a
// taken address (ErrEmailTaken) and returns the account, so use it only
// behind a route that is not an open sign-up. Inside a transaction of the same
// database (sqlstore), it joins it.
func (id *Identity) CreateAccount(ctx context.Context, in AccountInput, m Meta) (*Account, error) {
	ctx, sp := span(ctx, "create_account")
	defer sp.End()
	email := NormalizeEmail(in.Email)
	if email == "" {
		return nil, invalidInput("a valid email address is required")
	}
	name, ok := normalizeName(in.Name)
	if !ok {
		return nil, invalidInput("name is too long or has invalid characters")
	}
	hash := ""
	if in.Password != "" {
		if err := id.cfg.Password.Check(ctx, in.Password, email, name); err != nil {
			return nil, err
		}
		pw, _ := NormalizePassword(in.Password)
		var err error
		if hash, err = id.hasher.Hash(pw); err != nil {
			return nil, internal(err)
		}
	}
	now := id.now()
	a := &Account{ID: newID(), Email: email, Name: name, PasswordHash: hash, Status: StatusActive, CreatedAt: now, UpdatedAt: now}
	if in.EmailVerified {
		a.EmailVerifiedAt = &now
	}
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateAccount(ctx, a); err != nil {
			return err
		}
		if id.hooks.OnRegister != nil {
			if err := id.hooks.OnRegister(ctx, a.clone()); err != nil {
				return err
			}
		}
		if !in.EmailVerified {
			if err := id.sendVerification(ctx, a); err != nil {
				return err
			}
		}
		id.emit(ctx, Event{Type: EventRegistered, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	if errors.Is(err, ErrDuplicateEmail) {
		return nil, ErrEmailTaken
	}
	if err != nil {
		return nil, internal(err)
	}
	return a.clone(), nil
}
