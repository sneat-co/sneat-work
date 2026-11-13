package contract4meetingus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// Recording consent ports (plan F24). The room owns the consent store, the
// hash and every decision; the product only supplies what it alone knows:
// the disclosure it shows and who may ask for and control a recording.

// DisclosureSubject is what a recording-consent disclosure is for: the room's
// meeting and the series whose consent stream it governs (Schedule.SeriesID,
// or the meeting id for a meeting without a series).
type DisclosureSubject struct {
	Subject
	SeriesID string
}

// ConsentDisclosure is the product's CURRENT recording-consent disclosure of
// a series: the wording it shows and the facts the wording states.
//
//   - WordingID names the wording ([A-Za-z0-9._:-], 1..64), for CommittedMe
//     "cm-recording-consent-v1-draft".
//   - Locales are the languages the wording exists in (BCP 47, lower case
//     after the room's normalisation, at most 16): the room offers exactly
//     these and hashes each one separately.
//   - Version increases on EVERY change of the wording, a locale's text, the
//     kind or a fact, and is never reused: a product that cannot guarantee
//     that must not bind this port. A version lower than one already shown
//     makes every consent stale (fail closed).
//   - Kind is the session kind the wording is for; it must equal the
//     schedule's kind.
//   - Facts are the values the wording states (company, moderators,
//     privacyEmail, groupName, approver, missedMembersCanWatch, oneToOne for
//     CommittedMe): keys [A-Za-z0-9_] (1..64, at most 32 keys), values a
//     string (at most 1024 bytes of UTF-8), a bool, or an integer within
//     plus or minus 2^53-1. Anything else is an invalid disclosure: the room
//     offers no consent and records nothing.
//   - TextDigests (optional, RECOMMENDED) maps each locale to the product's
//     digest of the wording text it renders there: 64 lower-case hex
//     characters, e.g. the SHA-256 of the rendered template. The room
//     hashes it with the locale, so a text edit changes what a consent
//     names even when a version bump is forgotten. When given it must name
//     every locale. Without it the hash covers the wording id, not the text:
//     the version rule above is then the product's whole obligation.
type ConsentDisclosure struct {
	WordingID   string
	Locales     []string
	Version     int
	Kind        SessionKind
	Facts       map[string]any
	TextDigests map[string]string
}

// DisclosureSource is the product's disclosure port. Read-only, all reads
// through tx (the room's consent transactions). A returned error means no
// consent can be asked for, given or counted: the room fails closed.
type DisclosureSource interface {
	CurrentDisclosure(ctx context.Context, tx ReadTx, s DisclosureSubject) (ConsentDisclosure, error)
}

// RecordingQuery asks the product who may ask for a recording and who may
// start and stop one. The room fills it for an authorised viewer.
type RecordingQuery struct {
	Subject  Subject
	SeriesID string
	// SessionKind is the schedule's kind.
	SessionKind SessionKind
	UserID      string
	ContactID   string
	Kind        ParticipantKind
	// Connected: the viewer has a live connection in the room now.
	Connected bool
}

// RecordingRights is the product's answer. CanRequest: the viewer may ask
// the others to agree to recording (series or this call). CanControl: the
// viewer may start and stop recording (once everyone agreed; F25).
type RecordingRights struct {
	CanRequest bool
	CanControl bool
}

// RecordingPolicy is the product's recording-rights port. Read-only, all
// reads through tx. An error grants nothing.
type RecordingPolicy interface {
	RecordingRights(ctx context.Context, tx ReadTx, q RecordingQuery) (RecordingRights, error)
}

// SessionMember is one person of a session's roster for the per-member
// consent status (follow-up A6): an expected member of the session, or its
// mentor. ContactID is the Contactus contact id in the space; UserID is the
// person's user id (their consent stream is keyed by it); Kind is member or
// mentor.
type SessionMember struct {
	ContactID string
	UserID    string
	Kind      ParticipantKind
}

// SessionRosterSource is the product's port of a session's expected members
// and its mentor (follow-up A6). Read-only, all reads through tx. The room
// lists only these people, each as "agreed" or "not agreed" for the call,
// and only when the product binding allows it (ConsentMemberStatusVisible).
// An error grants nothing: the list is unavailable.
type SessionRosterSource interface {
	SessionRoster(ctx context.Context, tx ReadTx, s Subject) ([]SessionMember, error)
}

// PeerOrMentorRights is the founder's rule of 2026-11-12, for a product to
// use in its RecordingPolicy: in a peer group any connected member, in a
// mentor-led group the connected mentor, may ask for and control recording.
func PeerOrMentorRights(q RecordingQuery, mentorLed bool) RecordingRights {
	ok := q.Connected && (mentorLed && q.Kind == KindMentor || !mentorLed && q.Kind == KindMember)
	return RecordingRights{CanRequest: ok, CanControl: ok}
}

// ConsentWithdrawal is a system withdrawal of a person's recording consent
// for a series because their membership ended (cause membership_ended, the
// only withdrawal not made by the person).
type ConsentWithdrawal struct {
	Product  coretypes.ExtID
	SpaceID  coretypes.SpaceID
	SeriesID string
	UserID   string
	// RequestID identifies the withdrawal ([A-Za-z0-9_-], 16..64): a retry
	// with the same id replays.
	RequestID string
}

// ConsentWithdrawer is the room's membership-end port, for the product's
// membership code (plan r4 b-2).
type ConsentWithdrawer interface {
	// WithdrawInTx appends the withdrawal through the caller's transaction,
	// so the membership change and the withdrawal commit together. Call it
	// BEFORE any write in tx: it reads the person's stream (reads before
	// writes). On a contention error the caller's transaction is retried
	// like any other.
	WithdrawInTx(ctx context.Context, tx dal.ReadwriteTransaction, w ConsentWithdrawal) error
	// Withdraw runs the withdrawal in its own transaction, retrying on
	// contention. An error wraps consent4meetingus.ErrBlockingNotPersisted:
	// the caller must retry with the same RequestID.
	Withdraw(ctx context.Context, w ConsentWithdrawal) error
}
