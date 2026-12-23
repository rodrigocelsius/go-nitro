package identity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// fakeWebAuthn stands in for identity/passkey: a "response" is JSON naming
// the credential, the challenge it answers and the signature counter.
// identity/passkey's own tests cover the real cryptography.
type fakeWebAuthn struct {
	mu       sync.Mutex
	n        int
	excluded int // credentials excluded by the last BeginRegistration
}

type fakeState struct {
	Challenge string `json:"challenge"`
	User      []byte `json:"user,omitempty"`
}

type fakeResponse struct {
	ID        string `json:"id"`
	Handle    string `json:"handle,omitempty"`
	Challenge string `json:"challenge"`
	Count     uint32 `json:"count,omitempty"`
	Synced    bool   `json:"synced,omitempty"`
	Bad       bool   `json:"bad,omitempty"` // a signature that does not verify
}

type fakeRecord struct {
	Count uint32 `json:"count"`
}

func (f *fakeWebAuthn) challenge() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return fmt.Sprintf("challenge-%d", f.n)
}

func (f *fakeWebAuthn) BeginRegistration(u identity.WebAuthnUser) ([]byte, []byte, error) {
	f.mu.Lock()
	f.excluded = len(u.Credentials)
	f.mu.Unlock()
	st := fakeState{Challenge: f.challenge(), User: u.ID}
	opts, _ := json.Marshal(map[string]any{"publicKey": map[string]any{"challenge": st.Challenge, "user": map[string]any{"name": u.Name}}})
	state, _ := json.Marshal(st)
	return opts, state, nil
}

func (f *fakeWebAuthn) FinishRegistration(u identity.WebAuthnUser, state, response []byte) (*identity.WebAuthnCredential, error) {
	var st fakeState
	var r fakeResponse
	if json.Unmarshal(state, &st) != nil || json.Unmarshal(response, &r) != nil {
		return nil, errors.New("fake: malformed")
	}
	if r.Bad || r.Challenge != st.Challenge || !bytes.Equal(st.User, u.ID) || r.ID == "" {
		return nil, errors.New("fake: attestation does not verify")
	}
	data, _ := json.Marshal(fakeRecord{Count: r.Count})
	return &identity.WebAuthnCredential{ID: []byte(r.ID), Data: data, Synced: r.Synced}, nil
}

func (f *fakeWebAuthn) BeginLogin() ([]byte, []byte, error) {
	st := fakeState{Challenge: f.challenge()}
	opts, _ := json.Marshal(map[string]any{"publicKey": map[string]any{"challenge": st.Challenge}})
	state, _ := json.Marshal(st)
	return opts, state, nil
}

func (f *fakeWebAuthn) ParseAssertion(response []byte) ([]byte, []byte, error) {
	var r fakeResponse
	if err := json.Unmarshal(response, &r); err != nil {
		return nil, nil, err
	}
	return []byte(r.ID), []byte(r.Handle), nil
}

func (f *fakeWebAuthn) FinishLogin(u identity.WebAuthnUser, state, response []byte) (*identity.WebAuthnCredential, error) {
	var st fakeState
	var r fakeResponse
	if json.Unmarshal(state, &st) != nil || json.Unmarshal(response, &r) != nil {
		return nil, errors.New("fake: malformed")
	}
	if r.Bad || r.Challenge != st.Challenge {
		return nil, errors.New("fake: assertion does not verify")
	}
	for _, c := range u.Credentials {
		if string(c.ID) != r.ID {
			continue
		}
		var rec fakeRecord
		_ = json.Unmarshal(c.Data, &rec)
		out := &identity.WebAuthnCredential{ID: c.ID, Synced: r.Synced}
		if r.Count <= rec.Count && (r.Count != 0 || rec.Count != 0) {
			out.CloneWarning = true
		} else {
			rec.Count = r.Count
		}
		out.Data, _ = json.Marshal(rec)
		return out, nil
	}
	return nil, errors.New("fake: credential not owned by the user")
}

type events struct {
	mu   sync.Mutex
	list []identity.Event
}

func (e *events) hook(_ context.Context, ev identity.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, ev)
}

func (e *events) last(typ identity.EventType) *identity.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.list) - 1; i >= 0; i-- {
		if e.list[i].Type == typ {
			ev := e.list[i]
			return &ev
		}
	}
	return nil
}

