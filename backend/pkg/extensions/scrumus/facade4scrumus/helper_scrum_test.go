package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// TestMeetingExists guards the authoritative existence probe used by AddTask to
// avoid the "Exists() reports true for a materialised-but-unsaved meeting" quirk
// that made AddTask issue a firestore Update on a missing scrum document.
func TestMeetingExists(t *testing.T) {
	key := dbo4meetingus.NewMeetingKey("space1", const4srumus.ExtensionID, "2024-07-10")

	t.Run("not_found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record record.Record) error {
			return dal.NewErrNotFoundByKey(record.Key(), nil)
		})
		exists, err := meetingExists(context.Background(), tx, key)
		require.NoError(t, err)
		assert.False(t, exists)
	})

	t.Run("exists", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record record.Record) error {
			record.SetError(nil) // mark as retrieved & existing
			return nil
		})
		exists, err := meetingExists(context.Background(), tx, key)
		require.NoError(t, err)
		assert.True(t, exists)
	})

	t.Run("propagates_other_errors", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		boom := errors.New("boom")
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(boom)
		_, err := meetingExists(context.Background(), tx, key)
		assert.ErrorIs(t, err, boom)
	})
}
