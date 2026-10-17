package facade4scrumus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
)

func TestRunTaskWorker(t *testing.T) {
	orig := runMeetingWorker
	t.Cleanup(func() { runMeetingWorker = orig })

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
		taskType  = "todo"
		taskID    = "t1"
	)

	req := TaskRequest{
		Request: facade4meetingus.Request{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			MeetingID:    meetingID,
		},
		ContactID: contactID,
		Type:      taskType,
		Task:      taskID,
	}

	setupParams := func(scrum *dbo4scrumus.Scrum) facade4meetingus.WorkerParams {
		key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)
		rec := record.NewRecordWithData(key, scrum)
		rec.SetError(nil)
		return facade4meetingus.WorkerParams{
			SpaceWorkerParams: &flowcontactus.SpaceWorkerParams{
				SpaceWorkerParams: &dal4spaceus.SpaceWorkerParams{
					Space: dbo4spaceus.SpaceEntry{ID: spaceID},
				},
			},
			Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
		}
	}

	t.Run("status_nil", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum)

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, params)
		}

		called := false
		err := runTaskWorker(context.Background(), nil, req, func(ctx context.Context, tx dal.ReadwriteTransaction, p taskWorkerParams) error {
			called = true
			assert.Nil(t, p.task)
			return nil
		})
		assert.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("type_not_found", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{},
				},
			},
		}
		params := setupParams(scrum)

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, params)
		}

		called := false
		err := runTaskWorker(context.Background(), nil, req, func(ctx context.Context, tx dal.ReadwriteTransaction, p taskWorkerParams) error {
			called = true
			assert.Nil(t, p.task)
			return nil
		})
		assert.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("task_not_found_in_list", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						taskType: dbo4scrumus.Tasks{
							{ID: "other_task"},
						},
					},
				},
			},
		}
		params := setupParams(scrum)

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, params)
		}

		called := false
		err := runTaskWorker(context.Background(), nil, req, func(ctx context.Context, tx dal.ReadwriteTransaction, p taskWorkerParams) error {
			called = true
			assert.Nil(t, p.task)
			return nil
		})
		assert.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("task_found", func(t *testing.T) {
		targetTask := &dbo4scrumus.Task{ID: taskID}
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						taskType: dbo4scrumus.Tasks{
							{ID: "other_task"},
							targetTask,
						},
					},
				},
			},
		}
		params := setupParams(scrum)

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, params)
		}

		called := false
		err := runTaskWorker(context.Background(), nil, req, func(ctx context.Context, tx dal.ReadwriteTransaction, p taskWorkerParams) error {
			called = true
			assert.Equal(t, targetTask, p.task)
			assert.Equal(t, 1, p.taskIndex)
			return nil
		})
		assert.NoError(t, err)
		assert.True(t, called)
	})
}
