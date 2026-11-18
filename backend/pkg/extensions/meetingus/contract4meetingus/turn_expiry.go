package contract4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"time"
)

// TurnExpiryPlan prepares all product cleanup in the supplied transaction.
// CleanupPending reports unresolved product cleanup after the safety write;
// it is not a durable retry target or a claim that cleanup completed.
type TurnExpiryPlan struct {
	Write          StageWrite
	CleanupPending bool
}

// TurnExpiryPreparer is an optional trusted product port. It revalidates the
// exact expired stage and owning product identity in tx, then returns a
// write-only plan for all product effects. Never start a nested transaction
// or call a provider. The plan must not write the epoch gate or sweep queue:
// the lifecycle transaction owns those writes. Clearing Turn with the ordinary
// stage preparer does not enqueue a second trigger. The result removes only the expired turn and its caller
// from OnAir, preserving Prompt and unrelated entries, and advances Rev once.
// Stage is a detached expected snapshot, not a grant of caller authority.
type TurnExpiryPreparer interface {
	PrepareTurnExpiryInTx(context.Context, dal.ReadwriteTransaction, Subject, Stage, time.Time) (TurnExpiryPlan, error)
}