type passkeyKit struct {
	*identitytest.Kit
	fake *fakeWebAuthn
	ev   *events
}

func newPasskeyKit(t *testing.T, cfg identity.Config) *passkeyKit {
	t.Helper()
	f, ev := &fakeWebAuthn{}, &events{}
	k := identitytest.New(t, cfg, identity.WithPasskeys(f), identity.WithHooks(identity.Hooks{OnEvent: ev.hook}))
	return &passkeyKit{Kit: k, fake: f, ev: ev}
}

func registerResponse(t *testing.T, pc *identity.PasskeyCeremony, credID string) []byte {
	t.Helper()
	var opts struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(pc.Options, &opts); err != nil || opts.PublicKey.Challenge == "" {
		t.Fatalf("options: %s %v", pc.Options, err)
	}
	b, _ := json.Marshal(fakeResponse{ID: credID, Challenge: opts.PublicKey.Challenge, Synced: true})
	return b
}

func assertion(t *testing.T, pc *identity.PasskeyCeremony, r fakeResponse) []byte {
	t.Helper()
	var opts struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(pc.Options, &opts); err != nil {
		t.Fatal(err)
	}
	if r.Challenge == "" {
		r.Challenge = opts.PublicKey.Challenge
	}
	b, _ := json.Marshal(r)
	return b
}

// addPasskey registers credID for p's account.
func (k *passkeyKit) addPasskey(t *testing.T, p *identity.Principal, credID string) *identity.Passkey {
	t.Helper()
	pc, err := k.ID.BeginPasskeyRegistration(ctx, p)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	pk, err := k.ID.FinishPasskeyRegistration(ctx, p, pc.Ceremony, "Phone", registerResponse(t, pc, credID), meta())
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration: %v", err)
	}
	return pk
}

func (k *passkeyKit) passkeyLogin(t *testing.T, r fakeResponse) (*identity.Credentials, error) {
	t.Helper()
	pc, err := k.ID.BeginPasskeyLogin(ctx)
	if err != nil {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	return k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: assertion(t, pc, r), Kind: identity.KindToken}, meta())
}

func TestPasskeysOffWithoutOption(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	if _, err := k.ID.BeginPasskeyLogin(ctx); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	a := register(t, k, "ana@example.com")
	p := principal(t, k, login(t, k, a.Email, identity.KindToken))
	if _, err := k.ID.BeginPasskeyRegistration(ctx, p); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	for _, path := range []string{"/auth/login/passkey/begin", "/auth/login/passkey/finish"} {
		if r := c.Do("POST", path, map[string]any{}); r.Status != 404 {
			t.Fatalf("%s without WithPasskeys: %d", path, r.Status)
		}
	}
}

