package identity

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

// PurposeEmailCode is the 6-digit code sent with a magic link.
const PurposeEmailCode TokenPurpose = "email_code"

// emailCodeMaxFailures wrong codes end a challenge (the link still works).
const emailCodeMaxFailures = 5

// RequestEmailLogin sends a sign-in e-mail with a magic link (256-bit token)
// and a 6-digit code for the same challenge, valid Config.EmailLoginTTL. It
// answers nil whether or not the account exists, and sends nothing for
// unknown or disabled accounts or above Config.MailPerAddress. A new request
// replaces the previous link and code. Needs Config.EmailLogin.
func (id *Identity) RequestEmailLogin(ctx context.Context, email string) error {
	ctx, sp := span(ctx, "request_email_login")
	defer sp.End()
	if !id.cfg.EmailLogin {
		return ErrNotFound
	}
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
	code := emailCode()
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		// Old codes are deleted, not just used, so a repeated code never
		// collides with an old row.
		if err := id.store.DeleteTokens(ctx, a.ID, PurposeEmailCode); err != nil {
			return err
		}
		secret, err := id.issueToken(ctx, a, PurposeMagicLink, id.cfg.EmailLoginTTL, "")
		if err != nil {
			return err
		}
		now := id.now()
		if err := id.store.CreateToken(ctx, &Token{
			ID: newID(), AccountID: a.ID, Purpose: PurposeEmailCode, Hash: id.emailCodeHash(a.ID, code),
			ExpiresAt: now.Add(id.cfg.EmailLoginTTL), CreatedAt: now,
		}); err != nil {
			return err
		}
		id.sendMailCode(ctx, MailLoginLink, a.Email, a.Name, id.cfg.link(id.cfg.Links.EmailLogin, secret), code)
		return nil
	})
	if err != nil {
		return internal(err)
	}
	// Each challenge gets its own attempts.
	_ = id.limiter.Reset(ctx, "email_code:"+email)
	return nil
}

// EmailLoginInput redeems a sign-in e-mail: Token (the link) or Email + Code.
type EmailLoginInput struct {
	Token    string
	Email    string
	Code     string
	Remember bool
	Kind     SessionKind
}

// LoginEmail finishes an e-mail sign-in. The session's amr is "email". An
// account with MFA gets *MFAChallenge, as after a password. Redeeming an
// unverified account verifies the address and drops the password set at
// registration, which nobody proved to own (pre-hijacking defence); the owner
// sets one with the reset flow. Wrong codes count per address: after 5 the
// code is void (429 until a new e-mail).
func (id *Identity) LoginEmail(ctx context.Context, in EmailLoginInput, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "login_email")
	defer sp.End()
	if !id.cfg.EmailLogin {
		return nil, ErrNotFound
	}
	if in.Kind != KindCookie && in.Kind != KindToken {
		in.Kind = KindToken
	}
	var t *Token
	var err error
	if in.Token != "" {
		t, err = id.consume(ctx, PurposeMagicLink, in.Token)
	} else {
		t, err = id.consumeEmailCode(ctx, in.Email, in.Code, m)
	}
	if err != nil {
		return nil, err
	}
	var a *Account
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		// One challenge, two ways in: the other one dies with it.
		other := PurposeEmailCode
		if t.Purpose == PurposeEmailCode {
			other = PurposeMagicLink
		}
		if err := id.store.DeleteTokens(ctx, t.AccountID, other); err != nil {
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
		if a.EmailVerifiedAt == nil {
			now := id.now()
			a.EmailVerifiedAt, a.PasswordHash, a.SessionsSince, a.UpdatedAt = &now, "", now, now
			if err := id.store.UpdateAccount(ctx, a); err != nil {
				return err
			}
			id.emit(ctx, Event{Type: EventEmailVerified, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	if a.MFAEnabled() {
		return nil, id.challenge(a, in.Kind, in.Remember, AMREmail)
	}
	return id.finishLogin(ctx, a, in.Kind, in.Remember, []string{AMREmail}, "", m)
}

func (id *Identity) consumeEmailCode(ctx context.Context, email, code string, m Meta) (*Token, error) {
	email = NormalizeEmail(email)
	if email == "" || !validEmailCode(code) {
		return nil, ErrTokenInvalid
	}
	key := "email_code:" + email
	if blocked, retry, err := id.limiter.Exceeded(ctx, key, emailCodeMaxFailures); err != nil {
		return nil, internal(err)
	} else if blocked {
		return nil, tooMany(retry)
	}
	a, err := id.store.AccountByEmail(ctx, email)
	if err != nil && !errors.Is(err, ErrRecordNotFound) {
		return nil, internal(err)
	}
	var t *Token
	if a != nil {
		t, err = id.store.ConsumeToken(ctx, PurposeEmailCode, id.emailCodeHash(a.ID, code), id.now())
		if err != nil && !errors.Is(err, ErrRecordNotFound) {
			return nil, internal(err)
		}
	}
	if t == nil {
		ok, _, err := id.limiter.Allow(ctx, key, emailCodeMaxFailures, id.cfg.EmailLoginTTL)
		if err != nil {
			id.log.Error("identity: limiter", "err", err)
		}
		accountID := ""
		if a != nil {
			accountID = a.ID
			if !ok || id.codeAttemptsUsed(ctx, key) {
				_ = id.store.DeleteTokens(ctx, a.ID, PurposeEmailCode)
			}
		}
		id.emit(ctx, Event{Type: EventLoginFailed, AccountID: accountID, Email: email, IP: m.IP, UserAgent: m.UserAgent, Reason: "bad_email_code"})
		return nil, ErrTokenInvalid
	}
	_ = id.limiter.Reset(ctx, key)
	return t, nil
}

// codeAttemptsUsed reports whether the last failure used the final attempt.
func (id *Identity) codeAttemptsUsed(ctx context.Context, key string) bool {
	blocked, _, err := id.limiter.Exceeded(ctx, key, emailCodeMaxFailures)
	return err == nil && blocked
}

// emailCodeHash binds the code to the account under a key derived from the
// secret: a leaked table does not give away 6-digit codes by brute force.
func (id *Identity) emailCodeHash(accountID, code string) string {
	m := hmac.New(sha256.New, deriveKey(id.cfg.Secret, "email-code", 32))
	m.Write([]byte(accountID + ":" + code))
	return hex.EncodeToString(m.Sum(nil))
}

func emailCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic("identity: crypto/rand failed: " + err.Error())
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func validEmailCode(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
