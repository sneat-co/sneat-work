// Package consent4meetingus is the pure, storage-agnostic recording-consent
// domain of the reusable group video room: types, an append-only event model
// and pure decision functions. See README.md for the rules and the spec
// sentences they implement.
//
// The package never reads a clock: every instant is supplied by the caller.
package consent4meetingus

import "time"

// Err is a constant, comparable error code. Use errors.Is.
type Err string

// Error implements error.
func (e Err) Error() string { return "consent4meetingus: " + string(e) }

// Typed errors returned by Apply, Submit and Store implementations.
const (
	ErrInvalidCommand     Err = "invalid_command"
	ErrCauseInvalid       Err = "invalid_cause"
	ErrInvalidScope       Err = "invalid_scope"
	ErrInvalidAnswer      Err = "invalid_answer"
	ErrInvalidDisclosure  Err = "invalid_disclosure"
	ErrSequenceGap        Err = "sequence_gap"
	ErrUserMismatch       Err = "user_mismatch"
	ErrCommandIDReused    Err = "command_id_reused"
	ErrTimeRegression     Err = "time_regression"
	ErrNoPendingAsk       Err = "no_pending_ask"
	ErrOccurrenceMismatch Err = "occurrence_mismatch"
	ErrScopeNotOffered    Err = "scope_not_offered"
	ErrDisclosureMismatch Err = "disclosure_mismatch"
	ErrSequenceConflict   Err = "sequence_conflict"
	ErrInvalidAppend      Err = "invalid_append"
)

// UserID is the authenticated user reference.
type UserID string

// OccurrenceID identifies one call (a specific date/time occurrence) of a series.
type OccurrenceID string

// ScopeKind is the extent of an answer or withdrawal.
type ScopeKind string

// Scope kinds.
const (
	ScopeSeries ScopeKind = "series" // all calls of the group
	ScopeCall   ScopeKind = "call"   // one named call
	ScopeNone   ScopeKind = "none"   // "No" in a series prompt
)

// Scope is a scope kind plus, for ScopeCall, the occurrence it names.
// On an asked event Occurrence is the call the prompt is about for both
// prompt kinds.
type Scope struct {
	Kind       ScopeKind
	Occurrence OccurrenceID
}

// Answer is yes or no.
type Answer string

// Answers. There is no "unknown": no answer is represented by no event.
const (
	AnswerYes Answer = "yes"
	AnswerNo  Answer = "no"
)

// Kind is the call kind, which selects the disclosure variant.
type Kind string

// Call kinds.
const (
	KindGroup    Kind = "group"
	KindOneToOne Kind = "one_to_one"
)

// Disclosure identifies what a person was told: version, hash and call kind.
type Disclosure struct {
	Version int
	Hash    string
	Kind    Kind
}

// EventType is the kind of an event.
type EventType string

// Event types.
const (
	EventAsked      EventType = "asked"
	EventAnswered   EventType = "answered"
	EventWithdrawn  EventType = "withdrawn"
	EventSuperseded EventType = "superseded" // disclosure changed
)

// CauseKind says what caused an event. No free text is stored.
type CauseKind string

// Cause kinds.
const (
	CauseUser             CauseKind = "user"
	CauseSystem           CauseKind = "system"
	CauseDisclosureChange CauseKind = "disclosure_change"
)

// Cause records who or what caused an event. By is set for CauseUser.
type Cause struct {
	Kind CauseKind
	By   UserID
}

// Event is one append-only fact about one user's consent stream.
// Seq starts at 1 and has no gaps.
type Event struct {
	Seq        int
	CommandID  string
	Type       EventType
	User       UserID
	Scope      Scope
	Answer     Answer
	Disclosure Disclosure
	At         time.Time
	Cause      Cause
}

// Reason is the reason code of a Decision.
type Reason string

// Reason codes.
const (
	ReasonNoAnswer        Reason = "no_answer"
	ReasonRefusedCall     Reason = "refused_call"
	ReasonRefusedSeries   Reason = "refused_series"
	ReasonWithdrawn       Reason = "withdrawn"
	ReasonStaleDisclosure Reason = "stale_disclosure"
	ReasonConsentedSeries Reason = "consented_series"
	ReasonConsentedCall   Reason = "consented_call"
)

// Decision is the effective consent of one user for one occurrence.
// Seq is the sequence number of the deciding event (0 for no_answer).
type Decision struct {
	Consented bool
	Reason    Reason
	Seq       int
}

// Blocking names a user who prevents recording and why. For server use only.
type Blocking struct {
	User   UserID
	Reason Reason
}

// Record is the current state of a stream derived from its events.
type Record struct {
	User         UserID
	LastSeq      int
	PendingAsk   *Event // most recent unanswered ask, if any
	LastAnswer   *Event // most recent answered event
	LastWithdraw *Event
}

// Derive builds the Record of one user's events (ordered by Seq).
func Derive(events []Event) Record {
	var r Record
	for i := range events {
		e := events[i]
		r.User = e.User
		r.LastSeq = e.Seq
		switch e.Type {
		case EventAsked:
			r.PendingAsk = &events[i]
		case EventAnswered:
			r.PendingAsk = nil
			r.LastAnswer = &events[i]
		case EventSuperseded:
			r.PendingAsk = nil
		case EventWithdrawn:
			r.LastWithdraw = &events[i]
		}
	}
	return r
}
