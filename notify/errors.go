package notify

import (
	"errors"
	"net/http"
)

// Error is an error with an HTTP status and a stable code (nitro renders
// StatusCode/Body).
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string   { return e.Message }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any       { return map[string]string{"error": e.Message, "code": e.Code} }

// Is matches errors with the same code.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

func newError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// Stable error codes.
var (
	ErrInvalidInput    = newError(http.StatusUnprocessableEntity, "INVALID_INPUT", "invalid input")
	ErrUnknownType     = newError(http.StatusUnprocessableEntity, "UNKNOWN_NOTIFICATION_TYPE", "notification type is not declared")
	ErrNoRecipient     = newError(http.StatusUnprocessableEntity, "NO_RECIPIENT", "no recipient")
	ErrNotFound        = newError(http.StatusNotFound, "NOT_FOUND", "not found")
	ErrUnauthenticated = newError(http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
	ErrForbidden       = newError(http.StatusForbidden, "FORBIDDEN", "forbidden")
	ErrTokenInvalid    = newError(http.StatusBadRequest, "TOKEN_INVALID", "invalid or expired link")
	ErrTooManyStreams  = newError(http.StatusTooManyRequests, "TOO_MANY_STREAMS", "too many open notification streams")
)

func invalidInput(msg string) *Error {
	return &Error{Status: ErrInvalidInput.Status, Code: ErrInvalidInput.Code, Message: msg}
}

// permanentError marks a delivery error that retrying will not fix.
type permanentError struct{ err error }

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

// Permanent wraps err so the dispatcher fails the delivery at once instead of
// retrying (invalid address, a 4xx from the provider).
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err (or one it wraps) was marked Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}
