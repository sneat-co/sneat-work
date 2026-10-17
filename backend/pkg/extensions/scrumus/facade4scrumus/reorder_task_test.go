package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestReorderTask(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origRunTx := runReadwriteTransaction
	origGetMeeting := getMeetingAndSpace
	t.Cleanup(func() {
		runReadwriteTransaction = origRunTx
		getMeetingAndSpace = origGetMeeting
	})

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
	)

	validReq := ReorderTaskRequest{
		TaskRequest: TaskRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
				MeetingID:    meetingID,
			},
			ContactID: contactID,
			Type:      "todo",
			Task:      "t1",
		},
		From:   0,
		To:     1,
		Len:    3,
		After:  "t2",
		Before: "t3",
	}

	key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)

	t.Run("invalid_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		err := ReorderTask(ctx, ReorderTaskRequest{})
		assert.Error(t, err)
	})

	t.Run("get_meeting_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, nil)
		}
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{}, errors.New("get meeting error")
		}
		err := ReorderTask(ctx, validReq)
		assert.EqualError(t, err, "get meeting error")
	})

	t.Run("scrum_record_not_exists", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, nil)
		}
		scrumRec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})
		scrumRec.SetError(record.ErrRecordNotFound)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		err := ReorderTask(ctx, validReq)
		assert.EqualError(t, err, "scrum record not found by ID: 2026-10-17")
	})

	t.Run("status_nil", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, nil)
		}
		scrumRec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})
		scrumRec.SetError(nil)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		err := ReorderTask(ctx, validReq)
		assert.EqualError(t, err, "status not found by member ID: c1")
	})

	t.Run("len_tasks_less_than_or_equal_from", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, nil)
		}
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		scrumRec.SetError(nil)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		err := ReorderTask(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "len(tasks) <= request.From")
	})

	t.Run("len_tasks_less_than_or_equal_to", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, nil)
		}
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1"}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		scrumRec.SetError(nil)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		err := ReorderTask(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "len(tasks) <= request.To")
	})

	t.Run("task_changed_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, nil)
		}
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "other"}, {ID: "t2"}, {ID: "t3"}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		scrumRec.SetError(nil)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		err := ReorderTask(ctx, validReq)
		assert.EqualError(t, err, "reordering on already changed list is not implemented yet")
	})

	t.Run("reorder_forward_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1"}, {ID: "t2"}, {ID: "t3"}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		scrumRec.SetError(nil)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		req := validReq
		req.From = 0
		req.To = 2
		req.Len = 3
		req.After = "t2"
		req.Before = ""
		err := ReorderTask(ctx, req)
		assert.NoError(t, err)
		assert.Equal(t, "t2", scrum.Statuses[contactID].ByType["todo"][0].ID)
		assert.Equal(t, "t3", scrum.Statuses[contactID].ByType["todo"][1].ID)
		assert.Equal(t, "t1", scrum.Statuses[contactID].ByType["todo"][2].ID)
	})

	t.Run("reorder_backward_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		runReadwriteTransaction = func(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1"}, {ID: "t2"}, {ID: "t3"}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		scrumRec.SetError(nil)
		getMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, rf facade4meetingus.RecordFactory) (facade4meetingus.WorkerParams, error) {
			return facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			}, nil
		}
		req := validReq
		req.Task = "t3"
		req.From = 2
		req.To = 0
		req.Len = 3
		req.After = ""
		req.Before = "t1"
		err := ReorderTask(ctx, req)
		assert.NoError(t, err)
		assert.Equal(t, "t3", scrum.Statuses[contactID].ByType["todo"][0].ID)
		assert.Equal(t, "t1", scrum.Statuses[contactID].ByType["todo"][1].ID)
		assert.Equal(t, "t2", scrum.Statuses[contactID].ByType["todo"][2].ID)
	})
}
