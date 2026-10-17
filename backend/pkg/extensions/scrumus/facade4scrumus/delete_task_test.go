package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestDeleteTask(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origRunTaskWorker := runTaskWorker
	t.Cleanup(func() { runTaskWorker = origRunTaskWorker })

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
	)

	validReq := DeleteTaskRequest{
		Request: facade4meetingus.Request{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			MeetingID:    meetingID,
		},
		ContactID: contactID,
		Type:      "todo",
		Task:      "t1",
	}

	key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)
	rec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})

	t.Run("invalid_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		err := DeleteTask(ctx, DeleteTaskRequest{})
		assert.Error(t, err)
	})

	t.Run("task_nil", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, nil, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task: nil,
			})
		}
		err := DeleteTask(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("task_not_found_in_tasks_slice", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, nil, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  &dbo4scrumus.Task{ID: "t1"},
				tasks: dbo4scrumus.Tasks{{ID: "other"}},
			})
		}
		err := DeleteTask(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("delete_last_task_update_delete_field", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  &dbo4scrumus.Task{ID: "t1"},
				tasks: dbo4scrumus.Tasks{{ID: "t1"}},
			})
		}
		err := DeleteTask(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("validate_tasks_fails", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, nil, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task: &dbo4scrumus.Task{ID: "t1"},
				// Remaining task has empty ID/Title, causing ValidateTasks to fail
				tasks: dbo4scrumus.Tasks{{ID: "t1"}, {ID: "", Title: ""}},
			})
		}
		err := DeleteTask(ctx, validReq)
		assert.Error(t, err)
	})

	t.Run("delete_risk_task_updates_risk_count", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		req := validReq
		req.Type = "risk"

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  &dbo4scrumus.Task{ID: "t1"},
				tasks: dbo4scrumus.Tasks{{ID: "t1"}, {ID: "t2", Title: "Valid"}},
			})
		}
		err := DeleteTask(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("delete_qna_task_updates_qna_count", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("update err"))

		req := validReq
		req.Type = "qna"

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  &dbo4scrumus.Task{ID: "t1"},
				tasks: dbo4scrumus.Tasks{{ID: "t1"}, {ID: "t2", Title: "Valid"}},
			})
		}
		err := DeleteTask(ctx, req)
		assert.EqualError(t, err, "update err")
	})
}
