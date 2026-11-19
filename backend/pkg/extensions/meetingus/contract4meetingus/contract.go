// Package contract4meetingus holds the product-facing ports of the reusable
// group video room and their DTOs. It contains no room logic: a product (for
// example CommittedMe) implements EntryAuthority and ScheduleSource, and the
// host binds them to room4meetingus.
//
// Both ports are READ-ONLY by contract and must perform every read through the
// transaction they are given, so that the room's transaction conflict detection
// fences the decision: a change to anything the product read between two room
// transactions makes the later transaction re-run or fail. The room passes a
// wrapper that exposes read methods only.
package contract4meetingus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// ReadTx is the read-only transaction a port must do all its reads through.
type ReadTx = dal.ReadTransaction

// Role is the role requested for an entry. Only RoleParticipant ("on the
// call") can be admitted at launch.
type Role string

const (
	// RoleParticipant is the only admissible role.
	RoleParticipant Role = "participant"
	// RoleWatching is reserved and always refused in the MVP.
	RoleWatching Role = "watching"
)

// ParticipantKind is the kind of person the authority admitted.
type ParticipantKind string

const (
	KindMember ParticipantKind = "member"
	KindMentor ParticipantKind = "mentor"
)

// SessionKind is the kind of scheduled session.
type SessionKind string

const (
	SessionGroup    SessionKind = "group"
	SessionOneToOne SessionKind = "one_to_one"
)

// Class classifies a refusal. A policy refusal is a definite answer about the
// person ("not allowed"); a service refusal means the system could not decide
// or could not complete the entry, which can never be read as absence. A retry
// refusal is neither: the room declined to try right now (its request budget
// was spent) and the person should simply try again; it decides nothing about
// the person and is not a service failure, so it never forces session review.
type Class string

const (
	ClassPolicy  Class = "policy"
	ClassService Class = "service"
	ClassRetry   Class = "retry"
)

// Reason is why an entry was refused.
type Reason string

// Reasons a product's EntryAuthority may return (plan R3 (c) C1).
const (
	ReasonNotFound             Reason = "not_found"
	ReasonNotBooked            Reason = "not_booked"
	ReasonAcceptanceRequired   Reason = "acceptance_required"
	ReasonAcceptancePending    Reason = "acceptance_pending"
	ReasonNotAcceptedStarted   Reason = "not_accepted_started"
	ReasonSuspendedForFunding  Reason = "suspended_for_funding"
	ReasonOpensLater           Reason = "opens_later"
	ReasonEnded                Reason = "ended"
	ReasonMoved                Reason = "moved"
	ReasonCancelled            Reason = "cancelled"
	ReasonRevokedMisconduct    Reason = "revoked_misconduct"
	ReasonAuthorityUnavailable Reason = "authority_unavailable"
	ReasonSkipped              Reason = "skipped"
)

// Reasons only the room itself produces; a product returning one of them is a
// malformed decision.
const (
	ReasonRoleRefused Reason = "role_refused"
	// ReasonTooManyDevices (policy): every device slot of the person is
	// CONFIRMED connected: an open connection (a join event with no leave
	// event), or the same provider session shown by presence readbacks at
	// least the presence departure lag apart (45 s). Nothing is displaced:
	// the newest device never takes a slot from a connected one (interim
	// ruling, review 2 Q1).
	ReasonTooManyDevices      Reason = "too_many_devices"
	ReasonScheduleUnavailable Reason = "schedule_unavailable"
	ReasonProviderUnavailable Reason = "provider_unavailable"
	ReasonStorageUnavailable  Reason = "storage_unavailable"
	ReasonAdmissionExpired    Reason = "admission_expired"
	ReasonDecisionExpired     Reason = "decision_expired"
	ReasonTokenTooShort       Reason = "token_too_short"
	// ReasonPresenceUnavailable: every device slot looked busy and the
	// provider presence readback that would decide it failed. Service class:
	// it counts toward session review.
	ReasonPresenceUnavailable Reason = "presence_unavailable"
	// ReasonCheckingDevices: every device slot looks busy and the room is
	// still finding out whether the devices are connected (a readback is
	// throttled or in flight, a credential or connection is too recent for
	// a readback to decide, or presence shows a slot it cannot yet prove
	// connected: presence lists an ended connection for up to 45 s, so a
	// device closed a moment ago still looks connected; RetryAfter is then at
	// most that lag). The UI waits RetryAfter and enters again with a new
	// request id ("Checking your other devices..."); it never offers to
	// disconnect another device. Retry class with RetryAfter, like rate_limited:
	// never counts toward session review (ruling R2-M2, 2026-11-13, pending
	// founder confirmation).
	ReasonCheckingDevices Reason = "checking_devices"
	// ReasonRoomBusy: the room's gate is at its entry cap (a fail-closed
	// guard far below the storage document limit).
	ReasonRoomBusy Reason = "room_busy"
	// ReasonRateLimited: the room's request budget (shared by its allowed
	// members) is spent for the moment; retry after a short wait. Class retry:
	// it never counts toward session review (ruling 2026-11-13, pending
	// founder confirmation: only genuine service failures force review).
	ReasonRateLimited Reason = "rate_limited"
	// ReasonTurnRequired (policy): a speaker enters only during their own
	// accepted "come on air" turn (the stored stage's Turn, unexpired). A
	// queued caller, or a speaker whose turn ended, is refused.
	ReasonTurnRequired Reason = "turn_required"
	// ReasonConsentRequired (policy): a speaker enters only with a current
	// broadcast consent ("yes") on their attendee record.
	ReasonConsentRequired Reason = "consent_required"
)

