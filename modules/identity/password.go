package identity

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// PasswordPolicy follows NIST SP 800-63B-4: length and blocklists, no
// composition rules (no "one digit and one symbol"), no forced rotation.
type PasswordPolicy struct {
	// MinLength / MaxLength count characters (runes). Defaults 12 and 128.
	MinLength int `env:"IDENTITY_PASSWORD_MIN"`
	MaxLength int `env:"IDENTITY_PASSWORD_MAX"`
	// DisableCommonList turns off the embedded list of common passwords.
	DisableCommonList bool `env:"IDENTITY_PASSWORD_ALLOW_COMMON"`
	// ContextWords are refused as the whole password (case-insensitive): the
	// product or company name, for example.
	ContextWords []string `env:"IDENTITY_PASSWORD_CONTEXT_WORDS"`
	// Breached, when set, reports whether a password appears in a breach
	// corpus (e.g. Have I Been Pwned k-anonymity). An error is ignored: the
	// password is then judged by the other rules only.
	Breached func(ctx context.Context, password string) (bool, error) `json:"-"`
}

func (p *PasswordPolicy) applyDefaults() {
	if p.MinLength <= 0 {
		p.MinLength = 12
	}
	if p.MaxLength <= 0 {
		p.MaxLength = 128
	}
}

// maxPasswordBytes bounds the hashing input whatever MaxLength says
// (4 bytes per rune is the UTF-8 maximum).
func (p *PasswordPolicy) maxBytes() int { return 4 * p.MaxLength }

// NormalizePassword is applied before hashing and before verifying, so both
// sides see the same string: surrounding white space is dropped (it is
// invisible and easy to paste by mistake). It returns false for invalid UTF-8
// or control characters.
func NormalizePassword(pw string) (string, bool) {
	pw = strings.TrimSpace(pw)
	if !utf8.ValidString(pw) {
		return "", false
	}
	for _, r := range pw {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return pw, true
}

// Check validates a new password. email and name are context that the
// password must not repeat. The error is ErrWeakPassword with the reason.
func (p *PasswordPolicy) Check(ctx context.Context, password, email, name string) error {
	if len(password) > p.maxBytes() {
		return weakPassword("password is too long")
	}
	pw, ok := NormalizePassword(password)
	if !ok {
		return weakPassword("password contains invalid characters")
	}
	n := utf8.RuneCountInString(pw)
	if n < p.MinLength {
		return weakPassword("password must have at least " + strconv.Itoa(p.MinLength) + " characters")
	}
	if n > p.MaxLength {
		return weakPassword("password must have at most " + strconv.Itoa(p.MaxLength) + " characters")
	}
	lower := strings.ToLower(pw)
	if allSame(lower) {
		return weakPassword("password must not repeat a single character")
	}
	if !p.DisableCommonList && isCommonPassword(lower) {
		return weakPassword("password is too common")
	}
	if email != "" {
		local := email
		if at := strings.LastIndexByte(email, '@'); at > 0 {
			local = email[:at]
		}
		if lower == strings.ToLower(email) || (len(local) >= 4 && lower == strings.ToLower(local)) {
			return weakPassword("password must not be your email address")
		}
	}
	if name != "" && lower == strings.ToLower(strings.TrimSpace(name)) {
		return weakPassword("password must not be your name")
	}
	for _, w := range p.ContextWords {
		if w != "" && lower == strings.ToLower(w) {
			return weakPassword("password is too easy to guess")
		}
	}
	if p.Breached != nil {
		hit, err := p.Breached(ctx, pw)
		if errors.Is(err, ErrBreachCheckUnavailable) {
			return weakPassword("the password could not be checked right now; try again")
		}
		if err == nil && hit {
			return weakPassword("password appeared in a data breach; choose another")
		}
	}
	return nil
}

func allSame(s string) bool {
	first, size := utf8.DecodeRuneInString(s)
	for _, r := range s[size:] {
		if r != first {
			return false
		}
	}
	return true
}

//go:embed common_passwords.txt
var commonPasswordsTxt string

var commonPasswords = sync.OnceValue(func() map[string]struct{} {
	m := make(map[string]struct{}, 256)
	sc := bufio.NewScanner(strings.NewReader(commonPasswordsTxt))
	for sc.Scan() {
		line := strings.ToLower(strings.TrimSpace(sc.Text()))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m[line] = struct{}{}
	}
	return m
})

func isCommonPassword(lower string) bool {
	_, ok := commonPasswords()[lower]
	return ok
}
