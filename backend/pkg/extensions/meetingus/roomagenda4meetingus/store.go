package roomagenda4meetingus

import (
	"time"

	"github.com/dal-go/record"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const (
	adjustmentsCollection = "agendaAdjustments"
	logDocID              = "log"
	// MaxAdjustments bounds the adjustment log of one epoch (about 200 bytes
	// an entry: well under the 1 MiB document limit). A full log refuses
	// further adjustments with adjustment_limit; the timeline keeps working.
	MaxAdjustments = 256
)

// LogKey is .../rooms/{product~meetingID}/epochs/{e}/agendaAdjustments/log:
// the one append-only adjustment log of an epoch. Every adjustment reads and
// writes this one document, so the database's transaction conflict detection
// serialises concurrent writers.
func LogKey(loc room4meetingus.Location, epoch int) *record.Key {
	return record.NewKeyWithParentAndID(room4meetingus.EpochKey(loc, epoch), adjustmentsCollection, logDocID)
}

// LogRecord is the adjustment log of an epoch. Entries are append-only, in
// Seq order; Seq is the last sequence number issued.
type LogRecord struct {
	Seq     int        `json:"seq" firestore:"seq"`
	Entries []LogEntry `json:"entries" firestore:"entries"`
}

// LogEntry is one applied adjustment. By is the actor's contact id (what the
// agenda core sees); UserID and RequestID identify the client request for
// idempotency.
type LogEntry struct {
	Seq       int                   `json:"seq" firestore:"seq"`
	Kind      agenda.AdjustmentKind `json:"kind" firestore:"kind"`
	At        time.Time             `json:"at" firestore:"at"`
	By        string                `json:"by" firestore:"by"`
	UserID    string                `json:"userID" firestore:"userID"`
	RequestID string                `json:"requestID" firestore:"requestID"`
	Order     []string              `json:"order,omitempty" firestore:"order,omitempty"`
}

func (l LogRecord) adjustments() []agenda.Adjustment {
	out := make([]agenda.Adjustment, len(l.Entries))
	for i, e := range l.Entries {
		out[i] = agenda.Adjustment{Seq: e.Seq, Kind: e.Kind, At: e.At, By: e.By, Order: e.Order}
	}
	return out
}

func (l LogRecord) find(userID, requestID string) (LogEntry, bool) {
	for _, e := range l.Entries {
		if e.UserID == userID && e.RequestID == requestID {
			return e, true
		}
	}
	return LogEntry{}, false
}

func (l LogRecord) lastAt() time.Time {
	if len(l.Entries) == 0 {
		return time.Time{}
	}
	return l.Entries[len(l.Entries)-1].At
}
