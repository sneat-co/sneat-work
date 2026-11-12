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
	ErrInvalidWindow            Error = "invalid_window"
	ErrInvalidExtension         Error = "invalid_extension"
	ErrInvalidGrace             Error = "invalid_grace"
	ErrInvalidPlan              Error = "invalid_plan"
	ErrDuplicateSlotID          Error = "duplicate_slot_id"
	ErrDuplicateTurnOwner       Error = "duplicate_turn_owner"
	ErrEmptyParticipantID       Error = "empty_participant_id"
	ErrLateTurnDurationRequired Error = "late_turn_duration_required"
	ErrInvalidSeq               Error = "invalid_seq"
	ErrDuplicateSeq             Error = "duplicate_seq"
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
)

// ExtensionDuration is the "+60 s once per turn" amount.
const ExtensionDuration = 60 * time.Second

// EndEarlyLapse is how long an end-early request stays open.
const EndEarlyLapse = 60 * time.Second

// SlotKind classifies a plan slot. Only KindTurn slots can be skipped,
// extended or reordered and take part in late-joiner appending. KindClosing is
// anchored to the scheduled end. Any other non-empty kind is accepted and run
// in plan order.
type SlotKind string

// Well-known slot kinds.
const (
	KindOpening SlotKind = "opening"
	KindTurn    SlotKind = "turn"
	KindClosing SlotKind = "closing"
)

// PlanSlot is one product-supplied slot.
type PlanSlot struct {
	// ID is unique within the plan and non-empty.
	ID   string
	Kind SlotKind
	// Duration is the planned duration, > 0.
	Duration time.Duration
	// OwnerID is the participant who speaks. Required and unique for KindTurn
	// (the plan lists the expected members in the product's order); optional otherwise.
	OwnerID string
}

// Plan is the product-supplied ordered plan. The package applies no product
// rule (such as a turn-length formula): the plan is an input. At most one
// KindClosing slot is allowed.
type Plan struct {
	Slots []PlanSlot
	// LateTurnDuration is the duration of the turn appended for a late joiner
	// who has no turn slot in the plan. Required (> 0) when the connection
	// evidence names a participant who owns no plan turn.
	LateTurnDuration time.Duration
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
	// Connections is the raw connection evidence per participant ID. Evidence
	// received after Now is ignored. No (usable) evidence at all means nobody is
	// connected and the result is flagged for review.
	Connections map[string][]Interval
	Adjustments []Adjustment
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
	// so later-received evidence may still change it.
	Provisional bool
	// Final: the decision was taken at or before Now and is older than Grace; no
	// later evidence can change this slot's identity or start. False for projections.
	Final bool
}

// PendingTurn is a turn that has not started.
type PendingTurn struct {
	SlotID  string
	OwnerID string
}

// EarlyEndOutcome is the state of an end-early request.
type EarlyEndOutcome string

// End-early outcomes.
const (
	EarlyEndPending  EarlyEndOutcome = "pending"
	EarlyEndApproved EarlyEndOutcome = "approved"
	EarlyEndLapsed   EarlyEndOutcome = "lapsed"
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
	// ApprovedAt is set when Outcome is approved.
	ApprovedAt time.Time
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
	// SlotElapsed / SlotRemaining are for the current slot (planned + extension), on the pausable slot clock.
	SlotElapsed   time.Duration
	SlotRemaining time.Duration
	// MeetingElapsed / MeetingRemaining are wall-clock within [Start, End); pausing does not change them.
	MeetingElapsed   time.Duration
	MeetingRemaining time.Duration
	Paused           bool
	// PausedAt is the instant the slot clock last stopped (zero when not paused).
	PausedAt time.Time
	// Master is the current meeting master ("" for none).
	Master  string
	Pending []PendingTurn
	// Informal is true in PhaseInformal and PhaseExtension.
	Informal bool
	// StructuredEnd is when the structured agenda ends (projected before it has happened) and
	// StructuredEndedBy is "plan", "early_end" or "scheduled_end".
	StructuredEnd     time.Time
	StructuredEndedBy string
	// ExtensionEnd is End + Extension.
	ExtensionEnd time.Time
	EarlyEnds    []EarlyEndRecord
	// Unscheduled are participants who joined but got no turn because the closing had started or the agenda was over.
	Unscheduled []string
	// Rejected are adjustments that were not applied, in input order.
	Rejected []Rejection
	// NotYetEffective are indexes of adjustments with At after Now.
	NotYetEffective []int
	// Provisional: some already-taken decision is less than Grace old.
	Provisional bool
	// Version is monotonic: the highest effective adjustment Seq plus the number of
	// final (older than Grace) slot decisions. Two readers with the same Version
	// and Now-independent inputs see the same final decisions.
	Version int64
	// NeedsReview and ReviewReasons flag evidence problems ("no_connection_evidence", "invalid_interval").
	NeedsReview   bool
	ReviewReasons []string
}
