package provider4meetingus

import (
	"fmt"
	"time"
)

// Kind classifies a transport failure.
type Kind string

const (
	KindNotFound       Kind = "not_found"
	KindConflict       Kind = "conflict"
	KindRateLimited    Kind = "rate_limited"
	KindUnauthorised   Kind = "unauthorised"
	KindUnavailable    Kind = "unavailable" // includes unknown outcome: a mutation may have been applied
	KindInvalidProfile Kind = "invalid_profile"
	KindInvalidRequest Kind = "invalid_request"
	KindMismatch       Kind = "profile_mismatch" // existing room does not match the requested profile
)

// Error is the only error type the port returns. It deliberately carries no
// provider body, URL, credential or underlying error.
type Error struct {
	Kind       Kind
	Op         string
	Status     int           // HTTP status when known, else 0
	RetryAfter time.Duration // set for KindRateLimited when the provider said so
}

// Sentinels for errors.Is matching by Kind.
var (
	ErrNotFound       = &Error{Kind: KindNotFound}
	ErrConflict       = &Error{Kind: KindConflict}
	ErrRateLimited    = &Error{Kind: KindRateLimited}
	ErrUnauthorised   = &Error{Kind: KindUnauthorised}
	ErrUnavailable    = &Error{Kind: KindUnavailable}
	ErrInvalidProfile = &Error{Kind: KindInvalidProfile}
	ErrInvalidRequest = &Error{Kind: KindInvalidRequest}
	ErrMismatch       = &Error{Kind: KindMismatch}
)

// Error implements error with fixed, secret-free text.
func (e *Error) Error() string {
	return fmt.Sprintf("meetingus provider: %s (op=%s status=%d)", e.Kind, e.Op, e.Status)
}

// Is matches any *Error of the same Kind, so errors.Is(err, ErrNotFound) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Kind == e.Kind
}

// NewError builds a typed error.
func NewError(kind Kind, op string, status int) *Error {
	return &Error{Kind: kind, Op: op, Status: status}
}
