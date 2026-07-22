package facade4scrumus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/strongo/validation"
)

// task completion is modelled as moving a task between the member's "todo" and
// "done" task arrays (there is no per-task boolean flag). These are the two task
// types involved in a completion toggle.
const (
	taskTypeTodo = "todo"
	taskTypeDone = "done"
)

var _ facade.Request = (*SetTaskCompletionRequest)(nil)

// SetTaskCompletionRequest marks a member's task complete/incomplete by moving it
// between the "todo" and "done" task arrays. Task is the task id; the caller does
// not need to know which array the task currently lives in.
type SetTaskCompletionRequest struct {
	SetCompletionTaskRequest
	IsCompleted bool `json:"isCompleted"`
}

// SetCompletionTaskRequest is a TaskRequest whose Type is not caller-supplied:
// completion always moves between "todo" and "done", so we skip the Type check.
type SetCompletionTaskRequest struct {
	TaskRequest
}

// Validate validates the request (Type is intentionally not required here — see
// SetCompletionTaskRequest).
func (v *SetTaskCompletionRequest) Validate() error {
	if v.ContactID == "" {
		return validation.NewErrRecordIsMissingRequiredField("contactID")
	}
	if v.Task == "" {
		return validation.NewErrRecordIsMissingRequiredField("task")
	}
	return v.Request.Validate()
}

// SetTaskCompletion moves a member's task between the "todo" and "done" arrays.
//
// The move is persisted as two whole-array field updates on the statuses map
// (statuses.{member}.byType.todo and statuses.{member}.byType.done). We never
// address individual array elements by positional field path — firestore array
// index paths are brittle under concurrent edits — the whole (small) task arrays
// are rewritten instead.
func SetTaskCompletion(ctx facade.ContextWithUser, request SetTaskCompletionRequest) (err error) {
	if err = request.Validate(); err != nil {
		return
	}

	srcType, dstType := taskTypeTodo, taskTypeDone
	if !request.IsCompleted {
		srcType, dstType = taskTypeDone, taskTypeTodo
	}

	return runScrumWorker(ctx, ctx.User(), request.Request,
		func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) (err error) {
			scrum := params.Meeting.Record.Data().(*dbo4scrumus.Scrum)

			status := scrum.Statuses[request.ContactID]
			if status == nil {
				return nil // nothing to move
			}

			srcTasks := status.ByType[srcType]
			var (
				moved     *dbo4scrumus.Task
				remaining = make([]*dbo4scrumus.Task, 0, len(srcTasks))
			)
			for _, task := range srcTasks {
				if task.ID == request.Task {
					moved = task
					continue
				}
				remaining = append(remaining, task)
			}
			if moved == nil {
				return nil // idempotent: task not in the source array
			}

			dstTasks := append(status.ByType[dstType], moved)

			if err = dbo4scrumus.ValidateTasks(remaining); err != nil {
				return err
			}
			if err = dbo4scrumus.ValidateTasks(dstTasks); err != nil {
				return err
			}

			var srcValue interface{} = remaining
			if len(remaining) == 0 {
				srcValue = update.DeleteField
			}

			updates := []update.Update{
				update.ByFieldName("v", dal.Increment(1)),
				update.ByFieldName(fmt.Sprintf("statuses.%s.byType.%s", request.ContactID, srcType), srcValue),
				update.ByFieldName(fmt.Sprintf("statuses.%s.byType.%s", request.ContactID, dstType), dstTasks),
			}
			return tx.Update(ctx, params.Meeting.Key, updates)
		})
}
