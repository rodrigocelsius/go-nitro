package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/otp"
)

// RecoveryCodeCount is how many recovery codes an account gets.
const RecoveryCodeCount = 10

// setupTTL bounds the time between starting and confirming TOTP.
const setupTTL = 15 * time.Minute

var b64 = base64.RawURLEncoding

// seal encrypts plaintext with AES-256-GCM under a key derived for purpose;
// ad (the account id) binds the result to its account.
func (id *Identity) seal(purpose, ad string, plaintext []byte) (string, error) {
	gcm, err := newGCM(id.cfg.Secret, purpose)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return "v1." + b64.EncodeToString(gcm.Seal(nonce, nonce, plaintext, []byte(ad))), nil
}

func (id *Identity) open(purpose, ad, sealed string) ([]byte, error) {
	raw, ok := strings.CutPrefix(sealed, "v1.")
	if !ok || strings.ContainsAny(raw, "\r\n") { // one sealed value, one form
		return nil, errors.New("identity: unknown sealed format")
	}
	b, err := b64.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var last error
	for _, secret := range id.secrets() {
		plain, err := openWith(secret, purpose, ad, b)
		if err == nil {
			return plain, nil
		}
		last = err
	}
	return nil, last
}

// secrets are the master secrets accepted: the current one, then the
// previous ones.
func (id *Identity) secrets() []string {
	return append([]string{id.cfg.Secret}, id.cfg.PreviousSecrets...)
}

func openWith(secret, purpose, ad string, b []byte) ([]byte, error) {
	gcm, err := newGCM(secret, purpose)
	if err != nil {
		return nil, err
	}
	if len(b) < gcm.NonceSize() {
		return nil, errors.New("identity: sealed value too short")
	}
	return gcm.Open(nil, b[:gcm.NonceSize()], b[gcm.NonceSize():], []byte(ad))
}

// ResealMFA re-encrypts the account's TOTP secret when it is still sealed
// under one of Config.PreviousSecrets, reporting whether it was. Run it for
// every account before removing a previous secret. Recovery codes are stored
// as keyed hashes and cannot be converted: the ones made under a removed
// secret stop working, and the account creates new ones.
func (id *Identity) ResealMFA(ctx context.Context, accountID string) (bool, error) {
	resealed := false
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		resealed = false
		a, err := id.store.AccountByID(ctx, accountID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return internal(err)
		}
		if a.MFASecret == "" {
			return nil
		}
		raw, _ := strings.CutPrefix(a.MFASecret, "v1.")
		if b, err := b64.DecodeString(raw); err == nil {
			if _, err := openWith(id.cfg.Secret, "mfa-totp", a.ID, b); err == nil {
				return nil
			}
		}
		secret, err := id.open("mfa-totp", a.ID, a.MFASecret)
		if err != nil {
			return internal(err)
		}
		if a.MFASecret, err = id.seal("mfa-totp", a.ID, secret); err != nil {
			return internal(err)
		}
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return internal(err)
		}
		resealed = true
		return nil
	})
	return resealed && err == nil, err
}

