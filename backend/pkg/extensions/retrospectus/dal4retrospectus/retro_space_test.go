package dal4retrospectus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/retrospectus/const4retrospectus"
	"go.uber.org/mock/gomock"
)

func TestNewRetroSpaceKey(t *testing.T) {
	spaceID := coretypes.SpaceID("s1")
	key := NewRetroSpaceKey(spaceID)
	if key.ID != const4retrospectus.ExtensionID {
		t.Errorf("key.ID = %v, want %v", key.ID, const4retrospectus.ExtensionID)
	}
}

func TestNewRetroSpaceEntry(t *testing.T) {
	spaceID := coretypes.SpaceID("s1")
	entry := NewRetroSpaceEntry(spaceID)
	if entry.ID != string(const4retrospectus.ExtensionID) {
		t.Errorf("entry.ID = %v, want %v", entry.ID, const4retrospectus.ExtensionID)
	}
	if entry.Data == nil {
		t.Error("entry.Data is nil")
	}
}

func TestGetRetroSpaceEntry(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockTx := mock_dal.NewMockReadTransaction(ctrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)

	spaceID := coretypes.SpaceID("s1")
	entry, err := GetRetroSpaceEntry(context.Background(), mockTx, spaceID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry.ID != string(const4retrospectus.ExtensionID) {
		t.Errorf("entry.ID = %v, want %v", entry.ID, const4retrospectus.ExtensionID)
	}
}
