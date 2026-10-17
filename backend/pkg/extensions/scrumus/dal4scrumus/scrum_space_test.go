package dal4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestNewScrumSpaceKey(t *testing.T) {
	spaceID := coretypes.SpaceID("s1")
	key := NewScrumSpaceKey(spaceID)
	if key.ID != ScrumusModuleID {
		t.Errorf("key.ID = %v, want %v", key.ID, ScrumusModuleID)
	}
}

func TestNewScrumSpaceEntry(t *testing.T) {
	spaceID := coretypes.SpaceID("s1")
	entry := NewScrumSpaceEntry(spaceID)
	if entry.ID != ScrumusModuleID {
		t.Errorf("entry.ID = %v, want %v", entry.ID, ScrumusModuleID)
	}
	if entry.Data == nil {
		t.Error("entry.Data is nil")
	}
}

func TestGetScrumSpace(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	tx := mock_dal.NewMockReadTransaction(ctrl)
	spaceID := coretypes.SpaceID("s1")

	tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r record.Record) error {
		return errors.New("not found")
	})

	entry, err := GetScrumSpace(context.Background(), tx, spaceID)
	assert.Error(t, err)
	assert.Equal(t, ScrumusModuleID, entry.ID)
}