func newGCM(secret, purpose string) (cipher.AEAD, error) {
	block, err := aes.NewCipher(deriveKey(secret, purpose, 32))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// recoveryHash is a keyed hash of a normalized recovery code.
func (id *Identity) recoveryHash(code string) string { return recoveryHash(id.cfg.Secret, code) }

func recoveryHash(secret, code string) string {
	m := hmac.New(sha256.New, deriveKey(secret, "mfa-recovery", 32))
	m.Write([]byte(code))
	return hex.EncodeToString(m.Sum(nil))
}

// mfaChallenge is the signed state between the password and the code: no
// storage, bound to the account and invalid once its sessions are reset.
type mfaChallenge struct {
	Account  string      `json:"a"`
	Kind     SessionKind `json:"k"`
	Remember bool        `json:"r,omitempty"`
	// First is the AMR of the first factor; "" = password.
	First    string `json:"f,omitempty"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

func challengeMAC(secret, payload string) []byte {
	m := hmac.New(sha256.New, deriveKey(secret, "mfa-challenge", 32))
	m.Write([]byte(payload))
	return m.Sum(nil)
}

func (id *Identity) challenge(a *Account, kind SessionKind, remember bool, first string) error {
	now := id.now()
	if first == AMRPassword {
		first = ""
	}
	raw, err := json.Marshal(mfaChallenge{Account: a.ID, Kind: kind, Remember: remember, First: first, IssuedAt: now.Unix(), Expires: now.Add(id.cfg.MFAChallengeTTL).Unix()})
	if err != nil {
		return internal(err)
	}
	payload := b64.EncodeToString(raw)
	return &MFAChallenge{
		Challenge: payload + "." + b64.EncodeToString(challengeMAC(id.cfg.Secret, payload)),
		Methods:   []string{"totp", "recovery_code"},
		ExpiresIn: int(id.cfg.MFAChallengeTTL.Seconds()),
	}
}

func (id *Identity) readChallenge(s string) (*mfaChallenge, error) {
	payload, mac, ok := strings.Cut(s, ".")
	// base64 decoding skips \r and \n: refuse them, so one token has one form.
	if !ok || len(s) > 1024 || strings.ContainsAny(s, "\r\n") {
		return nil, ErrTokenInvalid
	}
	got, err := b64.DecodeString(mac)
	if err != nil || !slices.ContainsFunc(id.secrets(), func(s string) bool { return hmac.Equal(got, challengeMAC(s, payload)) }) {
		return nil, ErrTokenInvalid
	}
	raw, err := b64.DecodeString(payload)
	if err != nil {
		return nil, ErrTokenInvalid
	}
	var c mfaChallenge
	if json.Unmarshal(raw, &c) != nil || id.now().Unix() >= c.Expires {
		return nil, ErrTokenInvalid
	}
	return &c, nil
}

// LoginMFA finishes a sign-in that Login answered with *MFAChallenge, with
// a TOTP code or a recovery code. Wrong codes count per account
// (MFAMaxFailures per LoginFailureWindow, then 429).
func (id *Identity) LoginMFA(ctx context.Context, challenge, code string, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "login_mfa")
	defer sp.End()
	ch, err := id.readChallenge(challenge)
	if err != nil {
		return nil, err
	}
	a, err := id.store.AccountByID(ctx, ch.Account)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, internal(err)
	}
	if !a.Active() || !a.MFAEnabled() || ch.IssuedAt < a.SessionsSince.Unix() {
		return nil, ErrTokenInvalid
	}
	method, err := id.secondFactor(ctx, a, code, m)
	if err != nil {
		if errors.Is(err, ErrMFAInvalidCode) {
			id.emit(ctx, Event{Type: EventLoginFailed, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, Reason: "bad_mfa_code"})
		}
		return nil, err
	}
	first := AMRPassword
	if ch.First == AMREmail || ch.First == AMROAuth || ch.First == AMRSSO {
		first = ch.First
	}
	return id.finishLogin(ctx, a, ch.Kind, ch.Remember, []string{first, method}, "", m)
}

// secondFactor checks a TOTP or recovery code for a, throttled per account,
// and returns the AMR value of the method.
func (id *Identity) secondFactor(ctx context.Context, a *Account, code string, m Meta) (string, error) {
	key := "mfa:" + a.ID
	if blocked, retry, err := id.limiter.Exceeded(ctx, key, id.cfg.MFAMaxFailures); err != nil {
		return "", internal(err)
	} else if blocked {
		return "", tooMany(retry)
	}
	method, err := id.checkSecondFactor(ctx, a, code, m)
	if errors.Is(err, ErrMFAInvalidCode) {
		_, _, _ = id.limiter.Allow(ctx, key, id.cfg.MFAMaxFailures, id.cfg.LoginFailureWindow)
	} else if err == nil {
		_ = id.limiter.Reset(ctx, key)
	}
	return method, err
}

func (id *Identity) checkSecondFactor(ctx context.Context, a *Account, code string, m Meta) (string, error) {
	if c, ok := otp.NormalizeCode(code); ok {
		secret, err := id.open("mfa-totp", a.ID, a.MFASecret)
		if err != nil {
			return "", internal(err)
		}
		step, ok := otp.Verify(secret, c, id.now(), a.MFALastStep)
		if !ok {
			return "", ErrMFAInvalidCode
		}
		won, err := id.store.AdvanceMFAStep(ctx, a.ID, step)
		if err != nil {
			return "", internal(err)
		}
		if !won {
			return "", ErrMFAInvalidCode // the same code, used concurrently
		}
		return AMROTP, nil
	}
	rc, ok := otp.NormalizeRecoveryCode(code)
	if !ok {
		return "", ErrMFAInvalidCode
	}
	used := false
	for _, secret := range id.secrets() {
		var err error
		if used, err = id.store.UseRecoveryCode(ctx, a.ID, recoveryHash(secret, rc), id.now()); err != nil {
			return "", internal(err)
		}
		if used {
			break
		}
	}
	if !used {
		return "", ErrMFAInvalidCode
	}
	id.emit(ctx, Event{Type: EventRecoveryCodeUsed, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
	id.sendMail(ctx, MailRecoveryCodeUsed, a.Email, a.Name, "", "")
	return AMRRecovery, nil
}

// MFAStatus describes the caller's second factors.
type MFAStatus struct {
	TOTP              bool       `json:"totp"`
	EnabledAt         *time.Time `json:"enabled_at,omitempty"`
	RecoveryCodesLeft int        `json:"recovery_codes_left"`
}

// MFA returns the caller's second-factor status.
func (id *Identity) MFA(ctx context.Context, p *Principal) (*MFAStatus, error) {
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	st := &MFAStatus{TOTP: a.MFAEnabled(), EnabledAt: a.MFAEnabledAt}
	if st.TOTP {
		if st.RecoveryCodesLeft, err = id.store.RecoveryCodesLeft(ctx, a.ID); err != nil {
			return nil, internal(err)
		}
	}
	return st, nil
}

// TOTPSetup is what an authenticator app needs; SetupToken goes back to
// ConfirmTOTP with the first code.
type TOTPSetup struct {
	Secret     string `json:"secret"` // base32, for manual entry
	URI        string `json:"uri"`    // otpauth://, for the QR code
	SetupToken string `json:"setup_token"`
	ExpiresIn  int    `json:"expires_in"`
}

type setupState struct {
	Secret  []byte `json:"s"`
	Expires int64  `json:"exp"`
}

// StartTOTP creates a TOTP secret for the caller (sudo required). Nothing
// changes until ConfirmTOTP proves the app has it.
func (id *Identity) StartTOTP(ctx context.Context, p *Principal) (*TOTPSetup, error) {
	ctx, sp := span(ctx, "start_totp")
	defer sp.End()
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if a.MFAEnabled() {
		return nil, ErrMFAAlreadyEnabled
	}
	secret, err := otp.NewSecret()
	if err != nil {
		return nil, internal(err)
	}
	raw, _ := json.Marshal(setupState{Secret: secret, Expires: id.now().Add(setupTTL).Unix()}) // #nosec G117 -- sealed (AES-GCM) by id.seal right below
	tok, err := id.seal("mfa-setup", a.ID, raw)
	if err != nil {
		return nil, internal(err)
	}
	return &TOTPSetup{
		Secret: otp.EncodeSecret(secret), URI: otp.URI(secret, id.appName(), a.Email),
		SetupToken: tok, ExpiresIn: int(setupTTL.Seconds()),
	}, nil
}

// ConfirmTOTP turns TOTP on once code matches the secret of setupToken. It
// returns the recovery codes (shown once), signs out the other sessions
// and sends an alert.
func (id *Identity) ConfirmTOTP(ctx context.Context, p *Principal, setupToken, code string, m Meta) ([]string, error) {
	ctx, sp := span(ctx, "confirm_totp")
	defer sp.End()
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	raw, err := id.open("mfa-setup", a.ID, setupToken)
	var st setupState
	if err != nil || json.Unmarshal(raw, &st) != nil || id.now().Unix() >= st.Expires {
		return nil, ErrTokenInvalid
	}
	if a.MFAEnabled() {
		return nil, ErrMFAAlreadyEnabled
	}
	key := "mfa:" + a.ID
	if blocked, retry, err := id.limiter.Exceeded(ctx, key, id.cfg.MFAMaxFailures); err != nil {
		return nil, internal(err)
	} else if blocked {
		return nil, tooMany(retry)
	}
	step, ok := otp.Verify(st.Secret, code, id.now(), 0)
	if !ok {
		_, _, _ = id.limiter.Allow(ctx, key, id.cfg.MFAMaxFailures, id.cfg.LoginFailureWindow)
		return nil, ErrMFAInvalidCode
	}
	_ = id.limiter.Reset(ctx, key)
	sealed, err := id.seal("mfa-totp", a.ID, st.Secret)
	if err != nil {
		return nil, internal(err)
	}
	codes, hashes, err := id.newRecoveryCodes()
	if err != nil {
		return nil, internal(err)
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		cur, err := id.store.AccountByID(ctx, a.ID)
		if err != nil {
			return err
		}
		if cur.MFAEnabled() {
			return ErrMFAAlreadyEnabled
		}
		now := id.now()
		cur.MFASecret, cur.MFAEnabledAt, cur.UpdatedAt = sealed, &now, now
		if err := id.store.UpdateAccount(ctx, cur); err != nil {
			return err
		}
		if won, err := id.store.AdvanceMFAStep(ctx, a.ID, step); err != nil {
			return err
		} else if !won {
			return ErrMFAInvalidCode // a step at or below the last one: not reusable
		}
		if err := id.store.ReplaceRecoveryCodes(ctx, a.ID, hashes, now); err != nil {
			return err
		}
		return id.mfaChanged(ctx, cur, p, EventMFAEnabled, MailMFAEnabled, m)
	})
	if err != nil {
		return nil, internal(err)
	}
	id.cache.forgetAccount(a.ID)
	return codes, nil
}

// DisableTOTP turns TOTP off (sudo and a current code or recovery code
// required), removes the recovery codes, signs out the other sessions and
// sends an alert.
func (id *Identity) DisableTOTP(ctx context.Context, p *Principal, code string, m Meta) error {
	ctx, sp := span(ctx, "disable_totp")
	defer sp.End()
	a, err := id.mfaAction(ctx, p, code, m)
	if err != nil {
		return err
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		now := id.now()
		a.MFASecret, a.MFAEnabledAt, a.UpdatedAt = "", nil, now
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return err
		}
		if err := id.store.ReplaceRecoveryCodes(ctx, a.ID, nil, now); err != nil {
			return err
		}
		return id.mfaChanged(ctx, a, p, EventMFADisabled, MailMFADisabled, m)
	})
	if err != nil {
		return internal(err)
	}
	id.cache.forgetAccount(a.ID)
	return nil
}

// RegenerateRecoveryCodes replaces the recovery codes (sudo and a current
// code required) and returns the new ones, shown once.
func (id *Identity) RegenerateRecoveryCodes(ctx context.Context, p *Principal, code string, m Meta) ([]string, error) {
	ctx, sp := span(ctx, "regenerate_recovery_codes")
	defer sp.End()
	a, err := id.mfaAction(ctx, p, code, m)
	if err != nil {
		return nil, err
	}
	codes, hashes, err := id.newRecoveryCodes()
	if err != nil {
		return nil, internal(err)
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.ReplaceRecoveryCodes(ctx, a.ID, hashes, id.now()); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventRecoveryCodesNew, AccountID: a.ID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return codes, nil
}

// mfaAction loads the caller for a change to an active second factor:
// sudo, TOTP on, and a valid code.
func (id *Identity) mfaAction(ctx context.Context, p *Principal, code string, m Meta) (*Account, error) {
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if !a.MFAEnabled() {
		return nil, ErrMFANotEnabled
	}
	if _, err := id.secondFactor(ctx, a, code, m); err != nil {
		return nil, err
	}
	return a, nil
}

// mfaChanged signs out the other sessions, records the event and alerts.
func (id *Identity) mfaChanged(ctx context.Context, a *Account, p *Principal, ev EventType, mail string, m Meta) error {
	if _, err := id.store.RevokeSessions(ctx, a.ID, p.SessionID, RevokeMFAChanged, id.now()); err != nil {
		return err
	}
	id.emit(ctx, Event{Type: ev, AccountID: a.ID, SessionID: p.SessionID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
	id.sendMail(ctx, mail, a.Email, a.Name, "", "")
	return nil
}

func (id *Identity) newRecoveryCodes() ([]string, []string, error) {
	codes, err := otp.NewRecoveryCodes(RecoveryCodeCount)
	if err != nil {
		return nil, nil, err
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = id.recoveryHash(c)
	}
	return codes, hashes, nil
}

// ImportTOTP turns TOTP on for an account with a secret it already has
// (base32, as authenticator apps show it), for a migration from another
// system or for provisioning: the codes the person's authenticator shows
// keep working. It records the event but sends no e-mail and keeps the
// account's sessions and recovery codes. Codes already used elsewhere are
// not known, so a code may work once more after the import.
func (id *Identity) ImportTOTP(ctx context.Context, accountID, secret string, enabledAt time.Time) error {
	raw, err := otp.DecodeSecret(secret)
	if err != nil || len(raw) < 10 {
		return ErrInvalidInput
	}
	sealed, err := id.seal("mfa-totp", accountID, raw)
	if err != nil {
		return internal(err)
	}
	return id.store.InTx(ctx, func(ctx context.Context) error {
		a, err := id.store.AccountByID(ctx, accountID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return internal(err)
		}
		if enabledAt.IsZero() {
			enabledAt = id.now()
		}
		enabledAt = enabledAt.UTC()
		a.MFASecret, a.MFAEnabledAt, a.UpdatedAt = sealed, &enabledAt, id.now()
		if err := id.store.UpdateAccount(ctx, a); err != nil {
			return internal(err)
		}
		id.emit(ctx, Event{Type: EventMFAEnabled, AccountID: a.ID, Email: a.Email, Reason: "imported"})
		return nil
	})
}
