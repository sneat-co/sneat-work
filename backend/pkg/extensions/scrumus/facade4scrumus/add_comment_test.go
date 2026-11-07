package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/stretchr/testify/assert"
	"github.com/strongo/strongoapp/person"
	"go.uber.org/mock/gomock"
)

func TestAddCommentRequest_Validate(t *testing.T) {
	req := AddCommentRequest{
		Message: "",
	}
	assert.Error(t, req.Validate())

	req = AddCommentRequest{
		Message: "Hello",
		TaskRequest: TaskRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
				MeetingID:    "m1",
			},
			ContactID: "c1",
			Type:      "todo",
			Task:      "t1",
		},
	}
	assert.NoError(t, req.Validate())
}

func TestAddComment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origGetUser := getUser
	origRunTaskWorker := runTaskWorker
	t.Cleanup(func() {
		getUser = origGetUser
		runTaskWorker = origRunTaskWorker
	})

	baseReq := AddCommentRequest{
		Message: "test message",
		TaskRequest: TaskRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
				MeetingID:    "m1",
			},
			ContactID: "c1",
			Type:      "todo",
			Task:      "t1",
		},
	}

	t.Run("bad_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		_, err := AddComment(ctx, AddCommentRequest{})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "facade4retrospectus bad request")
	})

	t.Run("no_sneat_db", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
			return nil, errors.New("sneat db error")
		}), "u1")
		_, err := AddComment(ctx, baseReq)
		assert.EqualError(t, err, "sneat db error")
	})

	t.Run("get_user_error", func(t *testing.T) {
		mockBackend := mock_dal.NewMockBackend(ctrl)
		mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("memory", "0")).AnyTimes()
		ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(mockBackend)), "u1")

		getUser = func(ctx context.Context, tx dal.ReadSession, user dbo4userus.UserEntry) error {
			return errors.New("get user error")
		}

		_, err := AddComment(ctx, baseReq)
		assert.EqualError(t, err, "get user error")
	})

	t.Run("run_task_worker_task_nil", func(t *testing.T) {
		mockBackend := mock_dal.NewMockBackend(ctrl)
		mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("memory", "0")).AnyTimes()
		ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(mockBackend)), "u1")

		getUser = func(ctx context.Context, tx dal.ReadSession, user dbo4userus.UserEntry) error {
			user.Data.Names = &person.NameFields{FullName: "Test User"}
			return nil
		}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, nil, taskWorkerParams{})
		}

		_, err := AddComment(ctx, baseReq)
		assert.EqualError(t, err, "task not found by ID: t1")
	})

	t.Run("success_with_id_collision_and_update", func(t *testing.T) {
		mockBackend := mock_dal.NewMockBackend(ctrl)
		mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("memory", "0")).AnyTimes()
		ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(mockBackend)), "u1")

		getUser = func(ctx context.Context, tx dal.ReadSession, user dbo4userus.UserEntry) error {
			user.Data.Names = &person.NameFields{FullName: "Test User"}
			return nil
		}

		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		key := dbo4meetingus.NewMeetingKey("s1", const4srumus.ExtensionID, "m1")
		rec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})
		task := &dbo4scrumus.Task{
			ID: "t1",
			Comments: []*dbo4scrumus.Comment{
				{ID: "0"}, {ID: "1"}, {ID: "2"}, {ID: "3"}, {ID: "4"}, {ID: "5"}, {ID: "6"}, {ID: "7"}, {ID: "8"}, {ID: "9"},
				{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}, {ID: "f"}, {ID: "g"}, {ID: "h"}, {ID: "i"}, {ID: "j"},
				{ID: "k"}, {ID: "l"}, {ID: "m"}, {ID: "n"}, {ID: "o"}, {ID: "p"}, {ID: "q"}, {ID: "r"}, {ID: "s"}, {ID: "t"},
				{ID: "u"}, {ID: "v"}, {ID: "w"}, {ID: "x"}, {ID: "y"}, {ID: "z"},
				{ID: "A"}, {ID: "B"}, {ID: "C"}, {ID: "D"}, {ID: "E"}, {ID: "F"}, {ID: "G"}, {ID: "H"}, {ID: "I"}, {ID: "J"},
				{ID: "K"}, {ID: "L"}, {ID: "M"}, {ID: "N"}, {ID: "O"}, {ID: "P"}, {ID: "Q"}, {ID: "R"}, {ID: "S"}, {ID: "T"},
				{ID: "U"}, {ID: "V"}, {ID: "W"}, {ID: "X"}, {ID: "Y"}, {ID: "Z"},
			},
		}

		runTaskWorker = func(ctx context.Context, userCtx facade.UserContext, request TaskRequest, worker taskWorker) error {
			return worker(ctx, mockTx, taskWorkerParams{
				WorkerParams: facade4meetingus.WorkerParams{
					Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
				},
				tasks: dbo4scrumus.Tasks{task},
				task:  task,
			})
		}

		comment, err := AddComment(ctx, baseReq)
		assert.NoError(t, err)
		assert.NotNil(t, comment)
		assert.Equal(t, "test message", comment.Message)
		assert.Equal(t, "u1", comment.By.UID)
		assert.Equal(t, "Test User", comment.By.Title)
		assert.True(t, len(comment.ID) >= 2) // collision forced it to length >= 2
	})
}
