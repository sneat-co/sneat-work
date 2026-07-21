package facade4retrospectus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
)

func TestNewSpaceKey(t *testing.T) {
	spaceID := coretypes.SpaceID("s1")
	key := newSpaceKey(spaceID)
	if key.ID != string(spaceID) {
		t.Errorf("key.ID = %v, want %v", key.ID, spaceID)
	}
}

func TestMeetingRecordFactory(t *testing.T) {
	f := MeetingRecordFactory{}
	if f.ExtensionID() != "retrospectus" {
		t.Errorf("ExtensionID() = %v, want retrospectus", f.ExtensionID())
	}
	// Canonical retrospective meeting record path — regression guard against renames.
	key := dbo4meetingus.NewMeetingKey("s1", f.ExtensionID(), "m1")
	const expectedPath = "spaces/s1/ext/retrospectus/meetings/m1"
	if path := key.String(); path != expectedPath {
		t.Errorf("meeting key path = %q, want %q", path, expectedPath)
	}
	if f.NewRecordData() == nil {
		t.Error("NewRecordData() returned nil")
	}
}