func TestPasskeyRegisterAndSignIn(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	p := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))

	pc, err := k.ID.BeginPasskeyRegistration(ctx, p)
	if err != nil || pc.ExpiresIn != 300 || len(pc.Ceremony) != 43 {
		t.Fatalf("Begin = %+v, %v", pc, err)
	}
	if _, err := k.ID.FinishPasskeyRegistration(ctx, p, pc.Ceremony, "bad\x00name", registerResponse(t, pc, "cred-1"), meta()); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("control character in name: %v", err)
	}
	pk, err := k.ID.FinishPasskeyRegistration(ctx, p, pc.Ceremony, "  ", registerResponse(t, pc, "cred-1"), meta())
	if err != nil || pk.Name != "Passkey" || !pk.Synced || pk.CredentialID != "Y3JlZC0x" || pk.LastUsedAt != nil {
		t.Fatalf("Finish = %+v, %v", pk, err)
	}
	k.ID.Flush()
	if m := k.Mailer.To(a.Email, identity.MailPasskeyAdded); len(m) != 1 || !strings.Contains(m[0].Text, `"Passkey"`) {
		t.Fatalf("alert mail: %+v", m)
	}
	if ev := k.ev.last(identity.EventPasskeyAdded); ev == nil || ev.AccountID != a.ID || ev.Reason != "Passkey" || ev.SessionID != p.SessionID {
		t.Fatalf("event: %+v", ev)
	}
	// The ceremony is spent.
	if _, err := k.ID.FinishPasskeyRegistration(ctx, p, pc.Ceremony, "", registerResponse(t, pc, "cred-2"), meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("ceremony reused: %v", err)
	}
	// The next registration excludes the passkeys the account has.
	k.addPasskey(t, p, "cred-2")
	if k.fake.excluded != 1 {
		t.Fatalf("excluded = %d, want 1", k.fake.excluded)
	}
	list, err := k.ID.Passkeys(ctx, p)
	if err != nil || len(list) != 2 || list[0].ID != pk.ID {
		t.Fatalf("Passkeys = %+v, %v", list, err)
	}

	// Sign in: no e-mail, two factors.
	k.Clock.Advance(time.Minute)
	cr, err := k.passkeyLogin(t, fakeResponse{ID: "cred-1", Handle: a.ID, Count: 0, Synced: true})
	if err != nil {
		t.Fatalf("LoginPasskey: %v", err)
	}
	if len(cr.Session.AMR) != 1 || cr.Session.AMR[0] != identity.AMRPasskey || cr.AccessToken == "" {
		t.Fatalf("session: %+v", cr.Session)
	}
	got, _ := k.Store.PasskeyByCredentialID(ctx, "Y3JlZC0x")
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(k.Clock.Now().UTC()) {
		t.Fatalf("LastUsedAt = %v", got.LastUsedAt)
	}
	if ev := k.ev.last(identity.EventLoginSucceeded); ev == nil || ev.SessionID != cr.Session.ID {
		t.Fatalf("login event: %+v", ev)
	}
	p2 := principal(t, k.Kit, cr)
	if !slicesEqual(p2.AMR, []string{"hwk"}) {
		t.Fatalf("principal amr: %v", p2.AMR)
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPasskeySignInSkipsTOTP(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	p := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	k.addPasskey(t, p, "cred-1")
	acc, _ := k.Store.AccountByID(ctx, a.ID)
	now := k.Clock.Now()
	acc.MFASecret, acc.MFAEnabledAt = "sealed", &now
	if err := k.Store.UpdateAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	cr, err := k.passkeyLogin(t, fakeResponse{ID: "cred-1", Handle: a.ID})
	if err != nil || cr == nil {
		t.Fatalf("passkey sign-in with TOTP on: %v", err)
	}
}

func TestPasskeyCeremonies(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	p := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	k.addPasskey(t, p, "cred-1")
	ok := fakeResponse{ID: "cred-1", Handle: a.ID}

	t.Run("used once", func(t *testing.T) {
		pc, _ := k.ID.BeginPasskeyLogin(ctx)
		in := identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: assertion(t, pc, ok)}
		if _, err := k.ID.LoginPasskey(ctx, in, meta()); err != nil {
			t.Fatal(err)
		}
		if _, err := k.ID.LoginPasskey(ctx, in, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("replay: %v", err)
		}
	})
	t.Run("one winner", func(t *testing.T) {
		pc, _ := k.ID.BeginPasskeyLogin(ctx)
		in := identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: assertion(t, pc, ok)}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := k.ID.LoginPasskey(ctx, in, meta()); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d sessions from one ceremony", wins)
		}
	})
	t.Run("a failure spends it", func(t *testing.T) {
		pc, _ := k.ID.BeginPasskeyLogin(ctx)
		bad := ok
		bad.Bad = true
		if _, err := k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: assertion(t, pc, bad)}, meta()); !errors.Is(err, identity.ErrPasskeyInvalid) {
			t.Fatalf("bad signature: %v", err)
		}
		if _, err := k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: assertion(t, pc, ok)}, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("retry after failure: %v", err)
		}
	})
	t.Run("expires", func(t *testing.T) {
		pc, _ := k.ID.BeginPasskeyLogin(ctx)
		k.Clock.Advance(5*time.Minute + time.Second)
		if _, err := k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: pc.Ceremony, Response: assertion(t, pc, ok)}, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("expired: %v", err)
		}
	})
	t.Run("purpose", func(t *testing.T) {
		p := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
		reg, err := k.ID.BeginPasskeyRegistration(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: reg.Ceremony, Response: assertion(t, reg, ok)}, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("registration ceremony used to sign in: %v", err)
		}
		lg, _ := k.ID.BeginPasskeyLogin(ctx)
		if _, err := k.ID.FinishPasskeyRegistration(ctx, p, lg.Ceremony, "", registerResponse(t, lg, "cred-x"), meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("sign-in ceremony used to register: %v", err)
		}
	})
	t.Run("malformed secrets", func(t *testing.T) {
		for _, c := range []string{"", "short", strings.Repeat("a", 44), strings.Repeat("!", 43)} {
			if _, err := k.ID.LoginPasskey(ctx, identity.PasskeyLoginInput{Ceremony: c, Response: []byte(`{}`)}, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
				t.Fatalf("%q: %v", c, err)
			}
		}
	})
}

