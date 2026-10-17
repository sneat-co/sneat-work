package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestFastSliceRemove(t *testing.T) {
	s := []string{"a", "b", "c"}
	s = fastSliceRemove(s, 1)
	assert.Equal(t, 2, len(s))
	assert.Equal(t, []string{"a", "c"}, s)
}

func TestThumbUp(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origRunTaskWorker := runTaskWorker
	t.Cleanup(func() { runTaskWorker = origRunTaskWorker })

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
		userID    = "u1"
	)

	validReq := ThumbUpRequest{
		TaskRequest: TaskRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
				MeetingID:    meetingID,
			},
			ContactID: contactID,
			Type:      "todo",
			Task:      "t1",
		},
		Value: true,
	}

	key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)
	rec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})

	t.Run("invalid_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		err := ThumbUp(ctx, ThumbUpRequest{})
		assert.Error(t, err)
	})

	t.Run("tx_get_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("tx get err"))

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
			})
		}
		err := ThumbUp(ctx, validReq)
		assert.EqualError(t, err, "tx get err")
	})

	t.Run("user_not_a_member_of_team", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		// No contacts with UserID == "u1"
		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
			})
		}
		err := ThumbUp(ctx, validReq)
		assert.EqualError(t, err, "not a members of team")
	})

	t.Run("task_nil", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		spaceParams.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
			contactID: {WithUserID: dbmodels.WithUserID{UserID: userID}},
		}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task: nil,
			})
		}
		err := ThumbUp(ctx, validReq)
		assert.EqualError(t, err, "task not found by ID: t1")
	})

	t.Run("thumbup_true_already_present", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		spaceParams.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
			contactID: {WithUserID: dbmodels.WithUserID{UserID: userID}},
		}

		task := &dbo4scrumus.Task{ID: "t1", ThumbUps: []string{contactID}}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  task,
				tasks: dbo4scrumus.Tasks{task},
			})
		}
		err := ThumbUp(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("thumbup_true_add_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		spaceParams.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
			contactID: {WithUserID: dbmodels.WithUserID{UserID: userID}},
		}

		task := &dbo4scrumus.Task{ID: "t1"}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  task,
				tasks: dbo4scrumus.Tasks{task},
			})
		}
		err := ThumbUp(ctx, validReq)
		assert.NoError(t, err)
		assert.Contains(t, task.ThumbUps, contactID)
	})

	t.Run("thumbup_false_not_found", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		spaceParams.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
			contactID: {WithUserID: dbmodels.WithUserID{UserID: userID}},
		}

		task := &dbo4scrumus.Task{ID: "t1", ThumbUps: []string{"other"}}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  task,
				tasks: dbo4scrumus.Tasks{task},
			})
		}
		req := validReq
		req.Value = false
		err := ThumbUp(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("thumbup_false_remove_to_empty", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		spaceParams.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
			contactID: {WithUserID: dbmodels.WithUserID{UserID: userID}},
		}

		task := &dbo4scrumus.Task{ID: "t1", ThumbUps: []string{contactID}}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  task,
				tasks: dbo4scrumus.Tasks{task},
			})
		}
		req := validReq
		req.Value = false
		err := ThumbUp(ctx, req)
		assert.NoError(t, err)
		assert.Nil(t, task.ThumbUps)
	})

	t.Run("thumbup_false_remove_remaining_not_empty", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), userID)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		spaceParams.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
			contactID: {WithUserID: dbmodels.WithUserID{UserID: userID}},
		}

		task := &dbo4scrumus.Task{ID: "t1", ThumbUps: []string{"other", contactID}}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					SpaceWorkerParams: spaceParams,
					Meeting:           facade4meetingus.NewWorkerMeeting(key, rec),
				},
				task:  task,
				tasks: dbo4scrumus.Tasks{task},
			})
		}
		req := validReq
		req.Value = false
		err := ThumbUp(ctx, req)
		assert.NoError(t, err)
		assert.Equal(t, []string{"other"}, task.ThumbUps)
	})
}
