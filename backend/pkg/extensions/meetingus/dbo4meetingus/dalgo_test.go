package dbo4meetingus

import (
	"testing"
)

func TestMeetingsCollection(t *testing.T) {
	// The canonical collection name for meeting records — a regression guard against
	// accidental global renames (the collection was once botched into "api4meetingus").
	if MeetingsCollection != "meetings" {
		t.Errorf("MeetingsCollection = %q, want %q", MeetingsCollection, "meetings")
	}
}

func TestNewMeetingKey(t *testing.T) {
	key := NewMeetingKey("space1", "scrumus", "2024-01-02")
	const expected = "spaces/space1/ext/scrumus/meetings/2024-01-02"
	if path := key.String(); path != expected {
		t.Errorf("NewMeetingKey() path = %q, want %q", path, expected)
	}
}
