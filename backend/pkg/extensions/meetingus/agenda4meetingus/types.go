// Package agenda4meetingus is a pure, dependency-free agenda scheduler for a
// timed meeting (the reusable group video room).
//
// Given a product-supplied plan, the scheduled window, raw connection evidence
// (provider time and received time), an append-only list of adjustments and
// "now", Compute returns the full agenda: per-slot start/end, the current slot,
// remaining/elapsed time, the speaker, pending turns and the informal/extension
// phase. It never reads a clock or a database and never panics; an illegal
// adjustment is reported as a typed Error in Result.Rejected. Same inputs give
// the same output (input order does not matter). Result.Timeline is the JSON
// wire shape for thin clients.
// See README.md for the semantics and the rulings.
package agenda4meetingus

import (
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/meetingtime4meetingus"
)

// Interval is the shared connection-evidence type.
type Interval = meetingtime4meetingus.Interval

// DefaultGrace is used when Input.Grace is zero.
const DefaultGrace = meetingtime4meetingus.DefaultGrace

// Error is a typed, comparable error code (use errors.Is).
type Error string

// Error implements the error interface.
func (e Error) Error() string { return string(e) }

// Input-level errors: Compute returns them and no agenda.
const (
	ErrInvalidWindow      Error = "invalid_window"
	ErrInvalidExtension   Error = "invalid_extension"
	ErrInvalidGrace       Error = "invalid_grace"
	ErrInvalidPlan        Error = "invalid_plan"
	ErrDuplicateSlotID    Error = "duplicate_slot_id"
	ErrDuplicateTurnOwner Error = "duplicate_turn_owner"
	ErrEmptyParticipantID Error = "empty_participant_id"
	ErrInvalidSeq         Error = "invalid_seq"
	ErrDuplicateSeq       Error = "duplicate_seq"
)

// Adjustment-level errors: reported in Result.Rejected.
const (
	ErrUnknownAdjustment     Error = "unknown_adjustment"
	ErrAdjustmentBeforeStart Error = "adjustment_before_start"
	ErrAdjustmentAfterEnd    Error = "adjustment_after_end"
	ErrUnknownParticipant    Error = "unknown_participant"
	ErrNotConnected          Error = "not_connected"
	ErrNotMaster             Error = "not_master"
	ErrMasterAlreadySet      Error = "master_already_set"
	ErrAlreadyPaused         Error = "already_paused"
	ErrNotPaused             Error = "not_paused"
	ErrStructuredEnded       Error = "structured_ended"
	ErrNoCurrentSlot         Error = "no_current_slot"
	ErrNotATurn              Error = "not_a_turn"
	ErrAlreadyExtended       Error = "already_extended"
	ErrReorderMismatch       Error = "reorder_mismatch"
	ErrNoEndEarlyRequest     Error = "no_end_early_request"
	ErrEndEarlyInProgress    Error = "end_early_in_progress"
	ErrEndEarlyLapsed        Error = "end_early_lapsed"
	ErrAlreadyApproved       Error = "already_approved"
	// ErrNotEligible: the participant may not take the master seat (Input.MasterEligible).
	ErrNotEligible Error = "not_eligible"
	// ErrNotVoter: the participant may not request, approve or decline an early end (Input.Voters).
	ErrNotVoter Error = "not_voter"
	// ErrNotSpeaker: only the current turn's owner may say they are done.
	ErrNotSpeaker Error = "not_speaker"
	// ErrEndEarlyTooLate: less than Grace + EndEarlyMargin remains before the
	// scheduled end, so an early end could not take effect before it (m3).
	ErrEndEarlyTooLate Error = "end_early_too_late"
)

// DefaultMaxPause is the longest a pause may hold the clock when Plan.MaxPause is zero.
const DefaultMaxPause = 5 * time.Minute

// ExtensionDuration is the "+60 s once per turn" amount.
const ExtensionDuration = 60 * time.Second

// EndEarlyLapse is how long an end-early request stays open.
const EndEarlyLapse = 60 * time.Second

// EndEarlyMargin: an end-early request needs at least Grace + EndEarlyMargin
// before the scheduled end (m3, 2026-11-13).
const EndEarlyMargin = 5 * time.Second

// SlotKind classifies a plan slot. Only KindTurn and KindTopic slots can be
// skipped, extended or marked done; only KindTurn slots are reordered, wait
// for an absent owner and are listed in Result.Pending. KindClosing is
// anchored to the scheduled end. Any other non-empty kind is accepted and run
// in plan order.
type SlotKind string

