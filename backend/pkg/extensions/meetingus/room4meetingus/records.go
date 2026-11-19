package room4meetingus

import (
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// AdmissionState is the state of one admission (one entry request in one epoch).
type AdmissionState string

const (
	AdmissionPending AdmissionState = "pending" // tx1 accepted; nothing allocated at the provider for this person yet
	AdmissionMinting AdmissionState = "minting" // tx2 reserved a device slot and a credential entry; token being minted
	AdmissionHeld    AdmissionState = "held"    // reserved for the recording stop-before-admit hold (later task)
	AdmissionMinted  AdmissionState = "minted"  // tx3 revealed the credential
	AdmissionJoined  AdmissionState = "joined"  // the provider feed observed a connection with this credential
	AdmissionExpired AdmissionState = "expired" // a deadline passed before the credential could be revealed
	AdmissionRevoked AdmissionState = "revoked" // authority or schedule changed before the reveal
	AdmissionRefused AdmissionState = "refused" // a room policy (device limit) refused it
	AdmissionFailed  AdmissionState = "failed_service"
)

// AttemptState is the state of an entry intent (plan R4 b-5).
type AttemptState string

const (
	AttemptReceived       AttemptState = "received"
	AttemptAdmitted       AttemptState = "admitted"
	AttemptRefusedPolicy  AttemptState = "refused_policy"
	AttemptRefusedService AttemptState = "refused_service"
	// AttemptRefusedRetry: refused with a retry-class reason (the room's
	// request budget was spent). Terminal for the request; never counts toward
	// session review (the attempt is also stored with ReviewExcluded).
	AttemptRefusedRetry AttemptState = "refused_retry"
)

// GateState is the lifecycle state of an epoch. Only open is set by this task;
// the lifecycle task sets closing and closed.
type GateState string

const (
	GateOpen    GateState = "open"
	GateClosing GateState = "closing"
	GateClosed  GateState = "closed"
)

// ProviderState is the state of the epoch's provider room.
type ProviderState string

const (
	ProviderNone     ProviderState = "none"     // never ensured, or the last ensure was definitely not applied
	ProviderCreating ProviderState = "creating" // claimed by one entrant until ClaimUntil
	ProviderReady    ProviderState = "ready"
	ProviderUnknown  ProviderState = "unknown" // the last ensure had an unknown outcome: re-ensure under the SAME name
	ProviderFailed   ProviderState = "failed"  // a different/unsafe room exists under the name: the epoch is unusable
)

// RoomRecord is spaces/{s}/ext/meetingus/rooms/{product~meetingID}.
type RoomRecord struct {
	Product      string    `json:"product" firestore:"product"`
	SpaceID      string    `json:"spaceID" firestore:"spaceID"`
	MeetingID    string    `json:"meetingID" firestore:"meetingID"`
	MeetingKey   string    `json:"meetingKey" firestore:"meetingKey"`
	CurrentEpoch int       `json:"currentEpoch" firestore:"currentEpoch"`
	CreatedAt    time.Time `json:"createdAt" firestore:"createdAt"`
	// Stage (AskStage sheet C, owner decision 7) is set only through
	// c.RoomStage, which CommittedMe never calls; absent (left out) otherwise.
	// A new epoch carries it over (enter.go).
	Stage *c.Stage `json:"stage,omitempty" firestore:"stage,omitempty"`
}

// ProviderRecord is the gate's provider room state.
type ProviderRecord struct {
	State      ProviderState `json:"state" firestore:"state"`
	ClaimID    string        `json:"claimID,omitempty" firestore:"claimID,omitempty"`
	ClaimUntil time.Time     `json:"claimUntil" firestore:"claimUntil"`
	URL        string        `json:"url,omitempty" firestore:"url,omitempty"`
	Attempts   int           `json:"attempts" firestore:"attempts"`
	UpdatedAt  time.Time     `json:"updatedAt" firestore:"updatedAt"`
}

// ParticipantEntry maps a user to their alias in this epoch. Written on the
// user's first admission (tx2) and never removed or reused; the alias never
// changes. Pending marks an entry no revealed credential has confirmed yet;
// the first reveal (tx3) clears it and sets Kind to that admission's kind,
// and every later reveal of another kind sets CurrentKind.
type ParticipantEntry struct {
	UserID           string `json:"userID" firestore:"userID"`
	Alias            string `json:"alias" firestore:"alias"`
	ContactID        string `json:"contactID" firestore:"contactID"`
	Kind             string `json:"kind" firestore:"kind"`
	FirstAdmissionID string `json:"firstAdmissionID" firestore:"firstAdmissionID"`
	// CurrentKind is the kind of the person's latest admission when it
	// differs from Kind (the first admission's kind, which the feed's
	// first-join facts keep reading); empty while they are the same. A
	// viewer who re-enters as a speaker for an accepted turn is judged
	// (broadcast gate, on-air layout) by it: see currentKind.
	CurrentKind string `json:"currentKind,omitempty" firestore:"currentKind,omitempty"`
	// Pending: written by tx2 before any credential of the person was
	// revealed. A pending person is not admitted: never on air, never past
	// the broadcast gate, not counted by AdmittedPeople. Entries written
	// before the field existed read as revealed (false).
	Pending bool `json:"pending,omitempty" firestore:"pending,omitempty"`
}

// currentKind is the kind of the person's latest admission.
func (pe ParticipantEntry) currentKind() c.ParticipantKind {
	if pe.CurrentKind != "" {
		return c.ParticipantKind(pe.CurrentKind)
	}
	return c.ParticipantKind(pe.Kind)
}

// OpenAdmissionEntry is a pending (or, later, held) admission with no credential yet.
type OpenAdmissionEntry struct {
	AdmissionID string    `json:"admissionID" firestore:"admissionID"`
	UserID      string    `json:"userID" firestore:"userID"`
	Deadline    time.Time `json:"deadline" firestore:"deadline"`
}

// CredentialEntry is one entry of the credential ledger: a device-slot token
// that may exist. It counts (for slots and, later, the recording safety set)
// until RetiredAt is set (plan R4.1 ruling 1).
type CredentialEntry struct {
	AdmissionID   string    `json:"admissionID" firestore:"admissionID"`
	UserID        string    `json:"userID" firestore:"userID"`
	Alias         string    `json:"alias" firestore:"alias"`
	Slot          int       `json:"slot" firestore:"slot"`
	PlannedAt     time.Time `json:"plannedAt" firestore:"plannedAt"`
	PlannedExpiry time.Time `json:"plannedExpiry" firestore:"plannedExpiry"`
	// ActualExpiry is the expiry the provider actually issued (read from the
	// token at tx3); unset while unknown. Retirement keys on the later of the two.
	ActualExpiry *time.Time `json:"actualExpiry,omitempty" firestore:"actualExpiry,omitempty"`
	RetiredAt    *time.Time `json:"retiredAt,omitempty" firestore:"retiredAt,omitempty"`
	RetiredBy    string     `json:"retiredBy,omitempty" firestore:"retiredBy,omitempty"` // not_issued | readback | leave
	// SupersededAt: the instant of the presence readback on which the slot was
	// given to a newer credential of the same person (one readback that did
	// not show the slot; ruling R2-M1). A superseded credential no longer
	// holds the slot for allocation, but it is NOT retired: it stays in the
	// recording safety set until retirement is confirmed.
	SupersededAt *time.Time `json:"supersededAt,omitempty" firestore:"supersededAt,omitempty"`
	// ViewOnly: the credential is a view-only token (c.KindViewer). A kind
	// switch is judged by it too, so an unrevealed credential of the other
	// polarity never holds slot 1 against the person.
	ViewOnly bool `json:"viewOnly,omitempty" firestore:"viewOnly,omitempty"`
	// Replaces: a kind switch took slot 1 for this credential at once
	// (GateRecord.kindSwitch). Its reveal supersedes every other active
	// credential of the person, of either polarity: with one device per
	// person they all carry slot 1's provider user id, which the provider
	// lets connect only once, so none of them can still hold a device the
	// new one does not displace.
	Replaces bool `json:"replaces,omitempty" firestore:"replaces,omitempty"`
}

// active: an unretired credential that still holds its slot (not superseded).
func (cr CredentialEntry) active() bool { return cr.RetiredAt == nil && cr.SupersededAt == nil }

// expiry is the instant after which no token of this entry can admit anyone:
// the later of the planned and the issued expiry.
func (cr CredentialEntry) expiry() time.Time {
	if cr.ActualExpiry != nil && cr.ActualExpiry.After(cr.PlannedExpiry) {
		return *cr.ActualExpiry
	}
	return cr.PlannedExpiry
}

// ConnectionEntry is the gate's open-connection marker of one device slot of
// an alias. Markers are DERIVED from the alias's connections document
// (ConnectionsRecord.Markers) every time that document changes, so they never
// depend on the order events arrive in: one marker per slot with an open
// session (the earliest such session), and an Unresolved one for a slot
// whose sessions overflowed the document. The gate holds what entry and
// credential retirement need, never the history. LeftAt is never set.
type ConnectionEntry struct {
	SessionID string     `json:"sessionID" firestore:"sessionID"`
	Alias     string     `json:"alias" firestore:"alias"`
	Slot      int        `json:"slot" firestore:"slot"`
	JoinedAt  time.Time  `json:"joinedAt" firestore:"joinedAt"`
	LeftAt    *time.Time `json:"leftAt,omitempty" firestore:"leftAt,omitempty"`
	// Unresolved: the slot had sessions beyond MaxSessionsPerAlias, whose
	// leaves are not tracked; only a provider readback clears it.
	Unresolved bool `json:"unresolved,omitempty" firestore:"unresolved,omitempty"`
}

// SessionFact is everything the signed provider events say about one
// provider session (one device connection) of an alias. Times are provider
// times; the *ReceivedAt fields are when the evidence first reached us.
// Merging is order independent: the range (earliest and latest) of every
// reported instant and slot, and the earliest receipt of each; a range wider
// than the tolerance is a conflict (Conflict).
type SessionFact struct {
	SessionID string `json:"sessionID" firestore:"sessionID"`
	Slot      int    `json:"slot" firestore:"slot"`                           // lowest slot reported
	SlotMax   int    `json:"slotMax,omitempty" firestore:"slotMax,omitempty"` // highest slot reported
	// JoinAt / JoinAtMax: the earliest and latest reported join instant.
	JoinAt         *time.Time `json:"joinAt,omitempty" firestore:"joinAt,omitempty"`
	JoinAtMax      *time.Time `json:"joinAtMax,omitempty" firestore:"joinAtMax,omitempty"`
	JoinReceivedAt *time.Time `json:"joinReceivedAt,omitempty" firestore:"joinReceivedAt,omitempty"`
	// LeaveAt / LeaveAtMin: the latest and earliest reported leave instant.
	LeaveAt         *time.Time `json:"leaveAt,omitempty" firestore:"leaveAt,omitempty"`
	LeaveAtMin      *time.Time `json:"leaveAtMin,omitempty" firestore:"leaveAtMin,omitempty"`
	LeaveReceivedAt *time.Time `json:"leaveReceivedAt,omitempty" firestore:"leaveReceivedAt,omitempty"`
	// DurationUnknown: a leave without a reported duration (its end is the
	// event time, which needs reconciliation before it decides anything).
	DurationUnknown bool `json:"durationUnknown,omitempty" firestore:"durationUnknown,omitempty"`
	// Unattributed: a join no credential of the slot can explain (none, or
	// one retired as not issued). It is never attendance.
	Unattributed bool `json:"unattributed,omitempty" firestore:"unattributed,omitempty"`
	Joins        int  `json:"joins" firestore:"joins"`
	Leaves       int  `json:"leaves" firestore:"leaves"`
}

// Open reports a session with a known join and no leave.
func (s SessionFact) Open() bool { return s.JoinAt != nil && s.LeaveAt == nil }

// Conflict reports disagreeing evidence: two slots, or join or leave reports
// further apart than the tolerance (whatever order they arrived in).
func (s SessionFact) Conflict() bool {
	return (s.SlotMax != 0 && s.SlotMax != s.Slot) || spread(s.JoinAt, s.JoinAtMax) || spread(s.LeaveAtMin, s.LeaveAt)
}

// SlotTime is an instant of one device slot.
type SlotTime struct {
	Slot int       `json:"slot" firestore:"slot"`
	At   time.Time `json:"at" firestore:"at"`
}

// SlotCode is a contradiction code of one device slot at an instant.
type SlotCode struct {
	Slot int       `json:"slot" firestore:"slot"`
	Code string    `json:"code" firestore:"code"`
	At   time.Time `json:"at" firestore:"at"`
}

// Supersession records that the slot was given to a newer credential on the
// readback taken At: every session of the slot that joined at or before
// Through (At less F) belongs to the devices it superseded.
type Supersession struct {
	Slot    int       `json:"slot" firestore:"slot"`
	At      time.Time `json:"at" firestore:"at"`
	Through time.Time `json:"through" firestore:"through"`
}

// ReadbackFact is the latest provider presence readback applied to the
// alias: At is the instant before the call, Shown the slots it showed connected.
type ReadbackFact struct {
	At    time.Time `json:"at" firestore:"at"`
	Shown []int     `json:"shown" firestore:"shown"`
}

// ConnectionsRecord is .../epochs/{e}/connections/{alias}: the connection
// history of one alias in one epoch, one SessionFact per provider session,
// sorted by session id. It holds at most MaxSessionsPerAlias sessions; events
// of further sessions are counted in OverflowEvents and make the facts
// incomplete (see feed4meetingus README).
type ConnectionsRecord struct {
	Epoch          int           `json:"epoch" firestore:"epoch"`
	Alias          string        `json:"alias" firestore:"alias"`
	Sessions       []SessionFact `json:"sessions" firestore:"sessions"`
	OverflowEvents int           `json:"overflowEvents,omitempty" firestore:"overflowEvents,omitempty"`
	// OverflowJoins: per slot, the latest join instant reported for a session
	// beyond MaxSessionsPerAlias (its leave cannot be matched).
	OverflowJoins []SlotTime `json:"overflowJoins,omitempty" firestore:"overflowJoins,omitempty"`
	// Omitted: per slot, the instant of the first readback of the current run
	// of readbacks that did not show the slot (removed when one shows it).
	Omitted []SlotTime `json:"omitted,omitempty" firestore:"omitted,omitempty"`
	// Absent: per slot, an instant through which every session of the slot
	// has ended, CONFIRMED by two readbacks at least ConfirmInterval apart
	// that both left the slot out (the first one's instant less F; ruling
	// R2-M1). One readback never sets it.
	Absent []SlotTime `json:"absent,omitempty" firestore:"absent,omitempty"`
	// Confirmed: per slot, the first readback instant of the confirmation
	// behind Absent (Absent plus F). A device of the slot that joined at or
	// before Absent and is connected after Confirmed contradicts it
	// (retired_live; ruling R3-m1).
	Confirmed []SlotTime `json:"confirmed,omitempty" firestore:"confirmed,omitempty"`
	// Readback: the latest presence readback applied to this alias.
	Readback *ReadbackFact `json:"readback,omitempty" firestore:"readback,omitempty"`
	// Supersessions: the slots given to a newer credential on one readback,
	// while a superseded credential of it is unretired (ruling R3-m2); at
	// most MaxSupersessionsPerAlias, beyond that the last one widens.
	Supersessions []Supersession `json:"supersessions,omitempty" firestore:"supersessions,omitempty"`
	// Reappeared: per slot, the latest readback that showed a device of a
	// superseded credential still connected (it joined before the supersession).
	Reappeared []SlotTime `json:"reappeared,omitempty" firestore:"reappeared,omitempty"`
	// RetiredShown: per slot, the latest readback that showed a device the
	// slot's confirmed absence covers (it joined at or before Absent).
	RetiredShown []SlotTime `json:"retiredShown,omitempty" firestore:"retiredShown,omitempty"`
	// CleanRun: the readbacks since the latest one that showed a device of
	// Reappeared or RetiredShown (at most 16, the latest kept).
	CleanRun []time.Time `json:"cleanRun,omitempty" firestore:"cleanRun,omitempty"`
	// Cleared: the earlier of the latest two clean readbacks at least
	// ConfirmInterval apart. Every contradiction before it is resolved: two
	// readbacks after it showed only allowed devices (ruling R3-m2).
	Cleared *time.Time `json:"cleared,omitempty" firestore:"cleared,omitempty"`
	// Contradicted keeps (latest instant per code and slot) every
	// superseded_live or retired_live contradiction that was unresolved when a
	// change (a newer confirmed absence, a dropped supersession) made it
	// underivable from its sources: it stays live until Cleared passes its
	// instant (carry-over m2), so it clears only through Cleared.
	Contradicted []SlotCode `json:"contradicted,omitempty" firestore:"contradicted,omitempty"`
	// Anomalies is the sorted set of anomaly codes (AnomalyJoinAfterClose,
	// AnomalyJoinUnrevealed, AnomalyJoinUnattributed, and AnomalySupersededLive
	// or AnomalyRetiredLive once the fact that showed it is dropped or
	// superseded by a newer confirmation); any anomaly makes the facts incomplete.
	Anomalies []string `json:"anomalies,omitempty" firestore:"anomalies,omitempty"`
}

// GateRecord is .../rooms/{id}/epochs/{e}: the serialisation point of an
// epoch. Every admission transition that allocates reads and writes it.
type GateRecord struct {
	Epoch              int    `json:"epoch" firestore:"epoch"`
	MeetingKey         string `json:"meetingKey" firestore:"meetingKey"`
	Product            string `json:"product" firestore:"product"`
	SpaceID            string `json:"spaceID" firestore:"spaceID"`
	MeetingID          string `json:"meetingID" firestore:"meetingID"`
	OccurrenceRevision string `json:"occurrenceRevision" firestore:"occurrenceRevision"`
	// PendingRevision: the occurrence moved while this epoch was open. The
	// epoch keeps its own times until it closes normally; the new revision
	// then opens a new epoch (review M4, pending owner confirmation).
	// Informational only (State, audit): no decision reads it; the rollover
	// reads the schedule's current revision.
	PendingRevision string    `json:"pendingRevision,omitempty" firestore:"pendingRevision,omitempty"`
	Account         string    `json:"account" firestore:"account"`
	Mode            string    `json:"mode" firestore:"mode"`
	RoomName        string    `json:"roomName" firestore:"roomName"`
	State           GateState `json:"state" firestore:"state"`
	OpensAt         time.Time `json:"opensAt" firestore:"opensAt"`
	StartsAt        time.Time `json:"startsAt" firestore:"startsAt"`
	EndsAt          time.Time `json:"endsAt" firestore:"endsAt"`
	ClosesAt        time.Time `json:"closesAt" firestore:"closesAt"`
	// MaxConnections is the epoch's per-room cap, pinned from the schedule
	// (c.Schedule.MaxConnections) when the epoch was created; zero is the
	// binding's room kind cap. See roomProfile.
	MaxConnections int                  `json:"maxConnections,omitempty" firestore:"maxConnections,omitempty"`
	Provider       ProviderRecord       `json:"provider" firestore:"provider"`
	Participants   []ParticipantEntry   `json:"participants" firestore:"participants"`
	OpenAdmissions []OpenAdmissionEntry `json:"openAdmissions" firestore:"openAdmissions"`
	Credentials    []CredentialEntry    `json:"credentials" firestore:"credentials"`
	Connections    []ConnectionEntry    `json:"connections" firestore:"connections"`
	// Shown: per participant slot the latest readback applied showed, the
	// provider session it showed, and whether a leave event for that session
	// was recorded (such a listing never confirms the slot).
	Shown []ShownSlot `json:"shown,omitempty" firestore:"shown,omitempty"`
	// Challenges: per person, when their first checking_devices answer of
	// the current attempt sequence was given (review 3 D1). A shown slot is
	// confirmed for too_many_devices only by a readback at least
	// PresenceDepartureLag after it (the device was connected after the
	// person pressed Join elsewhere). Dropped on an admission of the person
	// and ChallengeTTL after it was set; at most one per participant.
	Challenges []DeviceChallenge `json:"challenges,omitempty" firestore:"challenges,omitempty"`
	Seq        int               `json:"seq" firestore:"seq"`
	CreatedAt  time.Time         `json:"createdAt" firestore:"createdAt"`
	// Counters of what every gate write moves out of the gate: retired
	// credentials (each kept as a credentialLog document) and open admissions
	// dropped after their deadline (their admission documents stay pending
	// until reconciliation).
	RetiredCount     int `json:"retiredCount" firestore:"retiredCount"`
	ExpiredOpenCount int `json:"expiredOpenCount" firestore:"expiredOpenCount"`
	// LiveSuperseded: the sorted aliases with an unresolved superseded_live
	// or retired_live contradiction: a device the room took for gone is shown
	// connected, so the person may have more live devices than allowed.
	// Derived from the connections documents (UnresolvedLive); an alias
	// leaves the set once a later confirmation (a leave, or two readbacks)
	// shows those devices gone (ruling R3-m2). RecordingUnsafe.
	LiveSuperseded []string `json:"liveSuperseded,omitempty" firestore:"liveSuperseded,omitempty"`
	// AgendaPlan is the product's agenda plan pinned for this epoch (PR 79
	// B1): written by every entry that commits before StartsAt (latest
	// wins) and frozen from StartsAt; nil until a pin (see PinnedPlan).
	AgendaPlan *PinnedPlan `json:"agendaPlan,omitempty" firestore:"agendaPlan,omitempty"`

	// Lifecycle (F11). CloseReason, ClosingAt and ClosedAt are set by the
	// transitions open -> closing -> closed (see lifecycle.go); a closed
	// epoch is never entered again.
	CloseReason CloseReason `json:"closeReason,omitempty" firestore:"closeReason,omitempty"`
	ClosingAt   *time.Time  `json:"closingAt,omitempty" firestore:"closingAt,omitempty"`
	ClosedAt    *time.Time  `json:"closedAt,omitempty" firestore:"closedAt,omitempty"`
	// Cleanup is the provider side of a closing epoch (eject, delete, readback).
	Cleanup *CleanupRecord `json:"cleanup,omitempty" firestore:"cleanup,omitempty"`
	// EmptySince is the first of the run of presence readbacks taken from
	// EndsAt on that showed nobody in the room (the extension's emptiness
	// rule); a readback that shows anyone clears it.
	EmptySince *time.Time `json:"emptySince,omitempty" firestore:"emptySince,omitempty"`
	// Ejections are the revoked participants of this epoch (C3) and how far
	// their removal from the provider room has got.
	Ejections []EjectionEntry `json:"ejections,omitempty" firestore:"ejections,omitempty"`
	// Events are the epoch's lifecycle facts, in order: opened, closing,
	// closed, and one revoked per revoked participant.
	Events []LifecycleEvent `json:"events,omitempty" firestore:"events,omitempty"`
}

// CloseReason is why an epoch closed.
type CloseReason string

const (
	CloseEnded          CloseReason = "ended"           // the deadline EndsAt + extension passed
	CloseEmptied        CloseReason = "emptied"         // everyone left during the extension (confirmed by readbacks)
	CloseCancelled      CloseReason = "cancelled"       // the product cancelled the occurrence
	CloseMoved          CloseReason = "moved"           // the product moved the occurrence (new revision)
	CloseProviderFailed CloseReason = "provider_failed" // the provider room under the epoch's name is unusable
)

// Lifecycle event types.
const (
	EventOpened  = "opened"  // the epoch was created by its first admitted entry
	EventClosing = "closing" // new entries stop; the provider room is being ejected and deleted
	EventClosed  = "closed"  // the provider room is confirmed gone and every credential retired
	EventRevoked = "revoked" // the product revoked a participant (C3)
)

// LifecycleEvent is one lifecycle fact of an epoch.
type LifecycleEvent struct {
	Type   string    `json:"type" firestore:"type"`
	Reason string    `json:"reason,omitempty" firestore:"reason,omitempty"`
	UserID string    `json:"userID,omitempty" firestore:"userID,omitempty"`
	At     time.Time `json:"at" firestore:"at"`
}

// CleanupRecord is the provider cleanup of a closing epoch.
type CleanupRecord struct {
	Attempts int       `json:"attempts" firestore:"attempts"`
	NextAt   time.Time `json:"nextAt" firestore:"nextAt"`
	// Ejected: the sessions a readback showed were ejected (best effort).
	Ejected int `json:"ejected,omitempty" firestore:"ejected,omitempty"`
	// LastFailure is the provider error kind of the last failed attempt.
	LastFailure string `json:"lastFailure,omitempty" firestore:"lastFailure,omitempty"`
	// GoneAt: when a readback first found no provider room; later sweeps
	// of the close (credential retirement in batches) make no provider call.
	GoneAt *time.Time `json:"goneAt,omitempty" firestore:"goneAt,omitempty"`
}

// EjectionEntry is one revoked participant of an epoch: banned from the
// provider room (every device slot of the alias) and confirmed gone by a
// readback taken after the ban.
type EjectionEntry struct {
	UserID    string     `json:"userID" firestore:"userID"`
	Alias     string     `json:"alias" firestore:"alias"`
	Reason    c.Reason   `json:"reason" firestore:"reason"`
	RevokedAt time.Time  `json:"revokedAt" firestore:"revokedAt"`
	BannedAt  *time.Time `json:"bannedAt,omitempty" firestore:"bannedAt,omitempty"`
	// IdleAt: the provider answered the ban with "no call in progress"
	// (404). A ban is then NOT recorded (Daily, 2026-11-13: the banned user
	// joined normally afterwards), so the person is watched: banned as soon
	// as a readback shows them, confirmed once their credentials can no
	// longer be used and a readback leaves them out.
	IdleAt      *time.Time `json:"idleAt,omitempty" firestore:"idleAt,omitempty"`
	ConfirmedAt *time.Time `json:"confirmedAt,omitempty" firestore:"confirmedAt,omitempty"`
	Attempts    int        `json:"attempts" firestore:"attempts"`
	NextAt      time.Time  `json:"nextAt" firestore:"nextAt"`
}

// RevocationRecord is spaces/{s}/ext/meetingus/rooms/{id}/revocations/{userID}:
// the product revoked the person's right to be in the session (C3). It
// survives epochs; every entry transaction reads it.
type RevocationRecord struct {
	UserID    string    `json:"userID" firestore:"userID"`
	Reason    c.Reason  `json:"reason" firestore:"reason"`
	RevokedAt time.Time `json:"revokedAt" firestore:"revokedAt"`
}

// AttendeeRecord is spaces/{s}/ext/meetingus/rooms/{id}/attendees/{userID}:
// the person's removal and broadcast consent (AskStage sheet C). Created only
// when there is something to record; written field by field afterwards. A
// CommittedMe room never has one.
type AttendeeRecord = c.Attendee

// ShownSlot is one slot a presence readback showed connected (GateRecord.Shown).
type ShownSlot struct {
	Alias     string    `json:"alias" firestore:"alias"`
	Slot      int       `json:"slot" firestore:"slot"`
	SessionID string    `json:"sessionID" firestore:"sessionID"`
	At        time.Time `json:"at" firestore:"at"` // the readback
	// Left: a leave event for the session is recorded.
	Left bool `json:"left,omitempty" firestore:"left,omitempty"`
}

// DeviceChallenge is a person's open device check (GateRecord.Challenges).
type DeviceChallenge struct {
	UserID string    `json:"userID" firestore:"userID"`
	At     time.Time `json:"at" firestore:"at"`
}

// SweepRecord is ext/meetingus/roomSweeps/{digest(product, space, meeting,
// epoch)}: an epoch with lifecycle work due at DueAt (Tick's work queue).
// Due is the fixed-width DueAt plus "~" plus the id, for one ordered field.
type SweepRecord struct {
	Product   string    `json:"product" firestore:"product"`
	SpaceID   string    `json:"spaceID" firestore:"spaceID"`
	MeetingID string    `json:"meetingID" firestore:"meetingID"`
	Epoch     int       `json:"epoch" firestore:"epoch"`
	DueAt     time.Time `json:"dueAt" firestore:"dueAt"`
	Due       string    `json:"due" firestore:"due"`
	// Attempts counts consecutive failed sweeps of the row (reset by a
	// successful one); past MaxSweepAttempts the row is parked.
	Attempts int `json:"attempts,omitempty" firestore:"attempts,omitempty"`
	// LastError is the class of the last failure ("sweep_failed", "invalid", "unbound").
	LastError string `json:"lastError,omitempty" firestore:"lastError,omitempty"`
	// ParkedAt is set on a parked row (ext/meetingus/roomSweepsParked).
	ParkedAt *time.Time `json:"parkedAt,omitempty" firestore:"parkedAt,omitempty"`
}

// RecordingUnsafe reports a room where some person may now have more
// devices connected than the room knows of (an unresolved superseded_live or
// retired_live): the recording interlock must treat the room as unsafe to
// record until it is resolved.
func (g GateRecord) RecordingUnsafe() bool { return len(g.LiveSuperseded) > 0 }

// AdmissionRecord is .../epochs/{e}/admissions/{id}. The id equals the
// attempt id, so one request has at most one admission.
type AdmissionRecord struct {
	ID                 string            `json:"id" firestore:"id"`
	UserID             string            `json:"userID" firestore:"userID"`
	Epoch              int               `json:"epoch" firestore:"epoch"`
	State              AdmissionState    `json:"state" firestore:"state"`
	Reason             c.Reason          `json:"reason,omitempty" firestore:"reason,omitempty"`
	DecisionID         string            `json:"decisionID" firestore:"decisionID"`
	DecisionValidUntil time.Time         `json:"decisionValidUntil" firestore:"decisionValidUntil"`
	ContactID          string            `json:"contactID" firestore:"contactID"`
	Kind               c.ParticipantKind `json:"kind" firestore:"kind"`
	MaxDevices         int               `json:"maxDevices" firestore:"maxDevices"`
	OccurrenceRevision string            `json:"occurrenceRevision" firestore:"occurrenceRevision"`
	Deadline           time.Time         `json:"deadline" firestore:"deadline"`
	Alias              string            `json:"alias,omitempty" firestore:"alias,omitempty"`
	Slot               int               `json:"slot,omitempty" firestore:"slot,omitempty"`
	NotBefore          time.Time         `json:"notBefore" firestore:"notBefore"`
	PlannedExpiry      time.Time         `json:"plannedExpiry" firestore:"plannedExpiry"`
	ActualExpiry       *time.Time        `json:"actualExpiry,omitempty" firestore:"actualExpiry,omitempty"`
	// JoinedAt is the earliest provider join instant observed for this
	// admission's credential (set with state joined by the provider feed).
	JoinedAt  *time.Time `json:"joinedAt,omitempty" firestore:"joinedAt,omitempty"`
	CreatedAt time.Time  `json:"createdAt" firestore:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt" firestore:"updatedAt"`
}

// AttemptRecord is ext/meetingus/entryAttempts/{userID~requestID}: the intent
// written before any authority or provider call (plan R4 b-5). It lives under
// a neutral path keyed by the user, never under the space the client named,
// and names the room it is for. Its State only moves from received to one
// terminal state (admitted, refused_policy, refused_service), enforced inside
// the transactions that read it.
type AttemptRecord struct {
	UserID      string       `json:"userID" firestore:"userID"`
	Product     string       `json:"product" firestore:"product"`
	SpaceID     string       `json:"spaceID" firestore:"spaceID"`
	MeetingID   string       `json:"meetingID" firestore:"meetingID"`
	Role        c.Role       `json:"role" firestore:"role"`
	State       AttemptState `json:"state" firestore:"state"`
	Reason      c.Reason     `json:"reason,omitempty" firestore:"reason,omitempty"`
	Class       c.Class      `json:"class,omitempty" firestore:"class,omitempty"`
	Epoch       int          `json:"epoch,omitempty" firestore:"epoch,omitempty"`
	AdmissionID string       `json:"admissionID,omitempty" firestore:"admissionID,omitempty"`
	OpensAt     *time.Time   `json:"opensAt,omitempty" firestore:"opensAt,omitempty"`
	// ReviewExcluded marks an intent that never counts toward session review:
	// a person the product authority refused with a policy reason before
	// anything was allocated (a non-member, completed as refused_policy), or a
	// retry-class refusal (refused_retry: the room's request budget was spent).
	ReviewExcluded bool      `json:"reviewExcluded,omitempty" firestore:"reviewExcluded,omitempty"`
	ReceivedAt     time.Time `json:"receivedAt" firestore:"receivedAt"`
	UpdatedAt      time.Time `json:"updatedAt" firestore:"updatedAt"`
}

func (a AttemptRecord) terminal() bool { return a.State != AttemptReceived }

func (a AttemptRecord) location() Location {
	return Location{Product: coretypes.ExtID(a.Product), SpaceID: coretypes.SpaceID(a.SpaceID), MeetingID: a.MeetingID}
}

// LocatorRecord is ext/meetingus/roomLocators/{digest(account, mode, room)}:
// the trusted route from a provider room name back to its room and epoch.
type LocatorRecord struct {
	Account   string    `json:"account" firestore:"account"`
	Mode      string    `json:"mode" firestore:"mode"`
	RoomName  string    `json:"roomName" firestore:"roomName"`
	Product   string    `json:"product" firestore:"product"`
	SpaceID   string    `json:"spaceID" firestore:"spaceID"`
	MeetingID string    `json:"meetingID" firestore:"meetingID"`
	Epoch     int       `json:"epoch" firestore:"epoch"`
	CreatedAt time.Time `json:"createdAt" firestore:"createdAt"`
}
