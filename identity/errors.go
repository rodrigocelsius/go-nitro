package identity

import (
	"errors"
	"net/http"
	"time"
)

// Error is an identity failure with a stable machine-readable Code. It
// implements nitro's HTTPError, so a handler can return it as is: the default
// error handler renders {"error", "code"} and nitro.ProblemDetails renders an
// RFC 9457 document with "code" as an extension member.
type Error struct {
	Status  int
	Code    string
	Message string
	// RetryAfter, when positive, is sent as the Retry-After header (429).
	RetryAfter time.Duration
}

func (e *Error) Error() string   { return e.Message }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any       { return map[string]string{"error": e.Message, "code": e.Code} }

// Is matches any *Error with the same Code, so errors.Is(err, ErrTokenInvalid)
// holds for a copy carrying another message or RetryAfter.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

func newError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// Stable error codes. Clients branch on Code, never on Message.
var (
	ErrInvalidCredentials = newError(http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid email or password")
	ErrEmailNotVerified   = newError(http.StatusForbidden, "EMAIL_NOT_VERIFIED", "verify your email address before signing in")
	ErrTooManyAttempts    = newError(http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS", "too many attempts; try again later")
	ErrTokenInvalid       = newError(http.StatusBadRequest, "TOKEN_INVALID", "the link or code is invalid or has expired")
	ErrWeakPassword       = newError(http.StatusUnprocessableEntity, "WEAK_PASSWORD", "password does not meet the policy")
	ErrReauthRequired     = newError(http.StatusForbidden, "REAUTH_REQUIRED", "confirm your password to continue")
	ErrSessionRevoked     = newError(http.StatusUnauthorized, "SESSION_REVOKED", "the session has ended; sign in again")
	ErrUnauthenticated    = newError(http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
	ErrForbidden          = newError(http.StatusForbidden, "FORBIDDEN", "forbidden")
	ErrCrossOrigin        = newError(http.StatusForbidden, "CROSS_ORIGIN_REJECTED", "cross-origin request rejected")
	ErrInvalidInput       = newError(http.StatusUnprocessableEntity, "INVALID_INPUT", "invalid input")
	ErrNotFound           = newError(http.StatusNotFound, "NOT_FOUND", "not found")
	ErrEmailTaken         = newError(http.StatusConflict, "EMAIL_TAKEN", "the email address is already in use")
)

// invalidInput is ErrInvalidInput with a specific message.
func invalidInput(msg string) *Error {
	return newError(ErrInvalidInput.Status, ErrInvalidInput.Code, msg)
}

// weakPassword is ErrWeakPassword with the reason the policy refused it.
func weakPassword(msg string) *Error {
	return newError(ErrWeakPassword.Status, ErrWeakPassword.Code, msg)
}

// tooMany is ErrTooManyAttempts carrying Retry-After.
func tooMany(retry time.Duration) *Error {
	e := *ErrTooManyAttempts
	if retry < time.Second {
		retry = time.Second
	}
	e.RetryAfter = retry
	return &e
}

// Store errors. Store implementations return (or wrap) these.
var (
	// ErrRecordNotFound: no account, token or session matches.
	ErrRecordNotFound = errors.New("identity: record not found")
	// ErrDuplicateEmail: another account already uses the normalized email.
	ErrDuplicateEmail = errors.New("identity: duplicate email")
	// ErrStaleSession: the session changed since it was read (optimistic lock).
	ErrStaleSession = errors.New("identity: stale session")
)
