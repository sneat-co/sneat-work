// Copyright (c) 2026 Sneat.co
package contract4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
)

// AttendeeSnapshot contains existing private room facts, not entry permission.
// Revoked reports the canonical revocation record even when no attendee exists.
// Products must also respect Attendee.Removed. No new stored shape is introduced.
type AttendeeSnapshot struct {
	Attendee *Attendee
	Revoked  bool
}

// RoomAttendeeSnapshotReader composes private reads with a product's transaction.
// Separate from RoomAttendees so existing writers remain source-compatible.
// This does not authorize entry, allocate a room or call a provider.
type RoomAttendeeSnapshotReader interface {
	AttendeeInTx(context.Context, dal.ReadSession, Subject, string) (AttendeeSnapshot, error)
}
