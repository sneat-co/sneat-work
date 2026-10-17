package api4retrospectus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestBeforeSafeRetrospective(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	key := dbo4retrospectus.NewSpaceRetrospectiveKey("s1", "retro1")

	t.Run("nil_data_panics_or_fails", func(t *testing.T) {
		rec := record.NewRecordWithData(key, (*dbo4retrospectus.Retrospective)(nil))
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
		}
		err := beforeSafeRetrospective(context.Background(), nil, params)
		assert.EqualError(t, err, "BeforeSafe: retrospective == nil")
	})

	t.Run("empty_stage_sets_feedback_and_saves", func(t *testing.T) {
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil)

		retro := &dbo4retrospectus.Retrospective{Stage: ""}
		rec := record.NewRecordWithData(key, retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
		}
		err := beforeSafeRetrospective(context.Background(), mockTx, params)
		assert.NoError(t, err)
		assert.Equal(t, dbo4retrospectus.StageFeedback, retro.Stage)
	})

	t.Run("non_empty_stage_preserved_and_saves", func(t *testing.T) {
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil)

		retro := &dbo4retrospectus.Retrospective{Stage: dbo4retrospectus.StageReview}
		rec := record.NewRecordWithData(key, retro)
		params := facade4meetingus.WorkerParams{
			Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
		}
		err := beforeSafeRetrospective(context.Background(), mockTx, params)
		assert.NoError(t, err)
		assert.Equal(t, dbo4retrospectus.StageReview, retro.Stage)
	})

	t.Run("meetingParams_setup", func(t *testing.T) {
		assert.Equal(t, string(const4retrospectus.ExtensionID), string(meetingParams.RecordFactory.ExtensionID()))
		assert.NotNil(t, meetingParams.BeforeSafe)
	})
}
