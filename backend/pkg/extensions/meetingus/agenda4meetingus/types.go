// Package agenda4meetingus is a pure, dependency-free agenda scheduler for a
// timed meeting (the reusable group video room).
//
// Given a product-supplied plan, the scheduled window, the population, an
// append-only list of adjustments and "now", Compute returns the full agenda:
// per-slot start/end, the current slot, remaining/elapsed time, the speaker,
// pending turns and the informal/extension phase. It never reads a clock or a
// database and never panics; an illegal adjustment is reported as a typed
// Error in Result.Rejected. Same inputs give the same output.
// See README.md for the semantics and the ambiguity decisions.
package agenda4meetingus

import "time"

// Error is a typed, comparable error code (use errors.Is).
type Error string

// Error implements the error interface.
func (e Error) Error() string { return string(e) }

// Input-level errors: Compute returns them and no agenda.
const (
	ErrInvalidWindow            Error = "invalid_window"
	ErrInvalidExtension         Error = "invalid_extension"
	ErrInvalidPlan              Error = "invalid_plan"
	ErrDuplicateSlotID          Error = "duplicate_slot_id"
	ErrDuplicateParticipant     Error = "duplicate_participant"
	ErrEmptyParticipantID       Error = "empty_participant_id"
	ErrUnknownTurnOwner         Error = "unknown_turn_owner"
	ErrDuplicateTurnOwner       Error = "duplicate_turn_owner"
	ErrInvalidArrival           Error = "invalid_arrival"
	ErrLateTurnDurationRequired Error = "late_turn_duration_required"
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
	ErrNotInElectorate       Error = "not_in_electorate"
	ErrAlreadyApproved       Error = "already_approved"
)

// ExtensionDuration is the "+60 s once per turn" amount.
const ExtensionDuration = 60 * time.Second

// EndEarlyLapse is how long an end-early request stays open.
const EndEarlyLapse = 60 * time.Second

// SlotKind classifies a plan slot. Only KindTurn slots can be skipped,
// extended or reordered and take part in late-arrival appending. Any other
// non-empty kind is accepted and treated generically.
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
	ID   string   `json:"id"`
	Kind SlotKind `json:"kind"`
	// Duration is the planned duration, > 0.
	Duration time.Duration `json:"duration"`
	// OwnerID is the participant who speaks. Required for KindTurn (must be in
	// Population.AtStart, at most one turn per owner); optional otherwise.
	OwnerID string `json:"ownerId,omitempty"`
}

// Plan is the product-supplied ordered plan. The package applies no product
// rule (such as a turn-length formula): the plan is an input.
type Plan struct {
	Slots []PlanSlot `json:"slots"`
	// LateTurnDuration is the duration of the turn appended for each late
	// arrival. Required (> 0) when Population.Late is non-empty.
	LateTurnDuration time.Duration `json:"lateTurnDuration"`
}

// Arrival is a participant who joined after the scheduled start.
type Arrival struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// Population is the set of participants. AtStart is in the product's order
// (for example a seeded shuffle); the package does not reorder it.
type Population struct {
	AtStart []string  `json:"atStart"`
	Late    []Arrival `json:"late"`
}

// Interval is a half-open connection interval [Start, End); a zero End means
// open-ended.
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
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
	Kind AdjustmentKind `json:"kind"`
	// At is the server-authoritative instant the adjustment was made.
	At time.Time `json:"at"`
	// By is the acting participant.
	By string `json:"by"`
	// Order is the new order of the pending turn owners (AdjReorder only).
	Order []string `json:"order,omitempty"`
}

// Input is everything Compute needs.
type Input struct {
	// Start and End are the scheduled window [Start, End).
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Extension is the informal extension after End (0 = none).
	Extension  time.Duration `json:"extension"`
	Plan       Plan          `json:"plan"`
	Population Population    `json:"population"`
	// Presence maps participant ID to connection intervals. A nil map means
	// presence is unknown: everyone counts as connected, so no automatic skip
	// happens and no ErrNotConnected is raised. A non-nil map means a
	// participant without an entry was never connected.
	Presence    map[string][]Interval `json:"presence,omitempty"`
	Adjustments []Adjustment          `json:"adjustments"`
	// Now is the instant to evaluate at (supplied by the caller).
	Now time.Time `json:"now"`
}

// Phase is the meeting phase at Now.
type Phase string

// Phases.
const (
	PhaseNotStarted Phase = "not_started"
	PhaseStructured Phase = "structured"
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
	// StatusDropped: skipped for good (second skip).
	StatusDropped SlotStatus = "dropped"
	// StatusCut: never started because the structured agenda ended first.
	StatusCut SlotStatus = "cut"
)

