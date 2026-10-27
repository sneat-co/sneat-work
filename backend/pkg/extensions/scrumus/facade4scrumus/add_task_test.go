package facade4scrumus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestAddTask(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origRunMeetingWorker := runMeetingWorker
	origMeetingExists := meetingExists
	origUpdateLastScrum := updateLastScrumIDIfNeeded
	origAddTaskInTx := addTaskInTransaction

	t.Cleanup(func() {
		runMeetingWorker = origRunMeetingWorker
		meetingExists = origMeetingExists
		updateLastScrumIDIfNeeded = origUpdateLastScrum
		addTaskInTransaction = origAddTaskInTx
	})

	const (
		spaceID   = "space1"
		contactID = "c1"
	)

	// Keep the valid-path fixture inside the production seven-day age window.
	meetingID := time.Now().UTC().Format(time.DateOnly)

	validReq := AddTaskRequest{
		TaskRequest: TaskRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
				MeetingID:    meetingID,
			},
			ContactID: contactID,
			Type:      "todo",
			Task:      "t1",
		},
		Title: "Task title",
	}

	t.Run("invalid_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		_, err := AddTask(ctx, AddTaskRequest{})
		assert.Error(t, err)
	})

	t.Run("tx_get_multi_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("get multi error"))

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)
			scrumRec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})
			return worker(ctx, mockTx, facade4meetingus.WorkerParams{
				SpaceWorkerParams: flowcontactus.NewSpaceWorkerParams(userCtx, spaceID),
				Meeting:           facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}

		_, err := AddTask(ctx, validReq)
		assert.EqualError(t, err, "get multi error")
	})

	t.Run("success_via_add_task", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		addTaskInTransaction = func(ctx context.Context, uid string, tx dal.ReadwriteTransaction, request AddTaskRequest, params facade4meetingus.WorkerParams) (*AddTaskResponse, error) {
			return &AddTaskResponse{}, nil
		}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)
			scrumRec := record.NewRecordWithData(key, &dbo4scrumus.Scrum{})
			return worker(ctx, mockTx, facade4meetingus.WorkerParams{
				SpaceWorkerParams: flowcontactus.NewSpaceWorkerParams(userCtx, spaceID),
				Meeting:           facade4meetingus.NewWorkerMeeting(key, scrumRec),
			})
		}

		resp, err := AddTask(ctx, validReq)
		assert.NoError(t, err)
		assert.NotNil(t, resp)
	})
}

func TestAddTaskInTransaction(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origMeetingExists := meetingExists
	origUpdateLastScrum := updateLastScrumIDIfNeeded

	t.Cleanup(func() {
		meetingExists = origMeetingExists
		updateLastScrumIDIfNeeded = origUpdateLastScrum
	})

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
	)

	setupParams := func(scrum *dbo4scrumus.Scrum, contacts map[string]*briefs4contactus.ContactBrief) facade4meetingus.WorkerParams {
		key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)
		scrumRec := record.NewRecordWithData(key, scrum)
		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		if contacts != nil {
			spaceParams.SpaceModuleEntry.Data.Contacts = contacts
		}
		return facade4meetingus.WorkerParams{
			SpaceWorkerParams: spaceParams,
			Meeting:           facade4meetingus.NewWorkerMeeting(key, scrumRec),
		}
	}

	t.Run("unknown_contact", func(t *testing.T) {
		params := setupParams(&dbo4scrumus.Scrum{}, nil)
		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID},
		}
		_, err := addTaskInTransaction(context.Background(), "u1", nil, req, params)
		assert.EqualError(t, err, "unknown contact: c1")
	})

	t.Run("duplicate_task_id", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "t1"}},
					},
				},
			},
		}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "todo", Task: "t1"},
		}
		resp, err := addTaskInTransaction(context.Background(), "u1", nil, req, params)
		assert.NoError(t, err)
		assert.Nil(t, resp)
	})

	t.Run("duplicate_task_empty_id_matching_title", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"todo": dbo4scrumus.Tasks{{ID: "", Title: "Same Title"}},
					},
				},
			},
		}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "todo", Task: ""},
			Title:       "Same Title",
		}
		resp, err := addTaskInTransaction(context.Background(), "u1", nil, req, params)
		assert.NoError(t, err)
		assert.Nil(t, resp)
	})

	t.Run("meeting_exists_error", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return false, errors.New("meeting exists error")
		}
		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "todo", Task: "t1"},
		}
		_, err := addTaskInTransaction(context.Background(), "u1", nil, req, params)
		assert.EqualError(t, err, "meeting exists error")
	})

	t.Run("update_last_scrum_id_error", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return true, nil
		}
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return errors.New("update last scrum error")
		}
		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "todo", Task: "t1"},
		}
		_, err := addTaskInTransaction(context.Background(), "u1", nil, req, params)
		assert.EqualError(t, err, "update last scrum error")
	})

	t.Run("scrum_exists_update_risk_error", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return true, nil
		}
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return nil
		}
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("tx update error"))

		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "risk", Task: "t1"},
		}
		_, err := addTaskInTransaction(context.Background(), "u1", mockTx, req, params)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to update scrum record")
	})

	t.Run("scrum_exists_update_qna_success", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return true, nil
		}
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return nil
		}
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "qna", Task: "t1"},
		}
		resp, err := addTaskInTransaction(context.Background(), "u1", mockTx, req, params)
		assert.NoError(t, err)
		assert.NotNil(t, resp)
	})

	t.Run("scrum_not_exists_validation_error", func(t *testing.T) {
		origRand := randInt31n
		t.Cleanup(func() { randInt31n = origRand })
		randInt31n = func(n int32) int32 { return 42 }

		scrum := &dbo4scrumus.Scrum{
			Statuses: dbo4scrumus.ScrumStatusByMember{
				contactID: &dbo4scrumus.MemberStatus{
					ByType: dbo4scrumus.TasksByType{
						"risk": dbo4scrumus.Tasks{{ID: "42", Title: "Different Title"}},
					},
				},
			},
			Meeting: dbo4meetingus.Meeting{
				Timer: &dbo4meetingus.Timer{
					Status: "bogus",
				},
			},
		}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return false, nil
		}
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return nil
		}

		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "risk", Task: ""},
			Title:       "Valid title",
		}
		_, err := addTaskInTransaction(context.Background(), "u1", nil, req, params)
		assert.Error(t, err)
	})

	t.Run("scrum_not_exists_set_error", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return false, nil
		}
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return nil
		}
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(errors.New("tx set error"))

		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "risk", Task: "t1"},
			Title:       "Valid title",
		}
		_, err := addTaskInTransaction(context.Background(), "u1", mockTx, req, params)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to update scrum record")
	})

	t.Run("scrum_not_exists_set_success", func(t *testing.T) {
		scrum := &dbo4scrumus.Scrum{}
		params := setupParams(scrum, map[string]*briefs4contactus.ContactBrief{
			contactID: {Title: "Contact One"},
		})
		meetingExists = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key) (bool, error) {
			return false, nil
		}
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return nil
		}
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil)

		req := AddTaskRequest{
			TaskRequest: TaskRequest{ContactID: contactID, Type: "todo", Task: "t1"},
			Title:       "Valid title",
		}
		resp, err := addTaskInTransaction(context.Background(), "u1", mockTx, req, params)
		assert.NoError(t, err)
		assert.NotNil(t, resp)
	})
}