func TestPasskeyRegistrationBinding(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	b := register(t, k.Kit, "bia@example.com")
	pa := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	pa2 := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindCookie))
	pb := principal(t, k.Kit, login(t, k.Kit, b.Email, identity.KindToken))

	for name, other := range map[string]*identity.Principal{"other session": pa2, "other account": pb} {
		pc, err := k.ID.BeginPasskeyRegistration(ctx, pa)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.ID.FinishPasskeyRegistration(ctx, other, pc.Ceremony, "", registerResponse(t, pc, "cred-1"), meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := k.ID.FinishPasskeyRegistration(ctx, nil, "x", "", nil, meta()); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("anonymous: %v", err)
	}
	// A revoked session cannot finish what it began.
	pc, _ := k.ID.BeginPasskeyRegistration(ctx, pa)
	if err := k.ID.Logout(ctx, pa, meta()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.FinishPasskeyRegistration(ctx, pa, pc.Ceremony, "", registerResponse(t, pc, "cred-1"), meta()); err == nil {
		t.Fatal("finished from a revoked session")
	}
	// Wrong attestation.
	pc, _ = k.ID.BeginPasskeyRegistration(ctx, pb)
	bad, _ := json.Marshal(fakeResponse{ID: "cred-1", Challenge: "forged"})
	if _, err := k.ID.FinishPasskeyRegistration(ctx, pb, pc.Ceremony, "", bad, meta()); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("forged attestation: %v", err)
	}
	pc, _ = k.ID.BeginPasskeyRegistration(ctx, pb)
	if _, err := k.ID.FinishPasskeyRegistration(ctx, pb, pc.Ceremony, "", bytes.Repeat([]byte("a"), 65<<10), meta()); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("oversized response: %v", err)
	}
	// A credential registered by another account.
	k.addPasskey(t, pb, "cred-1")
	pa3 := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	pc, _ = k.ID.BeginPasskeyRegistration(ctx, pa3)
	if _, err := k.ID.FinishPasskeyRegistration(ctx, pa3, pc.Ceremony, "", registerResponse(t, pc, "cred-1"), meta()); !errors.Is(err, identity.ErrPasskeyExists) {
		t.Fatalf("duplicate credential: %v", err)
	}
}

