package contract4meetingus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// Revocation reports that a person lost the right to be in a meeting's room
// (left or was removed from the group, a funding refusal, misconduct): the
// room retires their credentials, ejects them through the provider and
// refuses them from now on (contract C3). It is permanent for the meeting.
type Revocation struct {
	Product   coretypes.ExtID
	SpaceID   coretypes.SpaceID
	MeetingID string
	UserID    string
	// Reason is what the room answers the person from now on, on every path
	// (entry, entry status and room state): a product policy reason other
	// than the timing ones (opens_later, ended, moved, cancelled). Empty is
	// not_found (the room does not say why).
	Reason Reason
}

// RevocationReason is the reason a revocation is answered with, and whether
// a product may revoke with r at all.
func RevocationReason(r Reason) (Reason, bool) {
	switch {
	case r == "":
		return ReasonNotFound, true
	case !r.FromProduct() || r.Class() != ClassPolicy:
		return "", false
	}
	switch r {
	case ReasonOpensLater, ReasonEnded, ReasonMoved, ReasonCancelled:
		return "", false
	}
	return r, true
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
	// RevokeInTx records the revocation and queues the room for an immediate
	// sweep (which bans and ejects the person). A second revocation of the
	// same person keeps the first.
	RevokeInTx(ctx context.Context, tx dal.ReadwriteTransaction, r Revocation) error
	// Revoke records the revocation in its own transaction and sweeps the
	// room at once (best effort: a failed provider step is retried by Tick).
	Revoke(ctx context.Context, r Revocation) error
}
