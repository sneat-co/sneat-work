package provider4meetingus

import "testing"

func TestEventKindConnection(t *testing.T) {
	for k, want := range map[EventKind]bool{EventJoined: true, EventLeft: true, EventVerification: false, EventMeetingStarted: false,
		EventMeetingEnded: false, EventRecordingStarted: false, EventRecordingStopped: false, EventRecordingError: false, EventUnknown: false} {
		if k.Connection() != want {
			t.Fatal(k)
		}
	}
}
