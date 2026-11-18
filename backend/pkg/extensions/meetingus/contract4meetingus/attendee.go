package contract4meetingus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
)

// Attendee record bounds and values (AskStage storage sheet C, backstage
// docs/askstage/STORAGE_SHEETS.md, Appendix C; owner approval 2026-11-15).
const (
	// MaxConsentLog is the most entries ConsentLog holds. When a change
	// would make it longer, the FIRST entry and the newest
	// MaxConsentLog-1 are kept: entries are dropped from the middle, and a
	// change is never refused for it (owner, 2026-11-15: "UX always takes
	// preference over not doing something").
	MaxConsentLog = 10
	// ConsentPurposeBroadcast is the purpose of a broadcast consent, the
	// only purpose so far (Consents.Broadcast).
	ConsentPurposeBroadcast = "broadcast"
)

// ConsentAnswer is a person's answer to a consent request.
type ConsentAnswer string

const (
	// ConsentYes: the person agreed. Stored.
	ConsentYes ConsentAnswer = "yes"
	// ConsentWithdrawn: the person withdrew an earlier yes. Stored.
	ConsentWithdrawn ConsentAnswer = "withdrawn"
	// ConsentDeclined: the person said no to the request. Accepted and
	// NEVER stored (sheet C: "Saying no to broadcast consent: nothing is
	// stored in the room"); the product notes it on its own records.
	ConsentDeclined ConsentAnswer = "declined"
)

// Attendee is one person's record in a room:
// spaces/{space}/ext/meetingus/rooms/{product~meetingID}/attendees/{userID}
// (the key names the person). It exists only once there is something to
// record; every field is optional and left out when empty. It is written
// only by RoomAttendees, which CommittedMe never calls.
type Attendee struct {
	// Removed: the person was removed from this meeting's room. It mirrors
	// the room's revocation document (rooms/{id}/revocations/{userID}),
	// which stays what entry enforces: At and Reason are the revocation's
	// (RevokedAt and Reason, the existing RevocationReason values), By is
	// who removed them. The first removal is kept.
	Removed    *AttendeeRemoval  `json:"removed,omitempty" firestore:"removed,omitempty"`
	Consents   *AttendeeConsents `json:"consents,omitempty" firestore:"consents,omitempty"`
	ConsentLog []ConsentLogEntry `json:"consentLog,omitempty" firestore:"consentLog,omitempty"`
}

// AttendeeRemoval is Attendee.Removed.
type AttendeeRemoval struct {
	At     time.Time `json:"at" firestore:"at"`
	By     string    `json:"by" firestore:"by"`
	Reason Reason    `json:"reason" firestore:"reason"`
}

// AttendeeConsents holds the person's current answer per purpose.
type AttendeeConsents struct {
	Broadcast *Consent `json:"broadcast,omitempty" firestore:"broadcast,omitempty"`
}

// Consent is the current answer to one purpose: ConsentYes or
// ConsentWithdrawn, when it was given and the wording shown (an id such as
// "broadcast-v1").
type Consent struct {
	Answer  ConsentAnswer `json:"answer" firestore:"answer"`
	At      time.Time     `json:"at" firestore:"at"`
	Wording string        `json:"wording" firestore:"wording"`
}

// ConsentLogEntry is one stored consent change.
type ConsentLogEntry struct {
	Purpose string        `json:"purpose" firestore:"purpose"`
	Answer  ConsentAnswer `json:"answer" firestore:"answer"`
	At      time.Time     `json:"at" firestore:"at"`
	Wording string        `json:"wording" firestore:"wording"`
}

// Removal removes UserID from the meeting's room, by By (the product's
// decision, sheet C3). Reason is a RevocationReason value:
// revoked_misconduct, or empty / not_found to not say why.
type Removal struct {
	Subject
	UserID string
	By     string
	Reason Reason
}

// ConsentChange is UserID's answer to the broadcast consent request shown
// with Wording. Every answer is accepted: ConsentDeclined, a withdrawal of a
// consent never given, and the stored answer sent again (same answer and
// wording) store nothing; any other answer replaces Consents.Broadcast and
// is appended to ConsentLog. A removed person's change is accepted too.
type ConsentChange struct {
	Subject
	UserID  string
	Answer  ConsentAnswer
	Wording string
}

