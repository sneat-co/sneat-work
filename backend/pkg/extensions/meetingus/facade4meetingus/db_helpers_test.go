package facade4meetingus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/const4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestWorkerItem_GetID(t *testing.T) {
	wi := workerItem{Key: dbo4spaceus.NewSpaceKey("s1")}
	assert.Equal(t, "s1", wi.GetID())
}

func TestWorkerSpaceDbo_Data(t *testing.T) {
	data := &dbo4spaceus.SpaceDbo{}
	rec := record.NewRecordWithData(dbo4spaceus.NewSpaceKey("s1"), data)
	ws := WorkerSpaceDbo{workerItem: workerItem{Key: rec.Key(), Record: rec}}
	assert.Equal(t, data, ws.Data())
}

func TestWorkerMeeting_Data(t *testing.T) {
	meeting := &dbo4meetingus.Meeting{}
	key := dbo4meetingus.NewMeetingKey("s1", const4meetingus.ExtensionID, "m1")
	rec := record.NewRecordWithData(key, meeting)
	wm := NewWorkerMeeting(key, rec)
	assert.Equal(t, meeting, wm.Data())
}

func TestRunMeetingWorker(t *testing.T) {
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

	userCtx := facade.NewUserContext("user1")
	req := Request{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"}, MeetingID: "m1"}
	rf := recordFactory{}

	t.Run("get_meeting_space_error", func(t *testing.T) {
		orig := GetMeetingAndSpace
		t.Cleanup(func() { GetMeetingAndSpace = orig })
		GetMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, recordFactory RecordFactory) (params WorkerParams, err error) {
			return params, errors.New("get failed")
		}

		ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
		err := RunMeetingWorker(ctx, userCtx, req, rf, func(ctx context.Context, tx dal.ReadwriteTransaction, params WorkerParams) (err error) {
			return nil
		})
		assert.Error(t, err)
	})

	t.Run("worker_success", func(t *testing.T) {
		orig := GetMeetingAndSpace
		t.Cleanup(func() { GetMeetingAndSpace = orig })
		GetMeetingAndSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, userCtx facade.UserContext, spaceID coretypes.SpaceID, meetingID string, recordFactory RecordFactory) (params WorkerParams, err error) {
			return params, nil
		}

		ctx := facade.WithSneatDB(context.Background(), dal.NewDB(db))
		called := false
		err := RunMeetingWorker(ctx, userCtx, req, rf, func(ctx context.Context, tx dal.ReadwriteTransaction, params WorkerParams) (err error) {
			called = true
			return nil
		})
		assert.NoError(t, err)
		assert.True(t, called)
	})
}

func TestGetMeetingAndSpace(t *testing.T) {
	const (
		uid       = "user1"
		spaceID   = "space1"
		meetingID = "2026-10-17"
	)
	userCtx := facade.NewUserContext(uid)
	rf := recordFactory{}

	t.Run("getmulti_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("db get error"))

		_, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		assert.Error(t, err)
	})

	t.Run("space_not_found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, r := range records {
				if _, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
					r.SetError(record.ErrRecordNotFound)
				}
			}
			return nil
		})

		_, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown space ID")
	})

	t.Run("space_no_user_ids", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, r := range records {
				r.SetError(nil)
				if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
					s.UserIDs = nil
				}
			}
			return nil
		})

		_, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "space record have no references to any user")
	})

	t.Run("user_not_in_space", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, r := range records {
				r.SetError(nil)
				if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
					s.UserIDs = []string{"other-user"}
				}
			}
			return nil
		})

		_, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "User does not belong to team")
	})

	t.Run("meeting_exists", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, r := range records {
				r.SetError(nil)
				if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
					s.UserIDs = []string{uid}
				}
			}
			return nil
		})

		params, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		require.NoError(t, err)
		assert.True(t, params.Meeting.Record.Exists())
	})

	t.Run("meeting_not_exists_contactus_error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, r := range records {
				if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
					r.SetError(nil)
					s.UserIDs = []string{uid}
				} else {
					r.SetError(record.ErrRecordNotFound)
				}
			}
			return nil
		})
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("contactus error"))

		_, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get contactus team record")
	})

	t.Run("meeting_not_exists_contactus_success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records []record.Record) error {
			for _, r := range records {
				if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
					r.SetError(nil)
					s.UserIDs = []string{uid}
				} else {
					r.SetError(record.ErrRecordNotFound)
				}
			}
			return nil
		})
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record) error {
			r.SetError(nil)
			if sc, ok := r.Data().(*flowcontactus.SpaceContacts); ok {
				sc.Contacts = map[string]*briefs4contactus.ContactBrief{
					"c1": {
						Title: "Member 1",
						Roles: []string{const4contactus.SpaceMemberRoleMember},
					},
					"c2": {
						Title: "External 1",
						Roles: []string{}, // Not a space member
					},
				}

			}
			return nil
		})

		params, err := GetMeetingAndSpace(context.Background(), tx, userCtx, spaceID, meetingID, rf)
		require.NoError(t, err)
		assert.False(t, params.Meeting.Record.Exists())
		meeting := params.Meeting.Data()
		assert.Equal(t, []string{uid}, meeting.UserIDs)
		assert.Len(t, meeting.Contacts, 1)
	})
}
