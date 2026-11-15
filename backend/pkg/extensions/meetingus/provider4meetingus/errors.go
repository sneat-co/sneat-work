package provider4meetingus

import (
	"errors"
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
	KindUnavailable    Kind = "unavailable"     // a READ could not be completed; nothing was changed
	KindUnknownOutcome Kind = "unknown_outcome" // a MUTATION may or may not have been applied: reconcile by reading back
	KindInvalidProfile Kind = "invalid_profile"
	KindInvalidRequest Kind = "invalid_request"
	KindMismatch       Kind = "profile_mismatch" // existing room does not match the requested profile
	// KindNotLive: an eject completed, but some given sessions were not live
	// (Daily answers 200 {"ejectedIds":[]} for them): nothing was ejected for
	// those; the live ones were. Neither UnknownOutcome nor
	// DefinitelyNotApplied: the call's outcome is known.
	KindNotLive Kind = "not_live"
	// KindTruncated: a presence readback listed more connections than one
	// page the client accepts; the list returned WITH it is a partial,
	// de-duplicated one. Callers treat the room as "everyone shown" (the
	// conservative reading: no slot freed, never empty).
	KindTruncated Kind = "truncated"
	// KindStreamingNotAllowed: the provider account cannot live stream (plan
	// or feature not enabled). A definite refusal: nothing changed.
	KindStreamingNotAllowed Kind = "streaming_not_allowed"
	// KindBadStreamKey: a destination refused the publish (wrong or revoked
	// stream key). Reported asynchronously by a provider event.
	KindBadStreamKey Kind = "bad_stream_key"
	// KindDestinationDropped: a destination stopped accepting media while the
	// stream ran. Reported asynchronously by a provider event.
	KindDestinationDropped Kind = "destination_dropped"
	// KindStreamUpdateRejected: the provider refused a change to a running
	// stream (layout or endpoints); the stream keeps running unchanged.
	// Reported asynchronously by a provider event.
	KindStreamUpdateRejected Kind = "stream_update_rejected"
	// KindStreamFailed: any other stream error or warning a provider event
	// reports, without a qualified cause. Reported asynchronously.
	KindStreamFailed Kind = "stream_failed"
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
	ErrUnknownOutcome = &Error{Kind: KindUnknownOutcome}
	ErrInvalidProfile = &Error{Kind: KindInvalidProfile}
	ErrInvalidRequest = &Error{Kind: KindInvalidRequest}
	ErrMismatch       = &Error{Kind: KindMismatch}
	ErrNotLive        = &Error{Kind: KindNotLive}
	ErrTruncated      = &Error{Kind: KindTruncated}

	ErrStreamingNotAllowed = &Error{Kind: KindStreamingNotAllowed}
	ErrBadStreamKey        = &Error{Kind: KindBadStreamKey}
	ErrDestinationDropped  = &Error{Kind: KindDestinationDropped}

	ErrStreamUpdateRejected = &Error{Kind: KindStreamUpdateRejected}
	ErrStreamFailed         = &Error{Kind: KindStreamFailed}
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

// KindOf returns the Kind of err, or "" when err is not a transport *Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

// StatusOf returns the HTTP status recorded in err, or 0.
func StatusOf(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// UnknownOutcome reports that a mutation may have been applied. Callers must
// keep any reservation and reconcile by reading back before retrying.
func UnknownOutcome(err error) bool { return KindOf(err) == KindUnknownOutcome }

// DefinitelyNotApplied reports that the provider answered with a definite
// refusal, so the mutation had no effect and may be retried or abandoned.
// KindMismatch is deliberately not included: a differing room exists.
func DefinitelyNotApplied(err error) bool {
	switch KindOf(err) {
	case KindNotFound, KindConflict, KindRateLimited, KindUnauthorised, KindInvalidProfile, KindInvalidRequest, KindStreamingNotAllowed:
		return true
	}
	return false
}