var productReasons = map[Reason]Class{
	ReasonNotFound: ClassPolicy, ReasonNotBooked: ClassPolicy, ReasonAcceptanceRequired: ClassPolicy,
	ReasonAcceptancePending: ClassPolicy, ReasonNotAcceptedStarted: ClassPolicy, ReasonSuspendedForFunding: ClassPolicy,
	ReasonOpensLater: ClassPolicy, ReasonEnded: ClassPolicy, ReasonMoved: ClassPolicy, ReasonCancelled: ClassPolicy,
	ReasonRevokedMisconduct: ClassPolicy, ReasonSkipped: ClassPolicy,
	ReasonAuthorityUnavailable: ClassService,
}

var roomReasons = map[Reason]Class{
	ReasonRoleRefused: ClassPolicy, ReasonTooManyDevices: ClassPolicy,
	ReasonScheduleUnavailable: ClassService, ReasonProviderUnavailable: ClassService, ReasonStorageUnavailable: ClassService,
	ReasonAdmissionExpired: ClassService, ReasonDecisionExpired: ClassService, ReasonTokenTooShort: ClassService,
	ReasonRoomBusy: ClassService, ReasonRateLimited: ClassRetry, ReasonPresenceUnavailable: ClassService,
	ReasonCheckingDevices: ClassRetry, ReasonTurnRequired: ClassPolicy, ReasonConsentRequired: ClassPolicy,
}

// Class returns the reason's classification, or "" for an unknown reason.
func (r Reason) Class() Class {
	if c, ok := productReasons[r]; ok {
		return c
	}
	return roomReasons[r]
}

// FromProduct reports whether a product's EntryAuthority may return r.
func (r Reason) FromProduct() bool {
	_, ok := productReasons[r]
	return ok
}

// MinDecisionHorizon is the minimum time between EntryQuery.At and an
// allowing decision's ValidUntil, except in the last minute (the short
// horizon, 2026-11-13): a decision valid through the scheduled end (during
// the informal extension, through the close) is long enough even when that
// is less than MinDecisionHorizon away. A speaker decision may also end
// exactly at the end of that person's independently verified stage turn.
const MinDecisionHorizon = 60 * time.Second

// EntryQuery asks whether UserID may enter MeetingID of Product in the role.
// SpaceID is the space the CLIENT named; it is a lookup hint only and the
// authority must decide from its own records (a decision for another space is
// treated by the room as not_found). At is the room's clock.
type EntryQuery struct {
	UserID    string
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
	Role      Role
	At        time.Time
}

// EntryDecision is the authority's answer for one operation.
//
// When Allowed, DecisionID, ValidUntil, SpaceID, ContactID (the person's
// Contactus contact id in that space), Kind and MaxDevices (devices this
// person may connect at once, at least 1) are required. When not Allowed,
// Reason is required and must be one of the product reasons.
//
// ValidUntil must be at least MinDecisionHorizon after At, or reach the
// scheduled end (during the informal extension, the close) when that comes
// first. For a speaker, ValidUntil may instead equal the end of their
// accepted stage turn. The room verifies that deadline in its own records
// and caps every speaker token at the turn end. Other short decisions
// are refused as authority_unavailable.
// A product may therefore bound a person's permission at the scheduled end:
// the person still enters in the final minute, with a token that expires at
// that end, and in the last 30 s (room4meetingus.MinTokenRemaining, too short
// to join) gets the policy refusal ended. Once At is past such a bound the
// product must refuse (for example ended) rather than return an expired
// decision, which is malformed. ValidUntil also caps the entry token: no
// token issued under the decision expires after it.
type EntryDecision struct {
	Allowed    bool
	Reason     Reason
	DecisionID string
	ValidUntil time.Time
	SpaceID    coretypes.SpaceID
	ContactID  string
	Kind       ParticipantKind
	MaxDevices int
}

// EntryAuthority is the product's current-authority port (plan C1). It must
// be read-only and do all reads through tx. A returned error means the
// authority is unavailable and grants nothing.
type EntryAuthority interface {
	AuthorizeEntry(ctx context.Context, tx ReadTx, q EntryQuery) (EntryDecision, error)
}

// Subject names one scheduled occurrence: the product's meeting id (for
// CommittedMe the session id) in a space.
type Subject struct {
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
}

