package facade4scrumus

import (
	"context"
	"fmt"
	"math/rand"
	"strconv"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
)

var (
	randInt31n                = rand.Int31n
	updateLastScrumIDIfNeeded = UpdateLastScrumIDIfNeeded
)

var addTaskInTransaction = func(
	ctx context.Context,
	uid string,
	tx dal.ReadwriteTransaction,
	request AddTaskRequest,
	params facade4meetingus.WorkerParams,
) (response *AddTaskResponse, err error) {
	contactusSpace := params.SpaceModuleEntry
	params.Meeting.Record.SetError(nil)
	scrum := params.Meeting.Record.Data().(*dbo4scrumus.Scrum)

	scrumUpdates := make([]update.Update, 0, 6)

	status := scrum.GetOrCreateStatus(request.ContactID)
	//status.Member.Title = ""
	if contactBrief, ok := contactusSpace.Data.Contacts[request.ContactID]; ok {
		status.Member.ID = request.ContactID
		status.Member.Title = contactBrief.Title
	} else {
		err = fmt.Errorf("unknown contact: %s", request.ContactID)
		return
	}

	var tasks []*dbo4scrumus.Task
	if tasks = status.ByType[request.Type]; tasks == nil {
		tasks = make([]*dbo4scrumus.Task, 0, 1)
	} else {
		// Make sure duplicate calls are discarded
		for _, task := range tasks {
			if task.ID != "" && task.ID == request.Task || task.ID == "" && request.Task == "" && task.Title == request.Title {
				return
			}
		}
	}

	for request.Task == "" {
		randomID := strconv.Itoa(int(randInt31n(9999)))
		for _, task := range tasks {
			if task.ID == randomID {
				continue
			}
		}
		request.Task = randomID
	}

	// Determine whether the scrum meeting document already exists with a fresh,
	// authoritative read. We can not rely on params.Meeting.Record.Exists() here:
	// GetMeetingAndSpace materialises the roster in-memory for a not-yet-started
	// meeting, and a record fetched via GetMulti can report Exists()==true for a
	// document that does not actually exist — which then makes the update branch
	// below issue a firestore Update on a missing doc ("no entity to update").
	//
	// This read must happen before any write in the transaction (firestore forbids
	// reads after writes), hence it precedes UpdateLastScrumIDIfNeeded.
	scrumExists, err := meetingExists(ctx, tx, params.Meeting.Key)
	if err != nil {
		return nil, err
	}

	if err = updateLastScrumIDIfNeeded(ctx, tx, params); err != nil {
		return nil, err
	}

	tasks = append(tasks, &dbo4scrumus.Task{ID: request.Task, Title: request.Title})

	if scrumExists {
		scrumUpdates = append(scrumUpdates,
			update.ByFieldName("v", dal.Increment(1)),
			update.ByFieldName(
				fmt.Sprintf("statuses.%s.byType.%s", request.ContactID, request.Type),
				tasks,
			),
			update.ByFieldName(
				fmt.Sprintf("statuses.%s.member", request.ContactID),
				status.Member,
			),
		)
		if request.Type == "risk" {
			scrumUpdates = append(scrumUpdates, update.ByFieldName("risksCount", dal.Increment(1)))
		}
		if request.Type == "qna" {
			scrumUpdates = append(scrumUpdates, update.ByFieldName("questionsCount", dal.Increment(1)))
		}
		if err = tx.Update(ctx, params.Meeting.Key, scrumUpdates); err != nil {
			return nil, fmt.Errorf("failed to update scrum record: %v", err)
		}
	} else {
		if request.Type == "risk" {
			scrum.RisksCount = 1
		}
		if status.ByType == nil {
			status.ByType = make(dbo4scrumus.TasksByType, 1)
		}
		status.ByType[request.Type] = tasks
		if err = scrum.Validate(); err != nil {
			return nil, err
		}
		scrumRecord := record.NewRecordWithData(params.Meeting.Key, scrum)
		if err = tx.Set(ctx, scrumRecord); err != nil {
			return nil, fmt.Errorf("failed to update scrum record: %v", err)
		}
	}

	return &AddTaskResponse{Created: time.Now()}, nil
}

// AddTask adds task
func AddTask(ctx facade.ContextWithUser, request AddTaskRequest) (response *AddTaskResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}

	err = runScrumWorker(ctx, ctx.User(), request.Request,
		func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) (err error) {
			if err := tx.GetMulti(ctx, []record.Record{params.SpaceModuleEntry.Record, params.Meeting.Record}); err != nil {
				return err
			}
			response, err = addTaskInTransaction(ctx, params.UserID(), tx, request, params)
			return err
		},
	)
	return
}
