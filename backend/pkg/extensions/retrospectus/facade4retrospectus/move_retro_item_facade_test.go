package facade4retrospectus

import (
	"context"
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
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// runMoveRetroItemThroughFacade drives the real MoveRetroItem facade function against a
// mocked dalgo DB. It seeds the stored retrospective with `stored`, then returns the item
// tree that the facade persisted back via txUpdateRetrospective.
func runMoveRetroItemThroughFacade(
	t *testing.T,
	stored *dbo4retrospectus.Retrospective,
	request MoveRetroItemRequest,
) (persisted []*dbo4retrospectus.RetroItem, err error) {
	t.Helper()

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

	// tx.Get hydrates the retrospective record with the stored data.
	tx.EXPECT().
		Get(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, record record.Record) error {
			record.SetError(nil)
			target := record.Data().(*dbo4retrospectus.Retrospective)
			*target = *stored
			return nil
		})

	// tx.Update captures the persisted "items" tree.
	tx.EXPECT().
		Update(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *record.Key, updates []update.Update, _ ...dal.Precondition) error {
			for _, u := range updates {
				if u.FieldName() == "items" {
					persisted, _ = u.Value().([]*dbo4retrospectus.RetroItem)
				}
			}
			return nil
		})

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(db)), "user1")
	err = MoveRetroItem(ctx, request)
	return persisted, err
}

func newMoveRequest(item string, from, to dbo4retrospectus.TreePosition) MoveRetroItemRequest {
	return MoveRetroItemRequest{
		Request: facade4meetingus.Request{
			MeetingID: "retro1",
			SpaceRequest: dto4spaceus.SpaceRequest{
				SpaceID: "space1",
			},
		},
		Item: item,
		From: from,
		To:   to,
	}
}

func childIDs(items []*dbo4retrospectus.RetroItem, parentID string) []string {
	for _, it := range items {
		if it.ID == parentID {
			ids := make([]string, 0, len(it.Children))
			for _, c := range it.Children {
				ids = append(ids, c.ID)
			}
			return ids
		}
	}
	return nil
}

// TestMoveRetroItem_Facade_TypeAsParent proves a root-level column move (moving a card
// between type columns) persists end-to-end. The board encodes the destination column as
// the item TYPE ("good"/"bad"), which must resolve to a real container node.
func TestMoveRetroItem_Facade_TypeAsParent(t *testing.T) {
	stored := &dbo4retrospectus.Retrospective{
		Stage: dbo4retrospectus.StageReview,
		Items: []*dbo4retrospectus.RetroItem{
			{ID: dbo4retrospectus.RetroItemTypeGood, Type: dbo4retrospectus.RetroItemTypeGood, Children: []*dbo4retrospectus.RetroItem{
				{ID: "g1", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 1"},
				{ID: "g2", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 2"},
			}},
			{ID: dbo4retrospectus.RetroItemTypeBad, Type: dbo4retrospectus.RetroItemTypeBad, Children: []*dbo4retrospectus.RetroItem{
				{ID: "b1", Type: dbo4retrospectus.RetroItemTypeBad, Title: "Bad 1"},
			}},
		},
	}

	request := newMoveRequest("g1",
		dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeGood, Index: 0},
		dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeBad, Index: 0},
	)

	persisted, err := runMoveRetroItemThroughFacade(t, stored, request)
	require.NoError(t, err)
	require.NotNil(t, persisted, "expected items to be persisted")

	assert.Equal(t, []string{"g2"}, childIDs(persisted, dbo4retrospectus.RetroItemTypeGood))
	assert.Equal(t, []string{"g1", "b1"}, childIDs(persisted, dbo4retrospectus.RetroItemTypeBad))
}

// TestMoveRetroItem_Facade_RealParentID proves grouping-under-card (real parent card ID)
// still persists end-to-end.
func TestMoveRetroItem_Facade_RealParentID(t *testing.T) {
	stored := &dbo4retrospectus.Retrospective{
		Stage: dbo4retrospectus.StageReview,
		Items: []*dbo4retrospectus.RetroItem{
			{ID: dbo4retrospectus.RetroItemTypeGood, Type: dbo4retrospectus.RetroItemTypeGood, Children: []*dbo4retrospectus.RetroItem{
				{ID: "g1", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 1"},
				{ID: "g2", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 2"},
			}},
		},
	}

	// Group g2 under card g1 (real parent ID encoding).
	request := newMoveRequest("g2",
		dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeGood, Index: 1},
		dbo4retrospectus.TreePosition{Parent: "g1", Index: 0},
	)

	persisted, err := runMoveRetroItemThroughFacade(t, stored, request)
	require.NoError(t, err)
	require.NotNil(t, persisted, "expected items to be persisted")

	assert.Equal(t, []string{"g1"}, childIDs(persisted, dbo4retrospectus.RetroItemTypeGood))
	assert.Equal(t, []string{"g2"}, childIDs(persisted[0].Children, "g1"))
}
