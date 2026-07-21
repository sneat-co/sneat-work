package facade4retrospectus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/dbo4retrospectus"
	"github.com/stretchr/testify/assert"
)

// TestGroupRetroItemsByType pins the review-start item shape: a flat list of typed
// user items must be grouped under per-type container nodes whose ID equals the type.
// This is the "type-as-parent" structure the review board and MoveRetroItem assume.
func TestGroupRetroItemsByType(t *testing.T) {
	now := time.Now()

	t.Run("groups_flat_items_into_type_containers", func(t *testing.T) {
		flat := []*dbo4retrospectus.RetroItem{
			{ID: "g1", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 1", Created: now},
			{ID: "b1", Type: dbo4retrospectus.RetroItemTypeBad, Title: "Bad 1", Created: now},
			{ID: "g2", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 2", Created: now},
		}

		containers := groupRetroItemsByType(flat)

		byID := make(map[string]*dbo4retrospectus.RetroItem, len(containers))
		for _, c := range containers {
			byID[c.ID] = c
		}

		good := byID[dbo4retrospectus.RetroItemTypeGood]
		if assert.NotNil(t, good, "expected a 'good' container") {
			assert.Len(t, good.Children, 2)
			assert.Equal(t, "g1", good.Children[0].ID)
			assert.Equal(t, "g2", good.Children[1].ID)
			// Container itself carries the type and no top-level type on children needed for grouping,
			// but child items keep their own type for downstream counting.
			assert.Equal(t, dbo4retrospectus.RetroItemTypeGood, good.Type)
		}

		bad := byID[dbo4retrospectus.RetroItemTypeBad]
		if assert.NotNil(t, bad, "expected a 'bad' container") {
			assert.Len(t, bad.Children, 1)
			assert.Equal(t, "b1", bad.Children[0].ID)
		}
	})

	t.Run("preserves_insertion_order_of_types", func(t *testing.T) {
		flat := []*dbo4retrospectus.RetroItem{
			{ID: "b1", Type: dbo4retrospectus.RetroItemTypeBad, Title: "Bad 1", Created: now},
			{ID: "g1", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 1", Created: now},
		}
		containers := groupRetroItemsByType(flat)
		assert.Len(t, containers, 2)
		assert.Equal(t, dbo4retrospectus.RetroItemTypeBad, containers[0].ID)
		assert.Equal(t, dbo4retrospectus.RetroItemTypeGood, containers[1].ID)
	})

	t.Run("empty_input_yields_no_containers", func(t *testing.T) {
		assert.Empty(t, groupRetroItemsByType(nil))
	})

	t.Run("resulting_tree_supports_column_move_by_type", func(t *testing.T) {
		// End-to-end: after grouping, a root-level column move (type-as-parent) must
		// resolve because the type name is now a real container node ID.
		flat := []*dbo4retrospectus.RetroItem{
			{ID: "g1", Type: dbo4retrospectus.RetroItemTypeGood, Title: "Good 1", Created: now},
			{ID: "b1", Type: dbo4retrospectus.RetroItemTypeBad, Title: "Bad 1", Created: now},
		}
		containers := groupRetroItemsByType(flat)

		// Move g1 from "good" column to "bad" column (type-as-parent encoding).
		err := dbo4retrospectus.MoveRetroItem(containers,
			"g1",
			dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeGood, Index: 0},
			dbo4retrospectus.TreePosition{Parent: dbo4retrospectus.RetroItemTypeBad, Index: 0},
		)
		assert.NoError(t, err)
	})
}
