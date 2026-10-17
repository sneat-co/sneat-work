package facade4scrumus

import (
	"context"
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
)

var (
	runReadwriteTransaction = facade.RunReadwriteTransaction
	getMeetingAndSpace      = facade4meetingus.GetMeetingAndSpace
)

// ReorderTask reorders tasks
func ReorderTask(ctx facade.ContextWithUser, request ReorderTaskRequest) (err error) {
	if err = request.Validate(); err != nil {
		return
	}

	userCtx := ctx.User()
	return runReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		var params facade4meetingus.WorkerParams
		if params, err = getMeetingAndSpace(ctx, tx, userCtx, request.SpaceID, request.MeetingID, MeetingRecordFactory{}); err != nil {
			return
		}
		if !params.Meeting.Record.Exists() {
			err = errors.New("scrum record not found by ID: " + request.MeetingID)
			return
		}
		scrum := params.Meeting.Record.Data().(*dbo4scrumus.Scrum)
		status := scrum.Statuses[request.ContactID]
		if status == nil {
			err = errors.New("status not found by member ID: " + request.ContactID)
			return
		}
		tasks := status.ByType[request.Type]
		if len(tasks) <= request.From {
			return fmt.Errorf("len(tasks) <= request.From: %d < %d", len(tasks), request.From)
		}
		if len(tasks) <= request.To {
			return fmt.Errorf("len(tasks) <= request.To: %d < %d", len(tasks), request.To)
		}
		task := tasks[request.From]
		if task.ID == request.Task && len(tasks) == request.Len {
			if request.To > request.From {
				for i := request.From; i < request.To; i++ {
					tasks[i] = tasks[i+1]
				}
				tasks[request.To] = task
			} else if request.To < request.From {
				for i := request.From; i > request.To; i-- {
					tasks[i] = tasks[i-1]
				}
				tasks[request.To] = task
			}
		} else {
			return errors.New("reordering on already changed list is not implemented yet")
		}

		return tx.Update(ctx, params.Meeting.Key, []update.Update{
			update.ByFieldName("v", dal.Increment(1)),
			update.ByFieldName(fmt.Sprintf("statuses.%s.byType.%s", request.ContactID, request.Type), tasks),
		})
	})
}
