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
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestMoveRetroItem_EdgeCases(t *testing.T) {
	origRunTx := runReadwriteTransaction
	origTxUpdateRetro := txUpdateRetrospective
	t.Cleanup(func() {
		runReadwriteTransaction = origRunTx
		txUpdateRetrospective = origTxUpdateRetro
	})

	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	baseReq := MoveRetroItemRequest{
		Request: RetroRequest{
			MeetingID: "m1",
			SpaceRequest: dto4spaceus.SpaceRequest{
				SpaceID: "s1",
			},
		},
		Item: "i1",
		From: dbo4retrospectus.TreePosition{Parent: "p1", Index: 0},
		To:   dbo4retrospectus.TreePosition{Parent: "p1", Index: 1},
	}

	t.Run("tx_get_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("get fail"))

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := MoveRetroItem(ctx, baseReq)
		assert.EqualError(t, err, "get fail")
	})

	t.Run("record_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(errors.New("db error"))
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := MoveRetroItem(ctx, baseReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "retrospectiveRecord.Error()")
	})

	t.Run("record_not_found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := MoveRetroItem(ctx, baseReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "retrospective not found")
	})

	t.Run("move_retro_item_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.Items = []*dbo4retrospectus.RetroItem{}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := MoveRetroItem(ctx, baseReq)
		assert.Error(t, err)
	})

	t.Run("tx_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.Items = []*dbo4retrospectus.RetroItem{
				{
					ID: "p1",
					Children: []*dbo4retrospectus.RetroItem{
						{ID: "i1"},
						{ID: "i2"},
					},
				},
			}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			return errors.New("update retro fail")
		}

		err := MoveRetroItem(ctx, baseReq)
		assert.EqualError(t, err, "update retro fail")
	})

	t.Run("upcoming_retro_success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.Items = []*dbo4retrospectus.RetroItem{
				{
					ID: "p1",
					Children: []*dbo4retrospectus.RetroItem{
						{ID: "i1"},
						{ID: "i2"},
					},
				},
			}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		var updatedKey *record.Key
		txUpdateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective, updates []update.Update, opts ...dal.Precondition) error {
			updatedKey = key
			return nil
		}

		req := baseReq
		req.MeetingID = UpcomingRetrospectiveID
		err := MoveRetroItem(ctx, req)
		assert.NoError(t, err)
		assert.NotNil(t, updatedKey)
		assert.Equal(t, "s1", updatedKey.ID) // User retro key ID is spaceID
	})
}
