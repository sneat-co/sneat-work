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

func TestDeleteRetroItem(t *testing.T) {
	origRunTx := runReadwriteTransaction
	origTxUpdate := txUpdate
	t.Cleanup(func() {
		runReadwriteTransaction = origRunTx
		txUpdate = origTxUpdate
	})

	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	validReq := RetroItemRequest{
		Request: facade4meetingus.Request{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
			MeetingID:    UpcomingRetrospectiveID,
		},
		Type: dbo4retrospectus.RetroItemTypeGood,
		Item: "i1",
	}

	t.Run("validation_error", func(t *testing.T) {
		err := DeleteRetroItem(ctx, RetroItemRequest{})
		assert.Error(t, err)
	})

	t.Run("missing_item", func(t *testing.T) {
		req := validReq
		req.Item = ""
		err := DeleteRetroItem(ctx, req)
		assert.Error(t, err)
	})

	t.Run("non_upcoming_noop", func(t *testing.T) {
		req := validReq
		req.MeetingID = "other-meeting"
		err := DeleteRetroItem(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("tx_get_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("get fail"))

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := DeleteRetroItem(ctx, validReq)
		assert.EqualError(t, err, "get fail")
	})

	t.Run("record_not_exists", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(record.ErrRecordNotFound)
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := DeleteRetroItem(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("item_not_found_in_items", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.Items = []*dbo4retrospectus.RetroItem{{ID: "other"}}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}

		err := DeleteRetroItem(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("tx_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.Items = []*dbo4retrospectus.RetroItem{{ID: "i1"}}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
			return errors.New("update fail")
		}

		err := DeleteRetroItem(ctx, validReq)
		assert.Error(t, err)
	})

	t.Run("success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			rec.SetError(nil)
			retro := rec.Data().(*dbo4retrospectus.Retrospective)
			retro.Items = []*dbo4retrospectus.RetroItem{{ID: "i1"}, {ID: "i2"}}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		updatedItems := []*dbo4retrospectus.RetroItem(nil)
		txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
			for _, u := range updates {
				if u.FieldName() == "items" {
					updatedItems = u.Value().([]*dbo4retrospectus.RetroItem)
				}
			}
			return nil
		}

		err := DeleteRetroItem(ctx, validReq)
		assert.NoError(t, err)
		assert.Len(t, updatedItems, 1)
		assert.Equal(t, "i2", updatedItems[0].ID)
	})
}
