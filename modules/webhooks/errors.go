package webhooks

import (
	"errors"
	"net/http"
)

// Error is a webhooks failure with a stable machine-readable Code. It
// implements nitro's HTTPError: handlers return it as is.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string   { return e.Message }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any       { return map[string]string{"error": e.Message, "code": e.Code} }

// Is matches any *Error with the same Code.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

func newError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// Stable error codes.
var (
	ErrInvalidInput     = newError(http.StatusUnprocessableEntity, "INVALID_INPUT", "invalid input")
	ErrUnknownEventType = newError(http.StatusUnprocessableEntity, "UNKNOWN_EVENT_TYPE", "event type is not declared")
	ErrPayloadTooLarge  = newError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "payload is too large")
	ErrEndpointLimit    = newError(http.StatusConflict, "ENDPOINT_LIMIT", "too many endpoints")
	ErrEndpointDisabled = newError(http.StatusConflict, "ENDPOINT_DISABLED", "the endpoint is disabled")
	ErrNotFound         = newError(http.StatusNotFound, "NOT_FOUND", "not found")
	ErrUnauthenticated  = newError(http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
	ErrForbidden        = newError(http.StatusForbidden, "FORBIDDEN", "forbidden")
	// ErrSignatureInvalid: an inbound webhook's signature or timestamp is wrong.
	ErrSignatureInvalid = newError(http.StatusUnauthorized, "SIGNATURE_INVALID", "invalid webhook signature")
	// ErrReplayed: an inbound webhook id was already received.
	ErrReplayed = newError(http.StatusConflict, "WEBHOOK_REPLAYED", "webhook already received")
)

func invalidInput(msg string) *Error {
	return &Error{Status: ErrInvalidInput.Status, Code: ErrInvalidInput.Code, Message: msg}
}
