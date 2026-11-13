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
	ErrInvalidStream      Err = "invalid_stream"
	ErrNoPendingAsk       Err = "no_pending_ask"
	ErrOccurrenceMismatch Err = "occurrence_mismatch"
	ErrScopeNotOffered    Err = "scope_not_offered"
	ErrDisclosureMismatch Err = "disclosure_mismatch"
	ErrSequenceConflict   Err = "sequence_conflict"
	ErrInvalidAppend      Err = "invalid_append"
	// ErrReadAfterWrite: a Head or Load after an Append in the same
	// transaction (Firestore rejects reads after writes; so does every
	// conforming store, the in-memory one included).
	ErrReadAfterWrite Err = "read_after_write"

	// ErrBlockingNotPersisted means a withdrawal or refusal may not have
	// been recorded (after an ambiguous commit it may in fact be stored):
	// retry with the SAME command id, which replays if it was. Until then
	// the caller MUST treat the person's consent state as UNKNOWN: stop any
	// recording and forbid starting one until the command is persisted or
	// the person is removed from the call.
	ErrBlockingNotPersisted Err = "blocking_not_persisted"
)

// UserID is the authenticated user reference.
type UserID string

// OccurrenceID is an OPAQUE, stable, immutable identifier of one call of a
// series (for example the meeting/session id). It must never be a date or
// time string and must not change when the call is rescheduled: a call-level
// refusal or withdrawal is keyed by it and persists across reschedules.
type OccurrenceID string

// Occurrence is an occurrence id together with its CURRENT scheduled start.
// A call-level "yes" counts only while the start equals the one the person
// was shown when answering.
type Occurrence struct {
	ID    OccurrenceID
	Start time.Time
}

// Purpose is what a consent is for. Only PurposeRecording exists; the
// recording gate rejects events of any other purpose.
type Purpose string

// PurposeRecording is the only supported purpose.
const PurposeRecording Purpose = "recording"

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
// Version is the per-series disclosure revision: it increases on EVERY change
// (audience setting, who set it, wording, locale) and is never reused, so a
// return to an earlier content still gets a new, higher version. A consent
// counts only if its Version, Hash and Kind equal the current ones.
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

// CauseCode is the fixed reason code of a system cause. No free text.
type CauseCode string

// CodeMembershipEnded is the only code allowed on a system withdrawal.
const CodeMembershipEnded CauseCode = "membership_ended"

// Cause records who or what caused an event. By is set for CauseUser; Code
// is set for a system withdrawal (CodeMembershipEnded).
type Cause struct {
	Kind CauseKind
	By   UserID
	Code CauseCode
}

// Event is one append-only fact about one user's consent stream.
// Seq starts at 1 and has no gaps. At is the instant of record (clamped to
// never precede the previous event); ClaimedAt is the instant the command
// claimed. OccurrenceStart is the scheduled start of the call a call-level
// prompt/answer named.
type Event struct {
	Seq             int
	CommandID       string
	Purpose         Purpose
	Type            EventType
	User            UserID
	Scope           Scope
	Answer          Answer
	Disclosure      Disclosure
	OccurrenceStart time.Time
	At              time.Time
	ClaimedAt       time.Time
	Cause           Cause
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
	ReasonInvalidStream   Reason = "invalid_stream"  // corrupt, gapped, foreign or malformed events
	ReasonInvalidRequest  Reason = "invalid_request" // empty occurrence id or zero start
)

// Decision is the effective consent of one user for one occurrence.
// Seq is the sequence number of the deciding event (0 for no_answer).
type Decision struct {
	Consented bool
	Reason    Reason
	Seq       int
}

// Blocking names a user who prevents recording and why. SERVER ONLY: never
// show it, or anything derived from it, to participants. Participants may
// only ever see "Waiting for everyone to agree": not who, and not whether
// someone refused or simply has not answered (in groups of 2 to 6 that
// identifies the person).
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
