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
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"go.uber.org/mock/gomock"
)

func TestAddItemWithUniqueID(t *testing.T) {
	origRandomID := randomID
	defer func() { randomID = origRandomID }()

	callCount := 0
	randomID = func(n int) string {
		callCount++
		if callCount == 1 {
			return "dup"
		}
		return "unique"
	}

	existing := []*dbo4retrospectus.RetroItem{
		{ID: "dup", Title: "Old"},
	}
	newItem := &dbo4retrospectus.RetroItem{Title: "New"}

	items := addItemWithUniqueID(newItem, existing)
	require.Len(t, items, 2)
	assert.Equal(t, "unique", newItem.ID)
	assert.Equal(t, 2, callCount)
}

func TestAddRetroItem(t *testing.T) {
	origGetUser := getUser
	origRunTx := runReadwriteTransaction
	origTxGetRetro := txGetRetrospective
	origTxCreateRetro := txCreateRetrospective
	origTxUpdate := txUpdate
	origRandomID := randomID
	defer func() {
		getUser = origGetUser
		runReadwriteTransaction = origRunTx
		txGetRetrospective = origTxGetRetro
		txCreateRetrospective = origTxCreateRetro
		txUpdate = origTxUpdate
		randomID = origRandomID
	}()

	userContext := facade.NewUserContext("u1")
	ctx := facade.NewContextWithUserID(context.Background(), userContext.GetUserID())

	validUpcomingReq := AddRetroItemRequest{
		RetroItemRequest: RetroItemRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{
					SpaceID: "s1",
				},
				MeetingID: UpcomingRetrospectiveID,
			},
			Type: "good",
		},
		Title: "Good idea",
	}

	validSpecificReq := AddRetroItemRequest{
		RetroItemRequest: RetroItemRequest{
			Request: facade4meetingus.Request{
				SpaceRequest: dto4spaceus.SpaceRequest{
					SpaceID: "s1",
				},
				MeetingID: "m1",
			},
			Type: "good",
		},
		Title: "Good idea",
	}

	t.Run("validation_error", func(t *testing.T) {
		req := AddRetroItemRequest{}
		_, err := AddRetroItem(ctx, req)
		assert.Error(t, err)
	})

	t.Run("upcoming_retro_paths", func(t *testing.T) {
		t.Run("tx_get_multi_error", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("db error"))

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}

			_, err := AddRetroItem(ctx, validUpcomingReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "failed to add item to future retrospective: db error")
		})

		t.Run("user_not_in_space", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
				// User has no spaces
				userDbo := records[0].Data().(*dbo4userus.UserDbo)
				userDbo.Spaces = nil
				return nil
			})

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}

			_, err := AddRetroItem(ctx, validUpcomingReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "user does not belong to this team")
		})

		t.Run("item_validate_error", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
				userDbo := records[0].Data().(*dbo4userus.UserDbo)
				userDbo.Spaces = map[string]*dbo4userus.UserSpaceBrief{
					"s1": {},
				}
				// Empty name causes By.Title to be empty -> item.Validate fails
				userDbo.Names = &person.NameFields{}
				return nil
			})

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}

			_, err := AddRetroItem(ctx, validUpcomingReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "invalid retro item")
		})

		t.Run("existing_user_retro_update_error", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
				userDbo := records[0].Data().(*dbo4userus.UserDbo)
				userDbo.Spaces = map[string]*dbo4userus.UserSpaceBrief{
					"s1": {},
				}
				userDbo.Names = &person.NameFields{FirstName: "Alice"}
				records[1].SetError(nil) // Exists
				return nil
			})

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}
			txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
				return errors.New("txUpdate fail")
			}

			_, err := AddRetroItem(ctx, validUpcomingReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "failed to update user retrospective record: txUpdate fail")
		})

		t.Run("existing_user_retro_update_success", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
				userDbo := records[0].Data().(*dbo4userus.UserDbo)
				userDbo.Spaces = map[string]*dbo4userus.UserSpaceBrief{
					"s1": {},
				}
				userDbo.Names = &person.NameFields{FirstName: "Alice"}
				records[1].SetError(nil) // Exists
				return nil
			})

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}
			txUpdateCalled := false
			txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
				txUpdateCalled = true
				return nil
			}

			resp, err := AddRetroItem(ctx, validUpcomingReq)
			assert.NoError(t, err)
			assert.NotEmpty(t, resp.ID)
			assert.False(t, resp.TimeCreated.IsZero())
			assert.True(t, txUpdateCalled)
		})

		t.Run("new_user_retro_set_error", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
				userDbo := records[0].Data().(*dbo4userus.UserDbo)
				userDbo.Spaces = map[string]*dbo4userus.UserSpaceBrief{
					"s1": {},
				}
				userDbo.Names = &person.NameFields{FirstName: "Alice"}
				records[1].SetError(record.ErrRecordNotFound) // Does not exist
				return nil
			})
			mockTx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(errors.New("txSet fail"))

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}

			_, err := AddRetroItem(ctx, validUpcomingReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "failed to create user retrospective record: txSet fail")
		})

		t.Run("new_user_retro_set_success", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records []record.Record) error {
				userDbo := records[0].Data().(*dbo4userus.UserDbo)
				userDbo.Spaces = map[string]*dbo4userus.UserSpaceBrief{
					"s1": {},
				}
				userDbo.Names = &person.NameFields{FirstName: "Alice"}
				records[1].SetError(record.ErrRecordNotFound) // Does not exist
				return nil
			})
			mockTx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil)

			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, mockTx)
			}

			resp, err := AddRetroItem(ctx, validUpcomingReq)
			assert.NoError(t, err)
			assert.NotEmpty(t, resp.ID)
			assert.False(t, resp.TimeCreated.IsZero())
		})
	})

	t.Run("specific_meeting_retro_paths", func(t *testing.T) {
		t.Run("get_user_error", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				return errors.New("getUser fail")
			}
			_, err := AddRetroItem(ctx, validSpecificReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "failed to get user record: getUser fail")
		})

		t.Run("tx_get_retro_error", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				entry.Data.Names = &person.NameFields{FirstName: "Alice"}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				return errors.New("txGetRetro fail")
			}

			_, err := AddRetroItem(ctx, validSpecificReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "txGetRetro fail")
		})

		t.Run("user_name_empty_error", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				entry.Data.Names = &person.NameFields{}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				rec.SetError(record.ErrRecordNotFound)
				return nil
			}

			_, err := AddRetroItem(ctx, validSpecificReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "Title is empty")
		})

		t.Run("retrospective_validate_error", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				entry.Data.Names = &person.NameFields{FirstName: "Alice"}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				rec.SetError(nil)
				retro := rec.Data().(*dbo4retrospectus.Retrospective)
				// Stage "feedback" rejects holding items on space retrospective
				retro.Stage = dbo4retrospectus.StageFeedback
				now := time.Now()
				retro.TimeLastAction = &now
				retro.Settings.MaxVotesPerUser = 5
				return nil
			}

			_, err := AddRetroItem(ctx, validSpecificReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "retrospective can not hold items while in feedback stage")
		})

		t.Run("is_new_create_error", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				entry.Data.Names = &person.NameFields{FirstName: "Alice"}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				rec.SetError(record.ErrRecordNotFound)
				return nil
			}
			txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
				return errors.New("txCreate fail")
			}

			_, err := AddRetroItem(ctx, validSpecificReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "failed to create retrospective record: txCreate fail")
		})

		t.Run("is_new_create_success", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				entry.Data.Names = &person.NameFields{FirstName: "Alice"}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				rec.SetError(record.ErrRecordNotFound)
				return nil
			}
			txCreateCalled := false
			txCreateRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, retrospective *dbo4retrospectus.Retrospective) error {
				txCreateCalled = true
				return nil
			}

			resp, err := AddRetroItem(ctx, validSpecificReq)
			assert.NoError(t, err)
			assert.True(t, txCreateCalled)
			assert.Equal(t, "m1", resp.ID)
		})

		t.Run("existing_update_error", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				// Cover fallback to Names.FullName when GetFullName is empty
				entry.Data.Names = &person.NameFields{FullName: "Alice Full"}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			now := time.Now()
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				rec.SetError(nil)
				retro := rec.Data().(*dbo4retrospectus.Retrospective)
				retro.Stage = dbo4retrospectus.StageReview
				retro.TimeLastAction = &now
				retro.Settings.MaxVotesPerUser = 5
				retro.Items = []*dbo4retrospectus.RetroItem{}
				return nil
			}
			txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
				return errors.New("txUpdate fail")
			}

			_, err := AddRetroItem(ctx, validSpecificReq)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "failed to update retrospective record: txUpdate fail")
		})

		t.Run("existing_update_success", func(t *testing.T) {
			getUser = func(ctx context.Context, tx dal.ReadSession, entry dbo4userus.UserEntry) error {
				entry.Data.Names = &person.NameFields{FirstName: "Alice"}
				return nil
			}
			runReadwriteTransaction = func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
				return f(ctx, nil)
			}
			now := time.Now()
			txGetRetrospective = func(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) error {
				rec.SetError(nil)
				retro := rec.Data().(*dbo4retrospectus.Retrospective)
				retro.Stage = dbo4retrospectus.StageReview
				retro.TimeLastAction = &now
				retro.Settings.MaxVotesPerUser = 5
				// Items already initialized
				retro.Items = []*dbo4retrospectus.RetroItem{
					{
						ID:      "item1",
						Title:   "Existing item",
						Created: now,
					},
				}
				return nil
			}
			txUpdateCalled := false
			txUpdate = func(ctx context.Context, updater dal.ReadwriteTransaction, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
				txUpdateCalled = true
				return nil
			}

			resp, err := AddRetroItem(ctx, validSpecificReq)
			assert.NoError(t, err)
			assert.True(t, txUpdateCalled)
			assert.Equal(t, "m1", resp.ID)
		})
	})
}
