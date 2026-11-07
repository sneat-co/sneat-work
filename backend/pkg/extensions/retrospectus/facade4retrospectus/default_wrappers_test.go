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
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestDefaultWrappers(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	ctx := context.Background()

	t.Run("txCreate", func(t *testing.T) {
		rec := record.NewRecord(record.NewKeyWithID("test", "id1"))
		mockTx.EXPECT().Insert(ctx, rec).Return(nil)
		assert.NoError(t, txCreate(ctx, mockTx, rec))
	})

	t.Run("txUpdate", func(t *testing.T) {
		key := record.NewKeyWithID("test", "id1")
		updates := []update.Update{update.ByFieldName("field", "val")}
		mockTx.EXPECT().Update(ctx, key, updates).Return(nil)
		assert.NoError(t, txUpdate(ctx, mockTx, key, updates))
	})

	t.Run("txCreateRetrospective_invalid", func(t *testing.T) {
		key := record.NewKeyWithID("test", "id1")
		retro := &dbo4retrospectus.Retrospective{}
		err := txCreateRetrospective(ctx, mockTx, key, retro)
		assert.Error(t, err)
	})

	t.Run("txCreateRetrospective_valid", func(t *testing.T) {
		key := record.NewKeyWithID("test", "id1")
		now := time.Now()
		retro := &dbo4retrospectus.Retrospective{
			Stage:          dbo4retrospectus.StageReview,
			TimeLastAction: &now,
			Settings:       dbo4retrospectus.RetrospectiveSettings{MaxVotesPerUser: 5},
		}
		mockTx.EXPECT().Insert(ctx, gomock.Any()).Return(nil)
		err := txCreateRetrospective(ctx, mockTx, key, retro)
		assert.NoError(t, err)
		assert.Equal(t, 1, retro.Version)
	})

	t.Run("txUpdateRetrospective", func(t *testing.T) {
		key := record.NewKeyWithID("test", "id1")
		retro := &dbo4retrospectus.Retrospective{Version: 1}
		mockTx.EXPECT().Update(ctx, key, gomock.Any()).Return(nil)
		err := txUpdateRetrospective(ctx, mockTx, key, retro, nil)
		assert.NoError(t, err)
		assert.Equal(t, 2, retro.Version)
	})

	t.Run("txGetRetrospective", func(t *testing.T) {
		rec := record.NewRecord(record.NewKeyWithID("test", "id1"))
		mockTx.EXPECT().Get(ctx, rec).Return(nil)
		assert.NoError(t, txGetRetrospective(ctx, mockTx, rec))
	})
}

func TestRunRetroWorker(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("memory", "0")).AnyTimes()
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	db.EXPECT().
		RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, _ ...dal.TransactionOption) error {
			return f(ctx, tx)
		}).AnyTimes()

	orig := facade4meetingus.GetMeetingAndSpace
	defer func() { facade4meetingus.GetMeetingAndSpace = orig }()
	facade4meetingus.GetMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, recordFactory facade4meetingus.RecordFactory) (params facade4meetingus.WorkerParams, err error) {
		return params, errors.New("get failed")
	}

	ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
	userCtx := facade.NewUserContext("u1")
	req := facade4meetingus.Request{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
		MeetingID:    "m1",
	}
	err := runRetroWorker(ctx, userCtx, req, func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
		return nil
	})
	assert.Error(t, err)
}
