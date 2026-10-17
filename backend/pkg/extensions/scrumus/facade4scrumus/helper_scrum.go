package facade4scrumus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dal4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
)

type worker = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) (err error)

var runMeetingWorker = facade4meetingus.RunMeetingWorker

func runScrumWorker(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker worker) error {
	return runMeetingWorker(ctx, userCtx, request, MeetingRecordFactory{}, worker)
}

// meetingExists reports whether the scrum meeting document at the given key
// actually exists, using an authoritative single-record read (tx.Get), which
// reliably sets a not-found error on the probe record. This is used instead of
// relying on a record's Exists() state carried over from a GetMulti, which the
// firestore adapter can report as existing for a materialised-but-unsaved meeting.
var meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
	probe := record.NewRecordWithData(key, new(dbo4scrumus.Scrum))
	if err := tx.Get(ctx, probe); err != nil {
		if record.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return probe.Exists(), nil
}

var getScrumSpace = dal4scrumus.GetScrumSpace

// UpdateLastScrumIDIfNeeded updates scrum if needed
func UpdateLastScrumIDIfNeeded(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	params facade4meetingus.WorkerParams,
) (err error) {

	scrumSpaceUpdates := make([]update.Update, 0, 1)
	scrumID := params.Meeting.GetID()
	scrum := params.Meeting.Record.Data().(*dbo4scrumus.Scrum)

	var scrumSpace dal4scrumus.ScrumSpaceEntry
	scrumSpace, err = getScrumSpace(ctx, tx, params.Space.ID)
	if err != nil && !record.IsNotFound(err) {
		return
	}

	if lastScrum := scrumSpace.Data.Last; lastScrum != nil && lastScrum.ID != "" && lastScrum.ID < scrumID {
		if scrum.ScrumIDs == nil {
			scrum.ScrumIDs = &dbo4scrumus.ScrumIDs{}
		}
		scrum.ScrumIDs.Prev = lastScrum.ID
		prevScrumKey := dbo4meetingus.NewMeetingKey(params.Space.ID, const4srumus.ExtensionID, lastScrum.ID)
		prevScrum := new(dbo4scrumus.Scrum)
		prevScrumRecord := record.NewRecordWithData(prevScrumKey, prevScrum)
		if err = tx.Get(ctx, prevScrumRecord); err != nil {
			return
		}
		if prevScrum.ScrumIDs == nil || prevScrum.ScrumIDs.Next == "" {
			if err = prevScrum.Validate(); err != nil {
				return
			}
			prevScrumUpdates := []update.Update{update.ByFieldName("scrumIds.next", scrumID)}
			if err = tx.Update(ctx, prevScrumKey, prevScrumUpdates); err != nil {
				return
			}
		}
	}
	if scrumSpace.Data.Last == nil || scrumSpace.Data.Last.ID < scrumID {
		scrumSpace.Data.Last = &dbo4spaceus.SpaceMeetingInfo{
			ID:       scrumID,
			Stage:    "planning",
			Started:  scrum.Started,
			Finished: scrum.Finished,
		}
		scrumSpaceUpdates = append(scrumSpaceUpdates, update.ByFieldName("last", scrumSpace.Data.Last))
	}
	if len(scrumSpaceUpdates) > 0 {
		if err = scrumSpace.Data.Validate(); err != nil {
			return
		}
		if scrumSpace.Record.Exists() {
			if err = tx.Update(ctx, scrumSpace.Key, scrumSpaceUpdates); err != nil {
				return fmt.Errorf("failed to update scrum team record: %w", err)
			}
		} else if err = tx.Insert(ctx, scrumSpace.Record); err != nil {
			return fmt.Errorf("failed to insert new scrum team record")
		}
	}
	return
}
