package facade4scrumus

import (
	"testing"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
)

func TestMeetingRecordFactory_ExtensionID(t *testing.T) {
	recordFactory := MeetingRecordFactory{}
	if recordFactory.ExtensionID() != "scrumus" {
		t.Errorf("ExtensionID() = %v, want scrumus", recordFactory.ExtensionID())
	}
	// Canonical scrum meeting record path — regression guard against renames
	// (the collection was once botched into "api4meetingus").
	key := dbo4meetingus.NewMeetingKey("s1", recordFactory.ExtensionID(), "2024-01-02")
	const expectedPath = "spaces/s1/ext/scrumus/meetings/2024-01-02"
	if path := key.String(); path != expectedPath {
		t.Errorf("meeting key path = %q, want %q", path, expectedPath)
	}
}

func TestMeetingRecordFactory_NewRecord(t *testing.T) {
	recordFactory := MeetingRecordFactory{}
	record := recordFactory.NewRecordData()
	scrum := record.(*dbo4scrumus.Scrum)
	if scrum.Timer != nil {
		t.Error("Expects scrum.Timer to be nil")
		scrum.Timer = nil
	}
	meeting := record.BaseMeeting()
	if meeting.Timer != nil {
		t.Error("Expects meeting.Timer to be nil")
		meeting.Timer = nil
	}
	meeting.Timer = new(dbo4meetingus.Timer)
	if scrum.Timer == nil {
		t.Error("Expects scrum.Timer to be NOT nil")
	}
}