// Schedule is the product's current schedule of one occurrence (plan C2).
// OccurrenceRevision changes on every move or cancellation. OpensAt is when
// entry opens (CommittedMe: StartsAt minus five minutes). The room closes for
// everyone at EndsAt plus ExtensionMinutes. RosterContactIDs are Contactus
// contact ids in the occurrence's space.
//
// MaxConnections is an optional per-room cap on provider connections (the
// provider room's max_participants), for a product that needs a room smaller
// than its binding's room kind allows (AskStage: a demo show room of 6).
// Zero means the room kind's cap. It must not exceed that cap
// (schedule_unavailable otherwise). An epoch pins the value it was created
// with: a later change applies from the next epoch.
type Schedule struct {
	MeetingID          string
	OccurrenceRevision string
	OpensAt            time.Time
	StartsAt           time.Time
	EndsAt             time.Time
	ExtensionMinutes   int
	Kind               SessionKind
	SeriesID           string
	RosterContactIDs   []string
	Cancelled          bool
	MaxConnections     int
}

// ScheduleSource is the product's schedule port. Read-only, all reads through
// tx. A returned error grants nothing.
type ScheduleSource interface {
	Schedule(ctx context.Context, tx ReadTx, s Subject) (Schedule, error)
}

// AgendaPlan is the product's agenda plan of one occurrence (plan F16b; for
// CommittedMe the F18 plan: a 60 s opening, turns of
// floor((duration - 3 min) / expected members), at least 60 s, a 120 s
// closing). Durations are the product's rules; the room applies none.
//
// The room decides who speaks from it: only roster members present at the
// scheduled start (connected at StartsAt by the evidence received within the
// room's Grace) get a planned turn, in SpeakingOrder when one is saved, else
// in the deterministic shuffle seeded by the meeting id; every other roster
// member is a late joiner with LateTurnDuration. Anyone connected who is not
// on the roster (for example a mentor) is an observer: never a turn, never
// a vote, never the master seat unless listed below.
//
// PINNED (PR 79 B1, 2026-11-13): the plan MUST NOT change after StartsAt.
// The room pins a snapshot on the epoch at every entry before StartsAt
// (latest wins) and freezes it at StartsAt (the first entry or adjustment
// at or after StartsAt pins it when none exists). After the pin the live
// plan is only compared: a difference is the review reason plan_changed
// and is otherwise ignored, so a product edit never rewrites the session.
type AgendaPlan struct {
	// MeetingID must equal the subject's meeting id.
	MeetingID string
	// StartsAt / EndsAt: the scheduled window; Extension: the informal
	// extension after EndsAt (0..60 min).
	StartsAt  time.Time
	EndsAt    time.Time
	Extension time.Duration
	// Opening and Closing are the phase durations (Closing 0: no closing).
	// The room requires Opening >= its Grace (30 s), so no turn starts before
	// the population present at the start is final.
	Opening time.Duration
	Closing time.Duration
	// TurnDuration is each present member's turn; LateTurnDuration the turn
	// appended for a late joiner (0: late joiners get no turn).
	TurnDuration     time.Duration
	LateTurnDuration time.Duration
	// MinTurn: a pending turn starts only if at least MinTurn remains before
	// the closing. MaxPause: the longest a pause holds (0: the room default).
	MinTurn  time.Duration
	MaxPause time.Duration
	// Roster is the expected members as Contactus contact ids in the
	// occurrence's space (at most 256, unique).
	Roster []string
	// SpeakingOrder is the product's saved speaking order of roster contact
	// ids, or nil when none is saved. The PRODUCT owns and persists it; the
	// room only reads it and never writes it.
	SpeakingOrder []string
	// MasterEligible are the roster members who may take the meeting-master
	// seat; nil means every roster member. Only roster members may be listed.
	MasterEligible []string
	// Voters are who may request, approve or decline an early end and count
	// as voters; nil means every roster member. When set it MUST contain
	// every roster member and may only ADD listed non-roster people (for
	// example a mentor, review MA-2); otherwise the plan is
	// schedule_unavailable (PR 79 m4).
	Voters []string
	// Items are the plan's timeboxed agenda items (follow-up B1), run as
	// topics after the turns and before the closing, in this order. Optional:
	// a plan without items encodes (and hashes, room4meetingus.PlanHash)
	// exactly as before. With items a plan may have no turns (TurnDuration
	// 0). At most 100.
	Items []AgendaItem `json:",omitempty"`
}

// AgendaItem is one timeboxed agenda item of an AgendaPlan (a topic slot
// "item-" + ID).
type AgendaItem struct {
	// ID is the product's stable item id (valid id, unique in the plan), so
	// decisions, follow-ups and carry-over can be keyed by it.
	ID string
	// Title: at most 200 runes, NFC, no control characters (may be empty).
	Title string
	// OwnerID is the presenting person's contact id: empty, a roster member,
	// or a listed voter (for example the mentor).
	OwnerID string
	// Duration is the item's planned time (> 0).
	Duration time.Duration
}

// AgendaPlanSource is the product's agenda-plan port (plan F16b). Read-only,
// all reads through tx (the room's agenda transactions); a returned error
// grants nothing and the agenda is unavailable.
type AgendaPlanSource interface {
	AgendaPlan(ctx context.Context, tx ReadTx, s Subject) (AgendaPlan, error)
}
