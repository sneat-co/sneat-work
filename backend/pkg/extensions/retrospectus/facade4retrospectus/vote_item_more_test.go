package facade4retrospectus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestVoteItem(t *testing.T) {
	origRunRetroWorker := runRetroWorker
	origValidate := validateVoteItem
	origTxUpdate := txUpdateRetrospective
	t.Cleanup(func() {
		runRetroWorker = origRunRetroWorker
		validateVoteItem = origValidate
		txUpdateRetrospective = origTxUpdate
	})

	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	req := VoteItemRequest{
		RetroItemRequest: RetroItemRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
				MeetingID:    "m1",
			},
			Type: dbo4retrospectus.RetroItemTypeGood,
			Item: "item1",
		},
		Points: 2,
	}

	t.Run("validation_error", func(t *testing.T) {
		err := VoteItem(ctx, VoteItemRequest{})
		assert.Error(t, err)
	})

	t.Run("worker_error", func(t *testing.T) {
		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return errors.New("worker fail")
		}
		err := VoteItem(ctx, req)
		assert.EqualError(t, err, "worker fail")
	})

	t.Run("map_items_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		retro := &dbo4retrospectus.Retrospective{
			Items: []*dbo4retrospectus.RetroItem{
				{ID: "dup"},
				{ID: "dup"},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
		}

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}

		err := VoteItem(ctx, req)
		assert.Error(t, err)
	})

	t.Run("item_not_found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		retro := &dbo4retrospectus.Retrospective{
			Items: []*dbo4retrospectus.RetroItem{
				{ID: "other"},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
		}

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}

		err := VoteItem(ctx, req)
		assert.True(t, errors.Is(err, dbo4retrospectus.ErrItemNotFound))
	})

	t.Run("points_unchanged", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		retro := &dbo4retrospectus.Retrospective{
			Items: []*dbo4retrospectus.RetroItem{
				{ID: "item1", VotesByUser: map[string]int{"u1": 2}},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
		}

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}

		err := VoteItem(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("points_zero_delete_vote", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		retro := &dbo4retrospectus.Retrospective{
			Items: []*dbo4retrospectus.RetroItem{
				{ID: "item1", VotesByUser: map[string]int{"u1": 2}},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
		}

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		validateVoteItem = func(v *VoteItemRequest) error { return nil }

		txUpdateCalled := false
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			txUpdateCalled = true
			return nil
		}

		zeroReq := req
		zeroReq.Points = 0
		err := VoteItem(ctx, zeroReq)
		assert.NoError(t, err)
		assert.True(t, txUpdateCalled)
		assert.NotContains(t, retro.Items[0].VotesByUser, "u1")
	})

	t.Run("points_update_votesByUser_nil", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		retro := &dbo4retrospectus.Retrospective{
			Items: []*dbo4retrospectus.RetroItem{
				{ID: "item1", VotesByUser: nil},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
		}

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return nil
		}

		err := VoteItem(ctx, req)
		assert.NoError(t, err)
		assert.Equal(t, 2, retro.Items[0].VotesByUser["u1"])
	})

	t.Run("tx_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		retro := &dbo4retrospectus.Retrospective{
			Items: []*dbo4retrospectus.RetroItem{
				{ID: "item1", VotesByUser: map[string]int{"u1": 1}},
			},
		}
		rec := record.NewRecordWithData(record.NewKeyWithID("retrospectives", "m1"), retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(rec.Key(), rec),
		}

		runRetroWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, worker facade4meetingus.Worker) error {
			return worker(ctx, mockTx, params)
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return errors.New("update fail")
		}

		err := VoteItem(ctx, req)
		assert.EqualError(t, err, "update fail")
	})
}
