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
	AdmissionJoined  AdmissionState = "joined"  // reserved: a provider connection was observed (later task)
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
// user's first admission and never changed or reused.
type ParticipantEntry struct {
	UserID           string `json:"userID" firestore:"userID"`
	Alias            string `json:"alias" firestore:"alias"`
	ContactID        string `json:"contactID" firestore:"contactID"`
	Kind             string `json:"kind" firestore:"kind"`
	FirstAdmissionID string `json:"firstAdmissionID" firestore:"firstAdmissionID"`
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
	RetiredBy    string     `json:"retiredBy,omitempty" firestore:"retiredBy,omitempty"` // not_issued | readback
}

// expiry is the instant after which no token of this entry can admit anyone:
// the later of the planned and the issued expiry.
func (cr CredentialEntry) expiry() time.Time {
	if cr.ActualExpiry != nil && cr.ActualExpiry.After(cr.PlannedExpiry) {
		return *cr.ActualExpiry
	}
	return cr.PlannedExpiry
}

// ConnectionEntry is a provider connection of one device slot. Designed now,
// written by the provider-feed task: until then the list stays empty.
type ConnectionEntry struct {
	SessionID string     `json:"sessionID" firestore:"sessionID"`
	Alias     string     `json:"alias" firestore:"alias"`
	Slot      int        `json:"slot" firestore:"slot"`
	JoinedAt  time.Time  `json:"joinedAt" firestore:"joinedAt"`
	LeftAt    *time.Time `json:"leftAt,omitempty" firestore:"leftAt,omitempty"`
}

// GateRecord is .../rooms/{id}/epochs/{e}: the serialisation point of an
// epoch. Every admission transition that allocates reads and writes it.
type GateRecord struct {
	Epoch              int                  `json:"epoch" firestore:"epoch"`
	MeetingKey         string               `json:"meetingKey" firestore:"meetingKey"`
	Product            string               `json:"product" firestore:"product"`
	SpaceID            string               `json:"spaceID" firestore:"spaceID"`
	MeetingID          string               `json:"meetingID" firestore:"meetingID"`
	OccurrenceRevision string               `json:"occurrenceRevision" firestore:"occurrenceRevision"`
	Account            string               `json:"account" firestore:"account"`
	Mode               string               `json:"mode" firestore:"mode"`
	RoomName           string               `json:"roomName" firestore:"roomName"`
	State              GateState            `json:"state" firestore:"state"`
	OpensAt            time.Time            `json:"opensAt" firestore:"opensAt"`
	StartsAt           time.Time            `json:"startsAt" firestore:"startsAt"`
	EndsAt             time.Time            `json:"endsAt" firestore:"endsAt"`
	ClosesAt           time.Time            `json:"closesAt" firestore:"closesAt"`
	Provider           ProviderRecord       `json:"provider" firestore:"provider"`
	Participants       []ParticipantEntry   `json:"participants" firestore:"participants"`
	OpenAdmissions     []OpenAdmissionEntry `json:"openAdmissions" firestore:"openAdmissions"`
	Credentials        []CredentialEntry    `json:"credentials" firestore:"credentials"`
	Connections        []ConnectionEntry    `json:"connections" firestore:"connections"`
	Seq                int                  `json:"seq" firestore:"seq"`
	CreatedAt          time.Time            `json:"createdAt" firestore:"createdAt"`
	// Counters of what every gate write moves out of the gate: retired
	// credentials (each kept as a credentialLog document) and open admissions
	// dropped after their deadline (their admission documents stay pending
	// until reconciliation).
	RetiredCount     int `json:"retiredCount" firestore:"retiredCount"`
	ExpiredOpenCount int `json:"expiredOpenCount" firestore:"expiredOpenCount"`
}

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
	CreatedAt          time.Time         `json:"createdAt" firestore:"createdAt"`
	UpdatedAt          time.Time         `json:"updatedAt" firestore:"updatedAt"`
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
