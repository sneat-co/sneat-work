package facade4scrumus

import (
	"context"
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

func TestSetTaskCompletionRequest_Validate(t *testing.T) {
	req := SetTaskCompletionRequest{}
	assert.Error(t, req.Validate())

	req.ContactID = "c1"
	assert.Error(t, req.Validate())

	req.Task = "t1"
	assert.Error(t, req.Validate()) // SpaceRequest missing spaceID

	req.SpaceRequest = dto4spaceus.SpaceRequest{SpaceID: "s1"}
	req.MeetingID = "2026-10-17"
	assert.NoError(t, req.Validate())
}

func TestSetTaskCompletion(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origRunMeetingWorker := runMeetingWorker
	t.Cleanup(func() { runMeetingWorker = origRunMeetingWorker })

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
	)

	validReq := SetTaskCompletionRequest{
		SetCompletionTaskRequest: SetCompletionTaskRequest{
			TaskRequest: TaskRequest{
				Request: facade4meetingus.Request{
					SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
					MeetingID:    meetingID,
				},
				ContactID: contactID,
				Task:      "t1",
			},
		},
		IsCompleted: true,
	}

	key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)

	t.Run("invalid_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		err := SetTaskCompletion(ctx, SetTaskCompletionRequest{})
		assert.Error(t, err)
	})

	t.Run("status_nil", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		scrumRec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}
		err := SetTaskCompletion(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("task_not_in_source_array", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "other"}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}
		err := SetTaskCompletion(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("validate_remaining_fails", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1"}, {ID: "", Title: ""}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}
		err := SetTaskCompletion(ctx, validReq)
		assert.Error(t, err)
	})

	t.Run("validate_dst_tasks_fails", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1", Title: "Valid Title"}},
						"done": dbo4scrumus.Tasks{{ID: "", Title: ""}}, // invalid task already in dst
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, nil, facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}
		err := SetTaskCompletion(ctx, validReq)
		assert.Error(t, err)
	})

	t.Run("mark_completed_delete_field_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1", Title: "Valid Title"}},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}
		err := SetTaskCompletion(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("mark_incomplete_remaining_not_empty_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"done": dbo4scrumus.Tasks{
							{ID: "t1", Title: "Title 1"},
							{ID: "t2", Title: "Title 2"},
						},
					},
				},
			},
		}
		scrumRec := record.NewRecordWithData(key, scrum)
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, facade4meetingus.WorkerParams{
				Meeting: facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}
		req := validReq
		req.IsCompleted = false
		err := SetTaskCompletion(ctx, req)
		assert.NoError(t, err)
	})
}
