package contract4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
)

// StageAttendeeChange is one room's stage and attendee mutation. Attendee's
// subject must equal Stage.Subject. Existing validation and authority rules
// remain unchanged; this is a write-composition boundary, not a new grant.
type StageAttendeeChange struct {
	Stage    StageChange
	Attendee AttendeeChanges
}

// RoomStageAttendeePreparer prepares both effects and their single shared sweep
// trigger. Its StageWrite Apply owns all writes and is write-only, transaction
// bound, and once/error cached across copies. Do not independently combine
// queue-owning stage/removal plans for the same epoch: duplicate queue paths
// are not composable. Standalone preparers remain available for independent use.
type RoomStageAttendeePreparer interface {
	PrepareStageAndAttendeeChangesInTx(context.Context, dal.ReadwriteTransaction, StageAttendeeChange) (StageWrite, error)
}
