package contract4meetingus

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// Revocation reports that an admin removed a person from a meeting for
// misconduct (spec D-310), and ONLY that: the room bans and ejects them
// through the provider, retires their credentials and refuses them from now
// on (contract C3). It is permanent for the meeting.
//
// Departure from the group, a removal vote and a funding refusal are NOT
// revocations: they are the EntryAuthority's answer to NEW entries (refuse
// from the moment the product no longer allows the person). A member who
// departs during a session is not ejected: they stay connected until they
// leave (AC pg-room-departed-during-session). Pending owner confirmation.
type Revocation struct {
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
	UserID    string
	// Reason is what the room answers the person from now on, on every path
	// (entry, entry status and room state): revoked_misconduct, or empty /
	// not_found when the product does not tell the person why. Any other
	// reason is refused (ErrInvalidRequest).
	Reason Reason
}

// RevocationReason is the reason a revocation is answered with, and whether
// a product may revoke with r at all: only the misconduct set.
func RevocationReason(r Reason) (Reason, bool) {
	switch r {
	case "", ReasonNotFound:
		return ReasonNotFound, true
	case ReasonRevokedMisconduct:
		return r, true
	}
	return "", false
}

// ScheduleChange is a move or a cancellation the product is about to commit
// for one occurrence (ScheduleChangedInTx).
type ScheduleChange struct {
	Subject
	// Revision is the occurrence revision after the change (a move); empty
	// for a cancellation.
	Revision string
	// Cancelled: the occurrence is being cancelled.
	Cancelled bool
}

// ErrRoomOpen: the occurrence's room is open (opened and not yet closed), so
// a move would re-time a live call. A move never closes or re-times an open
// room (ruling 2026-11-13, pending owner confirmation): the product refuses
// the move in its own transaction (errors.Is(err, ErrRoomOpen); a
// *RoomOpenError carries when the room closes), or commits it and calls
// ScheduleChanged, after which the new revision applies once the open epoch
// has closed normally. A cancellation is never refused.
var ErrRoomOpen = errors.New("meetingus: the room is open")

// RoomOpenError is ErrRoomOpen with the open epoch's closing deadline.
type RoomOpenError struct {
	ClosesAt time.Time
}

func (e *RoomOpenError) Error() string        { return ErrRoomOpen.Error() + " until " + e.ClosesAt.UTC().Format(time.RFC3339) }
func (e *RoomOpenError) Is(target error) bool { return target == ErrRoomOpen }

// RoomLifecycle is the room's port for the product's mutations (C3): the
// product calls it inside the transaction that changes membership or the
// schedule (the InTx forms, BEFORE any write in tx: they read first), or
// after its commit (the plain forms, which also sweep the room at once).
// Each is idempotent and safe to call for any meeting, entered or not.
type RoomLifecycle interface {
	// ScheduleChangedInTx is called in the transaction that moves or
	// cancels the occurrence, BEFORE its writes. A cancellation queues the
	// room for an immediate sweep (an open room closes, cancelled). A move
	// (a new Revision) while the room is open returns a *RoomOpenError
	// (ErrRoomOpen) and writes nothing: the product should refuse the move;
	// before the room opens, or after it closed, it queues the room.
	ScheduleChangedInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch ScheduleChange) error
	// ScheduleChanged sweeps the meeting's room now, after the change
	// committed. A cancellation closes an open room (cancelled); a move of an
	// open room is recorded as pending and applies only once the room has
	// closed normally (ended or emptied): the live call is never cut.
	ScheduleChanged(ctx context.Context, s Subject) error
	// RevokeInTx records an admin misconduct removal (see Revocation) and
	// queues the room for an immediate sweep (which bans and ejects the
	// person). A second revocation of the same person keeps the first. Never
	// call it for a departure, a removal vote or a funding refusal.
	RevokeInTx(ctx context.Context, tx dal.ReadwriteTransaction, r Revocation) error
	// Revoke records the revocation in its own transaction and sweeps the
	// room at once (best effort: a failed provider step is retried by Tick).
	Revoke(ctx context.Context, r Revocation) error
}
