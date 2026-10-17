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
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dal4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestFixCounts(t *testing.T) {
	origRunTx := runReadwriteTransaction
	origGetRetroSpace := getRetroSpaceEntry
	origTxUpdateSpace := txUpdateSpace
	t.Cleanup(func() {
		runReadwriteTransaction = origRunTx
		getRetroSpaceEntry = origGetRetroSpace
		txUpdateSpace = origTxUpdateSpace
	})

	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	req := FixCountsRequest{
		RetroRequest: RetroRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
			MeetingID:    "m1",
		},
	}

	t.Run("tx_get_multi_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti fail"))

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{},
			}, nil
		}

		err := FixCounts(ctx, req)
		assert.EqualError(t, err, "getmulti fail")
	})

	t.Run("team_info_nil_user_not_in_retro", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: nil, // tests UpcomingRetro == nil initialization
				},
			}, nil
		}

		err := FixCounts(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("team_info_nil_user_only_entry_deleted", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{
						ItemsByUserAndType: map[string]map[string]int{
							"u1": {"good": 1},
						},
					},
				},
			}, nil
		}
		updateCalled := false
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			updateCalled = true
			return nil
		}

		err := FixCounts(ctx, req)
		assert.NoError(t, err)
		assert.True(t, updateCalled)
	})

	t.Run("team_info_nil_multiple_users_path_update", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil)

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{
						ItemsByUserAndType: map[string]map[string]int{
							"u1":    {"good": 1},
							"other": {"good": 2},
						},
					},
				},
			}, nil
		}
		updateCalled := false
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			updateCalled = true
			return nil
		}

		err := FixCounts(ctx, req)
		assert.NoError(t, err)
		assert.True(t, updateCalled)
	})

	t.Run("team_info_not_nil_empty_user_counts", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userDbo := records[0].Data().(*dbo4userus2.UserDbo)
			userDbo.Spaces = map[string]*dbo4userus2.UserSpaceBrief{
				"s1": {},
			}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{
						ItemsByUserAndType: map[string]map[string]int{
							"u1": {},
						},
					},
				},
			}, nil
		}
		txUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, at time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
			return errors.New("update space fail")
		}

		err := FixCounts(ctx, req)
		assert.EqualError(t, err, "update space fail")
	})

	t.Run("team_info_not_nil_non_empty_user_counts", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
			userDbo := records[0].Data().(*dbo4userus2.UserDbo)
			userDbo.Spaces = map[string]*dbo4userus2.UserSpaceBrief{
				"s1": {},
			}
			return nil
		})

		runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
			return f(ctx, mockTx)
		}
		getRetroSpaceEntry = func(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (dal4retrospectus.RetroSpaceEntry, error) {
			return dal4retrospectus.RetroSpaceEntry{
				Data: &dbo4retrospectus.RetroSpaceDbo{
					UpcomingRetro: &dbo4retrospectus.RetrospectiveCounts{
						ItemsByUserAndType: map[string]map[string]int{
							"u1": {"good": 2},
						},
					},
				},
			}, nil
		}

		err := FixCounts(ctx, req)
		assert.NoError(t, err)
	})
}
