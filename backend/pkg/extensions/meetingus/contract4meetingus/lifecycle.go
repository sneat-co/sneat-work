package contract4meetingus

import (
	"context"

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

// RoomLifecycle is the room's port for the product's mutations (C3): the
// product calls it inside the transaction that changes membership or the
// schedule (the InTx forms, BEFORE any write in tx: they read first), or
// after its commit (the plain forms, which also sweep the room at once).
// Each is idempotent and safe to call for any meeting, entered or not.
type RoomLifecycle interface {
	// ScheduleChangedInTx queues the meeting's room for an immediate sweep:
	// a cancelled occurrence closes it (cancelled), a moved one (a new
	// occurrence revision) closes it (moved).
	ScheduleChangedInTx(ctx context.Context, tx dal.ReadwriteTransaction, s Subject) error
	// ScheduleChanged sweeps the meeting's room now, after the change committed.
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
