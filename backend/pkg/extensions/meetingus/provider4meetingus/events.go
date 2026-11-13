package provider4meetingus

import (
	"errors"
	"net/http"
	"time"
)

// EventKind is the provider-neutral kind of a webhook event.
type EventKind string

const (
	// EventVerification is the provider's signed, account-level verification
	// envelope: it names no room and carries nothing to store.
	EventVerification     EventKind = "verification"
	EventJoined           EventKind = "participant_joined"
	EventLeft             EventKind = "participant_left"
	EventMeetingStarted   EventKind = "meeting_started"
	EventMeetingEnded     EventKind = "meeting_ended"
	EventRecordingStarted EventKind = "recording_started"
	EventRecordingStopped EventKind = "recording_stopped"
	EventRecordingError   EventKind = "recording_error"
	// EventUnknown is any other provider type: kept, never acted on.
	EventUnknown EventKind = "unknown"
)

// Connection reports whether the kind is a participant connection event.
func (k EventKind) Connection() bool { return k == EventJoined || k == EventLeft }

// Event is a provider webhook event in neutral form. It holds only the fields
// the room needs: never a display name, a token or any free-form payload.
//
// Times are PROVIDER times. JoinedAt is the connection's join instant (set by
// both join and leave events when the provider reports it); LeftAt is the
// leave instant of a leave event (JoinedAt plus the reported duration, or the
// event time when DurationKnown is false).
type Event struct {
	ID            string
	Kind          EventKind
	Type          string // the provider's type name, sanitised ("" when unusable)
	Room          string // the provider room name ("" when absent or malformed)
	At            time.Time
	UserID        string // the provider user id, "{alias}-{slot}" for group rooms
	SessionID     string
	MeetingID     string
	RecordingID   string
	JoinedAt      time.Time
	LeftAt        time.Time
	DurationKnown bool
	// Problem is non-empty when the event could not be fully parsed: it names
	// the first missing or malformed field. Such an event is still kept.
	Problem string
}

// ErrUnauthenticated is returned by a WebhookVerifier for a delivery whose
// signature, timestamp or headers do not verify.
var ErrUnauthenticated = errors.New("provider4meetingus: webhook not authenticated")

// WebhookVerifier authenticates one webhook delivery (signature, timestamp
// tolerance, header shape) and names the provider account whose secret signed
// it. It compares in constant time and never logs the body or a secret.
type WebhookVerifier interface {
	Verify(body []byte, header http.Header, now time.Time) (account string, err error)
}

// EventParser turns a webhook body into an Event. It never fails: a body it
// cannot fully read yields an Event with Problem set (and Room set whenever
// the room name itself was readable).
type EventParser interface {
	ParseEvent(body []byte) Event
}