// AttendeeChanges combines changes for one person in one room. At least one
// change is required; when both are present their Subject and UserID must match.
// It changes no stored shape and does not grant caller authority.
type AttendeeChanges struct {
	Consent *ConsentChange
	Removal *Removal
}

// AttendeeWrite is a prepared attendee change: the record as read, the record
// after the change, and the writes that store it.
type AttendeeWrite struct {
	// Stored is the record as read; nil when the person has none.
	Stored *Attendee
	// Attendee is the record after the change; nil when there is still none.
	Attendee *Attendee
	apply    func(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// NewAttendeeWrite is for the room implementation (and fakes): apply may be
// nil when there is nothing to write.
func NewAttendeeWrite(stored, after *Attendee, apply func(ctx context.Context, tx dal.ReadwriteTransaction) error) AttendeeWrite {
	return AttendeeWrite{Stored: stored, Attendee: after, apply: apply}
}

// Changed reports whether Apply writes anything.
func (w AttendeeWrite) Changed() bool { return w.apply != nil }

// Apply writes the change through tx. Call it after every read of tx.
func (w AttendeeWrite) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if w.apply == nil {
		return nil
	}
	return w.apply(ctx, tx)
}

// RoomAttendees is the product's port to the room's attendee records.
//
// Atomicity with what they accompany (sheet C, Appendix T): the Prepare
// methods only READ through tx; the product applies the returned
// AttendeeWrite after all its other reads, so the change commits with the
// rest of its step:
//   - Offer to call in: PrepareConsentInTx, then any accompanying writes;
//   - A combined attendee/stage change: prepare, then the room stage change
//     (RoomStage.SetStageInTx reads and writes the room), then Apply;
//   - T11 remove: PrepareRemovalInTx, then the stage change taking the person
//     off air, then Apply. Apply also writes the revocation document and
//     queues the room's sweep exactly as RoomLifecycle.RevokeInTx does, so a
//     removal needs no separate RevokeInTx (whose read could not follow the
//     stage write).
//
// When an opted-in turn-expiry stage change also owns a queue trigger, use
// RoomStageAttendeePreparer instead: independent whole-queue writers for the
// same epoch cannot be applied in one transaction.
type RoomAttendees interface {
	// PrepareAttendeeChangesInTx prepares one attendee write from one snapshot.
	// Use this for consent and removal of the same person in one transaction.
	// Separate preparations for an absent attendee fail closed on duplicate creation.
	PrepareAttendeeChangesInTx(ctx context.Context, tx dal.ReadwriteTransaction, changes AttendeeChanges) (AttendeeWrite, error)
	// PrepareRemovalInTx reads the room, the person's revocation and their
	// attendee record through tx, and writes nothing. Apply then writes, for
	// whichever is missing: the revocation (as RevokeInTx: a first
	// revocation is kept, the room's current epoch is queued due now) and
	// Attendee.Removed (field-level; the record is created when absent).
	PrepareRemovalInTx(ctx context.Context, tx dal.ReadwriteTransaction, r Removal) (AttendeeWrite, error)
	// Remove is PrepareRemovalInTx and Apply in their own transaction, then
	// a sweep of the room at once (best effort, as Revoke).
	Remove(ctx context.Context, r Removal) (Attendee, error)
	// PrepareConsentInTx reads the person's attendee record through tx and
	// writes nothing. Apply then writes Consents.Broadcast and ConsentLog
	// (field-level; the record is created when absent) when the change is
	// one to store (see ConsentChange).
	PrepareConsentInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch ConsentChange) (AttendeeWrite, error)
	// SetConsent is PrepareConsentInTx and Apply in their own transaction.
	// It returns the stored record (nil when there is none).
	SetConsent(ctx context.Context, ch ConsentChange) (*Attendee, error)
	// Attendee reads the person's record: nil when there is none.
	Attendee(ctx context.Context, s Subject, userID string) (*Attendee, error)
}

// RoomAttendeeReader reads the current owning consent and removal evidence in
// the product's supplied transaction. An absent attendee returns nil.
type RoomAttendeeReader interface {
	ReadAttendeeInTx(context.Context, dal.ReadSession, Subject, string) (*Attendee, error)
}