// Well-known slot kinds.
const (
	KindOpening SlotKind = "opening"
	KindTurn    SlotKind = "turn"
	KindClosing SlotKind = "closing"
	// KindTopic is a timeboxed agenda item (T1, 2026-11-13): a planned
	// duration, a Title and an optional owner who presents it. A topic never
	// waits for or skips an absent owner; it runs in plan order like a turn
	// and follows the same MinTurn / no_time rules.
	KindTopic SlotKind = "topic"
)

// PlanSlot is one product-supplied slot.
type PlanSlot struct {
	// ID is unique within the plan and non-empty. For a KindTopic slot a
	// product should use its own stable item id, so decisions, follow-ups and
	// carry-over can be keyed by the slot id of the result.
	ID   string
	Kind SlotKind
	// Duration is the planned duration, > 0.
	Duration time.Duration
	// OwnerID is the participant who speaks. Required and unique for KindTurn
	// (the plan lists the expected members in the product's order); optional otherwise.
	// A topic's owner presents it but is not a gate and is not added to the roster.
	OwnerID string
	// Title is passed through to SlotResult.Title and the wire slot (optional).
	Title string
}

// Plan is the product-supplied ordered plan. The package applies no product
// rule (such as a turn-length formula): the plan is an input. At most one
// KindClosing slot is allowed.
type Plan struct {
	Slots []PlanSlot
	// LateTurnDuration is the duration of the turn appended for a late joiner:
	// an expected member (Input.Expected) who has no turn slot in the plan.
	// Zero means late joiners get no turn (valid): they are listed in Unscheduled.
	LateTurnDuration time.Duration
	// MaxPause is how long a pause may hold the slot clock before it resumes by
	// itself (a present master who never resumes). Zero means DefaultMaxPause.
	MaxPause time.Duration
	// MinTurn is the shortest turn worth starting: a pending turn starts only if
	// at least MinTurn remains before the closing starts. Zero means any
	// positive remainder.
	MinTurn time.Duration
}

// AdjustmentKind is the type of an adjustment.
type AdjustmentKind string

// Adjustment kinds.
const (
	AdjMasterSet       AdjustmentKind = "master_set"
	AdjMasterRelease   AdjustmentKind = "master_release"
	AdjPause           AdjustmentKind = "pause"
	AdjResume          AdjustmentKind = "resume"
	AdjSkip            AdjustmentKind = "skip"
	AdjExtend          AdjustmentKind = "extend"
	AdjReorder         AdjustmentKind = "reorder"
	AdjEndEarlyRequest AdjustmentKind = "end_early_request"
	AdjEndEarlyApprove AdjustmentKind = "end_early_approve"
	// AdjDone: the current turn's owner ends their own turn early; it is
	// done (not re-queued) and the next slot starts at once. For a topic: its
	// owner, or the master when the topic has no owner or the owner is not
	// connected.
	AdjDone AdjustmentKind = "done"
	// AdjEndEarlyDecline: a voter declines the open end-early request; it
	// cannot pass (every voter must approve), so it ends at once as declined.
	AdjEndEarlyDecline AdjustmentKind = "end_early_decline"
)

// Adjustment is one append-only record.
type Adjustment struct {
	// Seq is the required, unique (>= 1) write sequence. Adjustments apply in
	// (At, Seq) order, so equal timestamps are never ambiguous.
	Seq  int
	Kind AdjustmentKind
	// At is the server-authoritative instant the adjustment was made.
	At time.Time
	// By is the acting participant.
	By string
	// Order is the new order of the pending turn owners (AdjReorder only).
	Order []string
}

// Input is everything Compute needs. Compute does not modify it.
type Input struct {
	// Start and End are the scheduled window [Start, End).
	Start time.Time
	End   time.Time
	// Extension is the informal extension after End (0 = none).
	Extension time.Duration
	// Grace is the evidence-lateness tolerance: a decision at boundary B uses
	// only evidence received by B+Grace. Zero means DefaultGrace (30 s); use a
	// tiny positive value such as time.Nanosecond for "no grace".
	Grace time.Duration
	Plan  Plan
	// Expected lists additional expected members who own no plan turn (the plan's
	// turn owners are expected members too). Only expected members get speaking
	// turns; evidence for anyone else is reported in Result.Observers.
	Expected []string
	// Connections is the raw connection evidence per participant ID. Evidence
	// received after Now is ignored. No (usable) evidence at all means nobody is
	// connected and the result is flagged for review.
	Connections map[string][]Interval
	Adjustments []Adjustment
	// Voters, when non-nil, are the only participants who may request,
	// approve or decline an early end and who count as voters (D-155 (a)
	// applied to this set). Nil keeps every known participant (expected
	// members and observers). Additive (review MA-2): a host passes the
	// roster so an observer such as a mentor never votes.
	Voters []string
	// MasterEligible, when non-nil, are the only participants who may take
	// the master seat. Nil keeps every known participant.
	MasterEligible []string
	// Now is the instant to evaluate at (supplied by the caller).
	Now time.Time
}

