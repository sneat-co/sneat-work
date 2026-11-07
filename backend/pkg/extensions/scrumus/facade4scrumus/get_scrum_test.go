package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestGetScrum_Validation(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "user1")
	t.Run("empty_request", func(t *testing.T) {
		_, err := GetScrum(ctx, GetScrumRequest{})
		assert.Error(t, err)
	})
	t.Run("missing_meetingID", func(t *testing.T) {
		_, err := GetScrum(ctx, GetScrumRequest{SpaceID: "space1"})
		assert.Error(t, err)
	})
	t.Run("missing_spaceID", func(t *testing.T) {
		_, err := GetScrum(ctx, GetScrumRequest{MeetingID: "2024-07-10"})
		assert.Error(t, err)
	})
}

// TestGetScrum_ReadsExistingScrum drives the real GetScrum facade against a mocked
// dalgo DB. It seeds an existing space (with the caller as a member) and an existing
// scrum meeting carrying a single task, then asserts GetScrum returns that scrum.
func TestGetScrum_ReadsExistingScrum(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	const uid = "user1"
	const spaceID = "space1"
	const meetingID = "2024-07-10"

	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("memory", "0")).AnyTimes()
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)

	db.EXPECT().
		RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, _ ...dal.TransactionOption) error {
			return f(ctx, tx)
		})

	// GetMeetingAndSpace fetches [meeting, space] via GetMulti. Hydrate both as
	// existing records: the space has the caller in UserIDs, and the scrum holds a task.
	tx.EXPECT().
		GetMulti(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, records []record.Record) error {
			require.Len(t, records, 2)
			for _, record := range records {
				// Mark the record as retrieved before accessing its data pointer.
				record.SetError(nil)
				switch data := record.Data().(type) {
				case *dbo4scrumus.Scrum:
					status := data.GetOrCreateStatus("m1")
					status.Member = dbo4scrumus.ScrumMember{ID: "m1", Title: "Member 1"}
					status.ByType = dbo4scrumus.TasksByType{
						"todo": {{ID: "t1", Title: "Ship it"}},
					}
				case *dbo4spaceus.SpaceDbo:
					data.UserIDs = []string{uid}
				default:
					t.Fatalf("unexpected record data type %T", data)
				}
			}
			return nil
		})

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(db)), uid)
	scrum, err := GetScrum(ctx, GetScrumRequest{SpaceID: spaceID, MeetingID: meetingID})
	require.NoError(t, err)

	status := scrum.Statuses["m1"]
	require.NotNil(t, status)
	assert.Equal(t, "Member 1", status.Member.Title)
	require.Len(t, status.ByType["todo"], 1)
	assert.Equal(t, "t1", status.ByType["todo"][0].ID)
}

func TestGetScrum_Error(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	db := mock_dal.NewMockBackend(ctrl)
	db.EXPECT().Adapter().Return(dal.NewAdapter("memory", "0")).AnyTimes()
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)

	db.EXPECT().
		RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, _ ...dal.TransactionOption) error {
			return f(ctx, tx)
		})

	tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("db error"))

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(db)), "u1")
	_, err := GetScrum(ctx, GetScrumRequest{SpaceID: "s1", MeetingID: "2024-07-10"})
	assert.Error(t, err)
}