func TestPasskeySudoAndLimit(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	p := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	pk := k.addPasskey(t, p, "cred-0")
	k.Clock.Advance(11 * time.Minute)
	if _, err := k.ID.BeginPasskeyRegistration(ctx, p); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("Begin without sudo: %v", err)
	}
	if err := k.ID.DeletePasskey(ctx, p, pk.ID, meta()); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("Delete without sudo: %v", err)
	}
	if _, err := k.ID.ConfirmPassword(ctx, p, pw, meta()); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < identity.MaxPasskeys; i++ {
		k.addPasskey(t, p, fmt.Sprintf("cred-%d", i))
	}
	if _, err := k.ID.BeginPasskeyRegistration(ctx, p); !errors.Is(err, identity.ErrPasskeyLimit) {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestPasskeySignInFailures(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	b := register(t, k.Kit, "bia@example.com")
	pa := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	k.addPasskey(t, pa, "cred-a")
	k.addPasskey(t, principal(t, k.Kit, login(t, k.Kit, b.Email, identity.KindToken)), "cred-b")

	cases := []struct {
		name   string
		r      fakeResponse
		reason string
	}{
		{"unknown credential", fakeResponse{ID: "cred-x", Handle: a.ID}, "unknown_passkey"},
		{"handle of another account", fakeResponse{ID: "cred-a", Handle: b.ID}, "passkey_user_mismatch"},
		{"no handle", fakeResponse{ID: "cred-a"}, "passkey_user_mismatch"},
		{"bad signature", fakeResponse{ID: "cred-a", Handle: a.ID, Bad: true}, "bad_passkey"},
	}
	for _, c := range cases {
		if _, err := k.passkeyLogin(t, c.r); !errors.Is(err, identity.ErrPasskeyInvalid) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if ev := k.ev.last(identity.EventLoginFailed); ev == nil || ev.Reason != c.reason {
			t.Fatalf("%s: event %+v", c.name, ev)
		}
	}
	if _, err := k.passkeyLogin(t, fakeResponse{ID: "", Handle: a.ID}); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("empty id: %v", err)
	}

	// A counter that does not grow means a cloned authenticator.
	if _, err := k.passkeyLogin(t, fakeResponse{ID: "cred-a", Handle: a.ID, Count: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.passkeyLogin(t, fakeResponse{ID: "cred-a", Handle: a.ID, Count: 7}); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("counter replay: %v", err)
	}
	if ev := k.ev.last(identity.EventLoginFailed); ev == nil || ev.Reason != "passkey_clone_warning" {
		t.Fatalf("clone event: %+v", ev)
	}
	if _, err := k.passkeyLogin(t, fakeResponse{ID: "cred-a", Handle: a.ID, Count: 8}); err != nil {
		t.Fatalf("counter moved on: %v", err)
	}

	// Disabled and unverified accounts.
	if err := k.ID.DisableAccount(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := k.passkeyLogin(t, fakeResponse{ID: "cred-a", Handle: a.ID, Count: 9}); !errors.Is(err, identity.ErrPasskeyInvalid) {
		t.Fatalf("disabled: %v", err)
	}
	acc, _ := k.Store.AccountByID(ctx, b.ID)
	acc.EmailVerifiedAt = nil
	_ = k.Store.UpdateAccount(ctx, acc)
	if _, err := k.passkeyLogin(t, fakeResponse{ID: "cred-b", Handle: b.ID}); !errors.Is(err, identity.ErrEmailNotVerified) {
		t.Fatalf("unverified: %v", err)
	}
}

func TestPasskeyDeleteAndLastSignInMethod(t *testing.T) {
	k := newPasskeyKit(t, identity.Config{})
	a := register(t, k.Kit, "ana@example.com")
	b := register(t, k.Kit, "bia@example.com")
	p := principal(t, k.Kit, login(t, k.Kit, a.Email, identity.KindToken))
	pk1 := k.addPasskey(t, p, "cred-1")
	pk2 := k.addPasskey(t, p, "cred-2")
	pb := principal(t, k.Kit, login(t, k.Kit, b.Email, identity.KindToken))
	if err := k.ID.DeletePasskey(ctx, pb, pk1.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("delete another account's passkey: %v", err)
	}
	if err := k.ID.DeletePasskey(ctx, p, nitrouuid.NewString(), meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}

	// Without a password, the last passkey stays.
	acc, _ := k.Store.AccountByID(ctx, a.ID)
	acc.PasswordHash = ""
	_ = k.Store.UpdateAccount(ctx, acc)
	if err := k.ID.DeletePasskey(ctx, p, pk1.ID, meta()); err != nil {
		t.Fatalf("delete one of two: %v", err)
	}
	if ev := k.ev.last(identity.EventPasskeyRemoved); ev == nil || ev.Reason != "Phone" {
		t.Fatalf("event: %+v", ev)
	}
	if err := k.ID.DeletePasskey(ctx, p, pk2.ID, meta()); !errors.Is(err, identity.ErrLastSignInMethod) {
		t.Fatalf("delete the last one: %v", err)
	}
	// A linked provider is another way in, and the passkey keeps the link.
	x := &identity.ExternalIdentity{ID: nitrouuid.NewString(), AccountID: a.ID, Provider: "google", Subject: "g-1", CreatedAt: k.Clock.Now()}
	if err := k.Store.CreateExternalIdentity(ctx, x); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.UnlinkIdentity(ctx, p, x.ID, meta()); err != nil {
		t.Fatalf("unlink with a passkey left: %v", err)
	}
	if err := k.ID.DeletePasskey(ctx, p, pk2.ID, meta()); !errors.Is(err, identity.ErrLastSignInMethod) {
		t.Fatalf("delete the last one after unlink: %v", err)
	}

	// E-mail sign-in is always a way in.
	k2 := newPasskeyKit(t, identity.Config{EmailLogin: true})
	c := register(t, k2.Kit, "cid@example.com")
	pc := principal(t, k2.Kit, login(t, k2.Kit, c.Email, identity.KindToken))
	pk := k2.addPasskey(t, pc, "cred-c")
	acc, _ = k2.Store.AccountByID(ctx, c.ID)
	acc.PasswordHash = ""
	_ = k2.Store.UpdateAccount(ctx, acc)
	if err := k2.ID.DeletePasskey(ctx, pc, pk.ID, meta()); err != nil {
		t.Fatalf("delete with e-mail sign-in on: %v", err)
	}
}

func TestPasskeyHTTP(t *testing.T) {
	f := &fakeWebAuthn{}
	k := identitytest.New(t, identity.Config{Development: true}, identity.WithPasskeys(f))
	s := serveKit(t, k)
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	c.Headers["Sec-Fetch-Site"] = "same-origin"
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}); r.Status != 200 {
		t.Fatalf("login: %d %s", r.Status, r.Raw)
	}

	r := c.Do("POST", "/auth/passkeys/begin", nil)
	if r.Status != 200 || r.Header.Get("Cache-Control") != "no-store" || r.Str("ceremony") == "" {
		t.Fatalf("begin: %d %s", r.Status, r.Raw)
	}
	pc := &identity.PasskeyCeremony{Ceremony: r.Str("ceremony")}
	pc.Options, _ = json.Marshal(r.Body["options"])
	var cred map[string]any
	_ = json.Unmarshal(registerResponse(t, pc, "cred-1"), &cred)
	r = c.Do("POST", "/auth/passkeys", map[string]any{"ceremony": pc.Ceremony, "credential": cred, "name": "Laptop"})
	pkv, _ := r.Body["passkey"].(map[string]any)
	if r.Status != 201 || pkv["name"] != "Laptop" || pkv["credential_id"] != nil || pkv["credential"] != nil {
		t.Fatalf("finish: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/passkeys", nil)
	if list, _ := r.Body["passkeys"].([]any); r.Status != 200 || len(list) != 1 {
		t.Fatalf("list: %d %s", r.Status, r.Raw)
	}

	// Sign in from a fresh browser.
	c2 := identitytest.NewClient(t, s.url)
	c2.Headers["Sec-Fetch-Site"] = "same-origin"
	r = c2.Do("POST", "/auth/login/passkey/begin", nil)
	if r.Status != 200 || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("login begin: %d %s", r.Status, r.Raw)
	}
	lc := &identity.PasskeyCeremony{Ceremony: r.Str("ceremony")}
	lc.Options, _ = json.Marshal(r.Body["options"])
	a, _ := k.ID.AccountByEmail(ctx, "ana@example.com")
	var as map[string]any
	_ = json.Unmarshal(assertion(t, lc, fakeResponse{ID: "cred-1", Handle: a.ID}), &as)
	r = c2.Do("POST", "/auth/login/passkey/finish", map[string]any{"ceremony": lc.Ceremony, "credential": as})
	if r.Status != 200 || r.Body["access_token"] != nil || len(amrOf(r)) != 1 || amrOf(r)[0] != "hwk" {
		t.Fatalf("login finish: %d %s", r.Status, r.Raw)
	}
	if r := c2.Do("GET", "/auth/me", nil); r.Status != 200 {
		t.Fatalf("me with the passkey session: %d", r.Status)
	}
	// Cookie sign-in refuses other origins (login CSRF).
	c3 := identitytest.NewClient(t, s.url)
	r = c3.Do("POST", "/auth/login/passkey/begin", nil)
	r = c3.Do("POST", "/auth/login/passkey/finish", map[string]any{"ceremony": r.Str("ceremony"), "credential": as, "mode": "cookie"},
		"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.test")
	if r.Status != 403 || r.Code() != "CROSS_ORIGIN_REJECTED" {
		t.Fatalf("cross-site cookie sign-in: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/auth/passkeys/"+pkv["id"].(string), nil); r.Status != 204 {
		t.Fatalf("delete: %d %s", r.Status, r.Raw)
	}
	if r := c3.Do("GET", "/auth/passkeys", nil); r.Status != 401 {
		t.Fatalf("anonymous list: %d", r.Status)
	}
}

// serveKit mounts k's API at /auth on a test server.
func serveKit(t *testing.T, k *identitytest.Kit) *server {
	t.Helper()
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	return &server{k: k, app: app, url: identitytest.Serve(t, app)}
}
