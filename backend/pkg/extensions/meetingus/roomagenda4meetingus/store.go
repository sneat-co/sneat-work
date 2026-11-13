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
	// MaxAdjustments bounds the adjustment log of one epoch (about 300 bytes
	// an entry: well under the 1 MiB document limit). A full log refuses
	// further adjustments with adjustment_limit; the timeline keeps working.
	MaxAdjustments = 256
	// ReservedAdjustments of the log are kept for votes, done and early-end
	// proposals: no other kind may fill the log beyond MaxAdjustments -
	// ReservedAdjustments (PR 79 M1).
	ReservedAdjustments = 32
	// PersonalAdjustments is how many adjustments one person may store per
	// epoch (votes excepted: a capped person can still vote, so their limit
	// never blocks an early end the others want) (PR 79 M1).
	PersonalAdjustments = 40
	// MasterSetCooldown is how often one person may take the master seat.
	MasterSetCooldown = 30 * time.Second
)

// reserved kinds may use the reserved part of the log.
func reserved(k agenda.AdjustmentKind) bool {
	return k == agenda.AdjEndEarlyApprove || k == agenda.AdjEndEarlyDecline || k == agenda.AdjDone || k == agenda.AdjEndEarlyRequest
}

func vote(k agenda.AdjustmentKind) bool {
	return k == agenda.AdjEndEarlyApprove || k == agenda.AdjEndEarlyDecline
}

// budget is the room's refusal of kind by "by" at now given the stored
// adjustments: adjustment_limit, with the wait for a master_set cooldown.
// One person's limit refuses only that person.
func budget(adjs []agenda.Adjustment, by string, kind agenda.AdjustmentKind, now time.Time) (string, time.Duration) {
	mine := 0
	var lastSet time.Time
	for _, a := range adjs {
		if a.By != by {
			continue
		}
		mine++
		if a.Kind == agenda.AdjMasterSet && a.At.After(lastSet) {
			lastSet = a.At
		}
	}
	switch {
	case len(adjs) >= MaxAdjustments,
		!reserved(kind) && len(adjs) >= MaxAdjustments-ReservedAdjustments,
		!vote(kind) && mine >= PersonalAdjustments:
		return ReasonAdjustmentLimit, 0
	case kind == agenda.AdjMasterSet && !lastSet.IsZero() && now.Sub(lastSet) < MasterSetCooldown:
		return ReasonAdjustmentLimit, MasterSetCooldown - now.Sub(lastSet)
	}
	return "", 0
}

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
	// Digest is the request body's digest: a replay with another body is
	// invalid_request (PR 79 m2).
	Digest string `json:"digest" firestore:"digest"`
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
