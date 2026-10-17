package facade4retrospectus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	dbo4userus2 "github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dal4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func newTestSpaceParams(spaceID coretypes.SpaceID, uid string) *flowcontactus.SpaceWorkerParams {
	uCtx := facade.NewUserContext(uid)
	params := flowcontactus.NewSpaceWorkerParams(uCtx, spaceID)
	params.Space.Data.UserIDs = []string{uid}
	params.SpaceModuleEntry.Data.UserIDs = []string{uid}
	brief := &briefs4contactus.ContactBrief{}
	brief.Type = briefs4contactus.ContactTypePerson
	brief.Title = "User " + uid
	brief.UserID = uid
	brief.Roles = []string{const4contactus.SpaceMemberRoleMember}
	params.SpaceModuleEntry.Data.Contacts = map[string]*briefs4contactus.ContactBrief{
		"c_" + uid: brief,
	}
	params.Started = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	return params
}

func TestStartRetrospective(t *testing.T) {
	origRunSpaceWorker := runSpaceWorker
	origGetRetroSpace := getRetroSpaceEntry
	origTxGetUsers := txGetUsers
	origTxUpdateSpace := txUpdateSpace
	origTxCreateRetro := txCreateRetrospective
	origTxUpdateRetro := txUpdateRetrospective
	origGetUsersWithRetroItems := getUsersWithRetroItems
	t.Cleanup(func() {
		runSpaceWorker = origRunSpaceWorker
		getRetroSpaceEntry = origGetRetroSpace
		txGetUsers = origTxGetUsers
		txUpdateSpace = origTxUpdateSpace
		txCreateRetrospective = origTxCreateRetro
		txUpdateRetrospective = origTxUpdateRetro
		getUsersWithRetroItems = origGetUsersWithRetroItems
	})

	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	validReq := StartRetrospectiveRequest{
		RetroRequest: RetroRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
			MeetingID:    "m1",
		},
		DurationsInMinutes: RetroDurations{Feedback: 5, Review: 10},
	}

	t.Run("run_space_worker_error", func(t *testing.T) {
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return errors.New("space worker error")
		}
		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "space worker error")
	})

	t.Run("get_multi_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti fail"))

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "getmulti fail")
	})

	t.Run("user_not_in_space", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		params := newTestSpaceParams("s1", "u1")
		params.Space.Data.UserIDs = []string{"other"}

		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "team.userIDs")
	})

	t.Run("user_not_in_module", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		params := newTestSpaceParams("s1", "u1")
		params.SpaceModuleEntry.Data.UserIDs = []string{"other"}

		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "contactusSpace.userIDs")
	})

	t.Run("user_missing_contact_brief", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		params := newTestSpaceParams("s1", "u1")
		params.SpaceModuleEntry.Data.Contacts = nil

		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "contact brief")
	})

	t.Run("get_retro_space_entry_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{}, errors.New("retrospace db fail")
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "retrospace db fail")
	})

	t.Run("upcoming_retro_active_exists", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					Active: &dbo4spaceus.SpaceMeetingInfo{ID: "existing-active"},
				},
			}, nil
		}
		txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
			return nil
		}

		req := validReq
		req.MeetingID = UpcomingRetrospectiveID
		resp, isNew, err := StartRetrospective(ctx, req)
		assert.NoError(t, err)
		assert.True(t, isNew)
		assert.Equal(t, "existing-active", resp.ID)
	})

	t.Run("specific_meeting_already_active", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					Active: &dbo4spaceus.SpaceMeetingInfo{ID: "m1"},
				},
			}, nil
		}

		resp, isNew, err := StartRetrospective(ctx, validReq)
		assert.NoError(t, err)
		assert.False(t, isNew)
		assert.Equal(t, "m1", resp.ID)
	})

	t.Run("specific_meeting_conflict_another_in_progress", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					Active: &dbo4spaceus.SpaceMeetingInfo{ID: "other-active"},
				},
			}, nil
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "while another one in progress")
	})

	t.Run("tx_get_retro_error_not_notfound", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("tx get fail"))

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to check retrospetive record")
	})

	t.Run("retro_record_error_not_notfound", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(errors.New("rec error"))
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "retrospectiveRecord.Error()")
	})

	t.Run("retro_record_error_is_notfound", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
			return nil
		}

		resp, isNew, err := StartRetrospective(ctx, validReq)
		assert.NoError(t, err)
		assert.True(t, isNew)
		assert.Equal(t, "m1", resp.ID)
	})

	t.Run("get_users_with_retro_items_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{
						ItemsByUserAndType: map[string]map[string]int{"u1": {"good": 1}},
					},
				},
			}, nil
		}
		txGetUsers = func(ctx context.Context, tx dal.ReadwriteTransaction, users []record.Record) error {
			return errors.New("txGetUsers fail")
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "txGetUsers fail")
	})

	t.Run("tx_update_space_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return errors.New("txUpdateSpace fail")
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "txUpdateSpace fail")
	})

	t.Run("is_new_tx_create_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
			return errors.New("txCreate fail")
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "txCreate fail")
	})

	t.Run("existing_retro_already_started", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			now := time.Now()
			retro.TimeStarted = &now
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}

		resp, isNew, err := StartRetrospective(ctx, validReq)
		assert.NoError(t, err)
		assert.False(t, isNew)
		assert.Equal(t, "m1", resp.ID)
	})

	t.Run("existing_retro_not_started_tx_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.TimeStarted = nil
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return errors.New("txUpdateRetro fail")
		}

		_, _, err := StartRetrospective(ctx, validReq)
		assert.EqualError(t, err, "txUpdateRetro fail")
	})

	t.Run("existing_retro_not_started_success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.TimeStarted = nil
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}

		resp, isNew, err := StartRetrospective(ctx, validReq)
		assert.NoError(t, err)
		assert.False(t, isNew)
		assert.Equal(t, "m1", resp.ID)
		assert.Equal(t, dbo4retrospectus.StageFeedback, resp.Data.Stage)
	})

	t.Run("getUsersWithRetroItems_success_coverage", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)

		txGetUsers = func(ctx context.Context, tx dal.ReadwriteTransaction, users []record.Record) error {
			for i, u := range users {
				switch i {
				case 0:
					u.SetError(record.ErrRecordNotFound) // not exists
				case 1:
					u.SetError(nil) // teamInfo == nil
				default:
					u.SetError(nil)
					dbo := u.Data().(*dbo4userus2.UserDbo)
					dbo.Spaces = map[string]*dbo4userus2.UserSpaceBrief{
						"s1": {},
					}
				}
			}
			return nil
		}

		team := dbo4spaceus.NewSpaceEntry("s1")
		team.Data.UserIDs = []string{"u1", "u2", "u3"}
		retroSpace := dal4retrospectus.RetroSpaceEntry{
			Data: &dbo4retrospectus.RetroSpaceDbo{
				UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{
					ItemsByUserAndType: map[string]map[string]int{
						"u1": {"good": 1},
						"u2": {"good": 1},
						"u3": {"good": 1},
					},
				},
			},
		}

		usersWithItems, err := getUsersWithRetroItems(context.Background(), mockTx, team, retroSpace)
		assert.NoError(t, err)
		assert.NotNil(t, usersWithItems)
	})

	t.Run("upcoming_retro_active_nil", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					Active: nil, // active == nil branch
				},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
			return nil
		}

		req := validReq
		req.MeetingID = UpcomingRetrospectiveID
		resp, isNew, err := StartRetrospective(ctx, req)
		assert.NoError(t, err)
		assert.True(t, isNew)
		assert.Equal(t, "2026-01-01", resp.ID)
	})

	t.Run("tx_get_error_is_not_found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound)

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
			return nil
		}

		resp, isNew, err := StartRetrospective(ctx, validReq)
		assert.NoError(t, err)
		assert.True(t, isNew)
		assert.NotNil(t, resp)
	})

	t.Run("with_users_with_retro_items_counts", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		params := newTestSpaceParams("s1", "u1")
		runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(context.Context, dal.ReadwriteTransaction, *flowcontactus.SpaceWorkerParams) error) error {
			return worker(ctx, mockTx, params)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{},
				},
			}, nil
		}
		getUsersWithRetroItems = func(ctx context.Context, tx dal.ReadwriteTransaction, team dbo4spaceus.SpaceEntry, retroSpace dal4retrospectus.RetroSpaceEntry) (usersWithRetroItemByUserID map[string]userRetroItems, err error) {
			return map[string]userRetroItems{
				"empty_user": {byType: nil}, // len == 0
				"u1": {
					byType: dbo4retrospectus.RetroItemsByType{
						"good": []*dbo4retrospectus.RetroItem{{ID: "g1"}},
					},
				},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}
		txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
			return nil
		}

		resp, isNew, err := StartRetrospective(ctx, validReq)
		assert.NoError(t, err)
		assert.True(t, isNew)
		assert.NotNil(t, resp)
	})
}