// SlotResult is one slot instance. A skipped turn appears once as skipped and
// again later (Attempt 2) as its re-queued instance.
type SlotResult struct {
	ID      string   `json:"id"`
	Kind    SlotKind `json:"kind"`
	OwnerID string   `json:"ownerId,omitempty"`
	Attempt int      `json:"attempt"`
	// Late marks a turn appended for a late arrival.
	Late     bool          `json:"late"`
	Planned  time.Duration `json:"planned"`
	Extended bool          `json:"extended"`
	Status   SlotStatus    `json:"status"`
	// Start and End are zero for cut slots. For slots not yet over they are
	// projections assuming no further adjustment (a paused slot is projected
	// as if resumed at Now). For a skipped/dropped slot Start==End unless it
	// was skipped mid-turn.
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Truncated bool      `json:"truncated"`
	// SkipReason is "absent" or "master" for skipped and dropped slots.
	SkipReason string `json:"skipReason,omitempty"`
}

// PendingTurn is a turn that has not started.
type PendingTurn struct {
	SlotID  string `json:"slotId"`
	OwnerID string `json:"ownerId"`
}

// EarlyEndOutcome is the state of an end-early request.
type EarlyEndOutcome string

// End-early outcomes.
const (
	EarlyEndPending  EarlyEndOutcome = "pending"
	EarlyEndApproved EarlyEndOutcome = "approved"
	EarlyEndLapsed   EarlyEndOutcome = "lapsed"
)

// EarlyEndRecord is one end-early request.
type EarlyEndRecord struct {
	RequestedAt time.Time `json:"requestedAt"`
	RequestedBy string    `json:"requestedBy"`
	LapsesAt    time.Time `json:"lapsesAt"`
	// Electorate are the participants connected (or, with unknown presence,
	// present) when the request was made; the requester is one of them.
	Electorate []string        `json:"electorate"`
	Approvals  []string        `json:"approvals"`
	Outcome    EarlyEndOutcome `json:"outcome"`
	// ApprovedAt is set when Outcome is approved.
	ApprovedAt time.Time `json:"approvedAt"`
}

// Rejection is an adjustment that was not applied.
type Rejection struct {
	// Index is the index in Input.Adjustments.
	Index int            `json:"index"`
	Kind  AdjustmentKind `json:"kind"`
	Err   Error          `json:"err"`
}

// Result is the computed agenda.
type Result struct {
	Phase Phase `json:"phase"`
	// Slots lists every slot instance in start order, including skipped and cut ones.
	Slots []SlotResult `json:"slots"`
	// CurrentIndex indexes Slots, -1 when no slot is current.
	CurrentIndex int `json:"currentIndex"`
	// Speaker is the owner of the current slot ("" when none).
	Speaker string `json:"speaker"`
	// SlotElapsed / SlotRemaining are for the current slot (planned + extension), on the pausable slot clock.
	SlotElapsed   time.Duration `json:"slotElapsed"`
	SlotRemaining time.Duration `json:"slotRemaining"`
	// MeetingElapsed / MeetingRemaining are wall-clock within [Start, End); pausing does not change them.
	MeetingElapsed   time.Duration `json:"meetingElapsed"`
	MeetingRemaining time.Duration `json:"meetingRemaining"`
	Paused           bool          `json:"paused"`
	// Master is the current meeting master ("" for none).
	Master  string        `json:"master"`
	Pending []PendingTurn `json:"pending"`
	// Informal is true in PhaseInformal and PhaseExtension.
	Informal bool `json:"informal"`
	// StructuredEnd is when the structured agenda ends (projected before it has happened) and
	// StructuredEndedBy is "plan", "early_end" or "scheduled_end".
	StructuredEnd     time.Time `json:"structuredEnd"`
	StructuredEndedBy string    `json:"structuredEndedBy"`
	// ExtensionEnd is End + Extension.
	ExtensionEnd time.Time        `json:"extensionEnd"`
	EarlyEnds    []EarlyEndRecord `json:"earlyEnds"`
	// Unscheduled are late arrivals who got no turn because the closing had started or the agenda was over.
	Unscheduled []string `json:"unscheduled"`
	// Rejected are adjustments that were not applied, in input order.
	Rejected []Rejection `json:"rejected"`
	// NotYetEffective are indexes of adjustments with At after Now.
	NotYetEffective []int `json:"notYetEffective"`
}
