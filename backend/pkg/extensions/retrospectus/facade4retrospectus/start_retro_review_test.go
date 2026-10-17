package facade4retrospectus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func newTestMember(userID string, roles ...string) *dbo4meetingus.MeetingMemberBrief {
	m := &dbo4meetingus.MeetingMemberBrief{}
	m.UserID = userID
	m.Roles = roles
	return m
}

func newTestWorkerParams(rec record.Record) facade4meetingus.WorkerParams {
	return facade4meetingus.WorkerParams{
		SpaceWorkerParams: &flowcontactus.SpaceWorkerParams{
			SpaceWorkerParams: &dal4spaceus.SpaceWorkerParams{
				Space: dbo4spaceus.SpaceEntry{
					ID: "s1",
				},
			},
		},
		Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
	}
}

func TestStartRetroReview(t *testing.T) {
	origRunRetroWorker := runRetroWorker
	origTxUpdate := txUpdate
	origTxUpdateRetrospective := txUpdateRetrospective
	t.Cleanup(func() {
		runRetroWorker = origRunRetroWorker
		txUpdate = origTxUpdate
		txUpdateRetrospective = origTxUpdateRetrospective
	})

	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	validReq := RetroRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
		MeetingID:    "m1",
	}

	t.Run("validation_error", func(t *testing.T) {
		_, err := StartRetroReview(ctx, RetroRequest{})
		assert.Error(t, err)
	})

	t.Run("run_worker_error", func(t *testing.T) {
		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return errors.New("worker error")
		}
		_, err := StartRetroReview(ctx, validReq)
		assert.EqualError(t, err, "worker error")
	})

	t.Run("move_items_get_multi_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti error"))

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1":                 newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
					"c2_no_uid":          newTestMember("", const4contactus.SpaceMemberRoleContributor),
					"c3_not_contributor": newTestMember("u3", const4contactus.SpaceMemberRoleMember),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}

		_, err := StartRetroReview(ctx, validReq)
		assert.EqualError(t, err, "getmulti error")
	})

	t.Run("item_type_missing_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userRetro := records[0].Data().(*dbo4retrospectus.Retrospective)
			userRetro.Items = []*dbo4retrospectus.RetroItem{
				{ID: "i1", Type: ""}, // missing type
			}
			return nil
		})

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1": newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}

		_, err := StartRetroReview(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "has no type")
	})

	t.Run("item_has_children_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userRetro := records[0].Data().(*dbo4retrospectus.Retrospective)
			userRetro.Items = []*dbo4retrospectus.RetroItem{
				{
					ID:       "i1",
					Type:     dbo4retrospectus.RetroItemTypeGood,
					Children: []*dbo4retrospectus.RetroItem{{ID: "c1"}},
				},
			}
			return nil
		})

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1": newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}

		_, err := StartRetroReview(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "has child items")
	})

	t.Run("tx_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userRetro := records[0].Data().(*dbo4retrospectus.Retrospective)
			userRetro.Items = []*dbo4retrospectus.RetroItem{
				{ID: "i1", Type: dbo4retrospectus.RetroItemTypeGood},
			}
			return nil
		})

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1": newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
			return errors.New("txUpdate fail")
		}

		_, err := StartRetroReview(ctx, validReq)
		assert.EqualError(t, err, "txUpdate fail")
	})

	t.Run("tx_update_retro_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userRetro := records[0].Data().(*dbo4retrospectus.Retrospective)
			userRetro.Items = []*dbo4retrospectus.RetroItem{} // empty items
			return nil
		})

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1": newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return errors.New("update retro fail")
		}

		_, err := StartRetroReview(ctx, validReq)
		assert.EqualError(t, err, "update retro fail")
	})

	t.Run("success_with_items", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userRetro := records[0].Data().(*dbo4retrospectus.Retrospective)
			userRetro.Items = []*dbo4retrospectus.RetroItem{
				{ID: "i1", Type: dbo4retrospectus.RetroItemTypeGood},
			}
			return nil
		})

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1": newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
			return nil
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}

		res, err := StartRetroReview(ctx, validReq)
		assert.NoError(t, err)
		assert.Equal(t, "m1", res.ID)
		assert.Equal(t, dbo4retrospectus.StageReview, res.Data.Stage)
	})

	t.Run("nil_user_retro_record", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			records[0] = nil
			return nil
		})

		retro := &dbo4retrospectus.Retrospective{
			Meeting: dbo4meetingus.Meeting{
				Contacts: map[string]*dbo4meetingus.MeetingMemberBrief{
					"c1": newTestMember("u1", const4contactus.SpaceMemberRoleContributor),
				},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := newTestWorkerParams(rec)

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}

		res, err := StartRetroReview(ctx, validReq)
		assert.NoError(t, err)
		assert.Equal(t, "m1", res.ID)
	})
}