// Phase is the meeting phase at Now.
type Phase string

// Phases.
const (
	PhaseNotStarted Phase = "not_started"
	PhaseStructured Phase = "structured"
	// PhaseWaiting: the structured agenda is running but no slot is current
	// (no speaker) because every remaining turn-owner is absent or does not fit.
	PhaseWaiting Phase = "waiting"
	// PhaseInformal: the structured agenda is over (plan finished or early end) but the scheduled end has not passed.
	PhaseInformal  Phase = "informal"
	PhaseExtension Phase = "extension"
	PhaseClosed    Phase = "closed"
)

// SlotStatus is the status of a slot instance at Now.
type SlotStatus string

// Slot statuses.
const (
	StatusPending SlotStatus = "pending"
	StatusCurrent SlotStatus = "current"
	StatusDone    SlotStatus = "done"
	// StatusSkipped: skipped and moved to the end (a later attempt exists).
	StatusSkipped SlotStatus = "skipped"
	// StatusDropped: never ran. SkipReason is "master" (second master skip) or "no_time".
	StatusDropped SlotStatus = "dropped"
	// StatusCut: never started because the structured agenda ended first.
	StatusCut SlotStatus = "cut"
)

// SlotResult is one slot instance. A skipped turn appears once as skipped and
// again later (Attempt 2) as its re-queued instance.
type SlotResult struct {
	ID      string
	Kind    SlotKind
	OwnerID string
	// Title is the plan slot's title ("" for late-joiner turns).
	Title   string
	Attempt int
	// Late marks a turn appended for a late joiner.
	Late     bool
	Planned  time.Duration
	Extended bool
	Status   SlotStatus
	// Start and End are zero for cut slots. For slots not yet over they are
	// projections assuming no further adjustment; a paused slot is projected as
	// if resumed at PausedAt, so projections do not move while paused.
	Start     time.Time
	End       time.Time
	Truncated bool
	// SkipReason is "absent", "master" or "no_time".
	SkipReason string
	// Provisional: the boundary that decided this slot is less than Grace old,
	// so later-received evidence may still change it. Never set on projections.
	Provisional bool
	// ProvisionalUntil is when a provisional slot becomes final (zero when not provisional).
	ProvisionalUntil time.Time
	// Final: the decision was taken at or before Now and is older than Grace; no
	// later evidence can change this slot's identity or start. False for projections.
	Final bool
}

// PendingTurn is a turn that has not started.
type PendingTurn struct {
	SlotID  string
	OwnerID string
}

// NextSlot is the first turn or topic that has not started (Result.Next).
type NextSlot struct {
	SlotID  string
	OwnerID string
	Kind    SlotKind
	Title   string
}

// EarlyEndOutcome is the state of an end-early request.
type EarlyEndOutcome string

// End-early outcomes.
const (
	EarlyEndPending  EarlyEndOutcome = "pending"
	EarlyEndApproved EarlyEndOutcome = "approved"
	EarlyEndLapsed   EarlyEndOutcome = "lapsed"
	// EarlyEndDeclined: a voter declined; the request ended at DeclinedAt.
	EarlyEndDeclined EarlyEndOutcome = "declined"
	// EarlyEndMoot: the structured part ended by plan (or the request would
	// have taken effect at or after the scheduled end) while the request was
	// open. It never counts as an early end (m3, 2026-11-13).
	EarlyEndMoot EarlyEndOutcome = "moot"
)

// EarlyEndRecord is one end-early request (decision D-155 option (a)): the
// voters are whoever is connected at each check.
type EarlyEndRecord struct {
	RequestedAt time.Time
	RequestedBy string
	LapsesAt    time.Time
	// Voters are the participants connected at the last check (the passing
	// instant for an approved request).
	Voters    []string
	Approvals []string
	Outcome   EarlyEndOutcome
	// ApprovedAt is the instant the vote passed (set while the pass is still
	// provisional and when approved). EffectiveAt = ApprovedAt + Grace is when
	// an approved early end takes effect (never backdated); set only when approved.
	ApprovedAt  time.Time
	EffectiveAt time.Time
	// DeclinedBy / DeclinedAt are set for a declined request.
	DeclinedBy string
	DeclinedAt time.Time
}

// WaitReason says why the room has no speaker.
type WaitReason string

// Wait reasons.
const (
	// WaitGrace: the turn owner is not connected at the boundary and Grace has not yet passed.
	WaitGrace WaitReason = "grace"
	// WaitAbsent: every remaining turn-owner is absent.
	WaitAbsent WaitReason = "absent"
	// WaitNoFit: someone is connected (or a topic is queued) but less than MinTurn remains
	// before the closing. For lists the connected turn owners (none for a topic).
	WaitNoFit WaitReason = "no_fit"
)

