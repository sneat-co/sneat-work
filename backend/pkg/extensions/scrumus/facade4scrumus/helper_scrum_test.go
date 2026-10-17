package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dal4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// TestMeetingExists guards the authoritative existence probe used by AddTask.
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
			record.SetError(nil)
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

func TestRunScrumWorker(t *testing.T) {
	orig := runMeetingWorker
	t.Cleanup(func() { runMeetingWorker = orig })

	called := false
	runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
		called = true
		return nil
	}

	err := runScrumWorker(context.Background(), nil, facade4meetingus.Request{}, nil)
	assert.NoError(t, err)
	assert.True(t, called)
}

func TestUpdateLastScrumIDIfNeeded(t *testing.T) {
	const (
		spaceID = "space1"
		scrumID = "2026-10-17"
		prevID  = "2026-10-10"
	)

	origGetScrumSpace := getScrumSpace
	t.Cleanup(func() { getScrumSpace = origGetScrumSpace })

	newWorkerParams := func(meetingData *dbo4scrumus.Scrum) facade4meetingus.WorkerParams {
		key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, scrumID)
		rec := record.NewRecordWithData(key, meetingData)
		rec.SetError(nil)
		return facade4meetingus.WorkerParams{
			SpaceWorkerParams: &flowcontactus.SpaceWorkerParams{
				SpaceWorkerParams: &dal4spaceus.SpaceWorkerParams{
					Space: dbo4spaceus.SpaceEntry{
						ID: spaceID,
					},
				},
			},
			Meeting: facade4meetingus.NewWorkerMeeting(key, rec),
		}
	}

	t.Run("get_scrum_space_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return dal4scrumus.ScrumSpaceEntry{}, errors.New("db error")
		}

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.EqualError(t, err, "db error")
	})

	t.Run("not_found_scrum_space_insert_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(record.ErrRecordNotFound)

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, record.ErrRecordNotFound
		}

		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("insert error"))

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to insert new scrum team record")
	})

	t.Run("not_found_scrum_space_insert_success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(record.ErrRecordNotFound)

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, record.ErrRecordNotFound
		}

		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.NoError(t, err)
	})

	t.Run("existing_scrum_space_prev_scrum_get_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.Last = &dbo4spaceus.SpaceMeetingInfo{ID: prevID, Stage: "planning"}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("prev scrum get error"))

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.EqualError(t, err, "prev scrum get error")
	})

	t.Run("existing_scrum_space_prev_scrum_validate_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.Last = &dbo4spaceus.SpaceMeetingInfo{ID: prevID, Stage: "planning"}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
			r.SetError(nil)
			if s, ok := r.Data().(*dbo4scrumus.Scrum); ok {
				s.Statuses = dbo4scrumus.ScrumStatusByMember{" ": &dbo4scrumus.MemberStatus{}} // empty key causes Validate error
			}
			return nil
		})

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "empty key")
	})

	t.Run("existing_scrum_space_prev_scrum_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.Last = &dbo4spaceus.SpaceMeetingInfo{ID: prevID, Stage: "planning"}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
			r.SetError(nil)
			return nil
		})
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("prev update error"))

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.EqualError(t, err, "prev update error")
	})

	t.Run("existing_scrum_space_validation_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.ScrumSettings = &dbo4scrumus.ScrumSettings{
			Duration: &dbo4spaceus.MeetingDurationSettings{Total: -1}, // causes Validate error
		}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.Error(t, err)
	})

	t.Run("existing_scrum_space_update_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.Last = &dbo4spaceus.SpaceMeetingInfo{ID: prevID, Stage: "planning"}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
			r.SetError(nil)
			return nil
		})
		// 1st update is prevScrum
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		// 2nd update is scrumSpace
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("space update error"))

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to update scrum team record")
	})

	t.Run("existing_scrum_space_update_success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.Last = &dbo4spaceus.SpaceMeetingInfo{ID: prevID, Stage: "planning"}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
			r.SetError(nil)
			return nil
		})
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.NoError(t, err)
	})

	t.Run("scrum_id_le_last_id_no_updates", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)

		entry := dal4scrumus.NewScrumSpaceEntry(spaceID)
		entry.Record.SetError(nil)
		entry.Data.Last = &dbo4spaceus.SpaceMeetingInfo{ID: "2099-01-01", Stage: "planning"}

		getScrumSpace = func(ctx context.Context, tx dal.ReadTransaction, sID coretypes.SpaceID) (dal4scrumus.ScrumSpaceEntry, error) {
			return entry, nil
		}

		params := newWorkerParams(&dbo4scrumus.Scrum{})
		err := UpdateLastScrumIDIfNeeded(context.Background(), tx, params)
		assert.NoError(t, err)
	})
}