// Waiting describes a PhaseWaiting room: who it waits for and until when.
type Waiting struct {
	For    []string
	Until  time.Time
	Reason WaitReason
}

// ExpectedState is an expected member's state at Now.
type ExpectedState string

// Expected member states.
const (
	// StateAbsent: no connection evidence for them has been received yet.
	StateAbsent ExpectedState = "absent"
	// StateConnected: connected at Now.
	StateConnected ExpectedState = "connected"
	// StateLeft: has connected before but is not connected at Now.
	StateLeft ExpectedState = "left"
)

// ExpectedMember is one expected member and their state.
type ExpectedMember struct {
	ID    string
	State ExpectedState
}

// Rejection is an adjustment that was not applied.
type Rejection struct {
	// Index is the index in Input.Adjustments.
	Index int
	Seq   int
	Kind  AdjustmentKind
	Err   Error
}

// Result is the computed agenda. Use Timeline for the JSON wire shape.
type Result struct {
	Now   time.Time
	Phase Phase
	// Slots lists every slot instance in start order, including skipped, dropped and cut ones.
	Slots []SlotResult
	// CurrentIndex indexes Slots, -1 when no slot is current.
	CurrentIndex int
	// Speaker is the owner of the current slot ("" when none).
	Speaker string
	// SlotElapsed / SlotRemaining are for the current slot (planned + extension), on the pausable slot
	// clock; SlotRemaining never exceeds the time left before the anchored closing.
	SlotElapsed   time.Duration
	SlotRemaining time.Duration
	// MeetingElapsed / MeetingRemaining are wall-clock within [Start, End); pausing does not change them.
	MeetingElapsed   time.Duration
	MeetingRemaining time.Duration
	Paused           bool
	// PausedAt is the instant the slot clock last stopped (zero when not paused).
	PausedAt time.Time
	// PauseEndsAt is the latest instant the pause can last (zero when not paused):
	// PausedAt+MaxPause, or the closing anchor when that comes first (the closing
	// lifts a pause). A master losing the seat may end it earlier.
	PauseEndsAt time.Time
	// EffectiveNow is the instant a client evaluates the timeline at: PausedAt while
	// paused (projections are frozen there), otherwise Now.
	EffectiveNow time.Time
	// Waiting is set only in PhaseWaiting.
	Waiting *Waiting
	// Expected lists the plan's turn owners then Input.Expected, with their state.
	Expected []ExpectedMember
	// Observers are participants with evidence who are not expected members; they never get a turn.
	Observers []string
	// Master is the current meeting master ("" for none).
	Master string
	// Pending lists the turns (only) that have not started, in start order.
	Pending []PendingTurn
	// Next is the first turn or topic that has not started (nil when none).
	Next *NextSlot
	// Informal is true in PhaseInformal and PhaseExtension.
	Informal bool
	// StructuredEnd is when the structured agenda ends (projected before it has happened) and
	// StructuredEndedBy is "plan", "early_end" or "scheduled_end".
	StructuredEnd     time.Time
	StructuredEndedBy string
	// ExtensionEnd is End + Extension.
	ExtensionEnd time.Time
	// ScheduledEnd is Input.End.
	ScheduledEnd time.Time
	EarlyEnds    []EarlyEndRecord
	// Unscheduled are participants who joined but got no turn because the closing had started or the agenda was over.
	Unscheduled []string
	// Rejected are adjustments that were not applied, in input order.
	Rejected []Rejection
	// NotYetEffective are indexes of adjustments with At after Now.
	NotYetEffective []int
	// Provisional: some already-taken decision is less than Grace old.
	Provisional bool
	// Version is monotonic (never decreases as Now or the evidence grows) and a
	// change detector: the number of adjustments effective at Now, plus the number
	// of connection evidence items received by Now, plus the number of distinct
	// instants at or before Now at which evidence takes effect (a join, a leave,
	// either aged Grace), plus the number of final slot decisions, plus the number
	// of state changes the simulation made at or before Now on its own (a slot
	// started or ended, a late joiner appended, the master seat vacated, a pause
	// ended by MaxPause or the closing, an end-early pass, revert, lapse, decline
	// or approval). The visible timeline (ticking clocks aside) changes only
	// together with one of them.
	Version int64
	// NeedsReview and ReviewReasons flag evidence problems ("no_connection_evidence", "invalid_interval").
	NeedsReview   bool
	ReviewReasons []string

	// ctl is the adjustable state at Now, for Check.
	ctl controls
}
