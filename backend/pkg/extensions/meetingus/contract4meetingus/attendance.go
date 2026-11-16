package contract4meetingus

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ConnectionInterval is one closed, attributed provider connection (one
// device session) of a room participant in one epoch: the provider's join
// and leave instants. A product settles paid time from these, never from
// client clocks.
type ConnectionInterval struct {
	Epoch     int
	UserID    string
	ContactID string
	Kind      ParticipantKind
	SessionID string    // provider session id (one device connection)
	Start     time.Time // provider join time
	End       time.Time // provider leave time
}

// OpenConnection is an attributed provider join in the current epoch for
// which stored evidence has no leave. These are private transaction facts
// for the calling product. They prove neither current presence nor grants
// of access or billable time.
type OpenConnection struct {
	Epoch          int
	UserID         string
	ContactID      string
	Kind           ParticipantKind
	SessionID      string
	JoinedAt       time.Time // provider join time
	JoinReceivedAt time.Time // when Meetingus first received the evidence
}

// MeetingAttendance is the room's connection evidence of one occurrence, as
// read by AttendanceSource.
//
//   - Entered: a room record exists for the subject (someone was admitted).
//   - Final: the evidence is complete: every epoch of the room is closed and
//     no connection is open, unresolved, conflicting, overflowed, of unknown
//     duration, unattributed or otherwise anomalous. Only a Final attendance
//     may settle money; a non-final one may still change.
//   - Revision never decreases as evidence grows (a product may keep the
//     revision it settled on and ignore an equal one).
//   - Intervals: the closed, attributed connections only, sorted by (Epoch,
//     Start, SessionID). A connection no credential explains is never an
//     interval. Present (partial) even when not Final.
//   - OpenConnectionsKnown: the current open epoch's stored evidence supports
//     an enumeration of attributed joins with no observed leave. False means
//     unknown and OpenConnections is empty. True with an empty list means no
//     such join was recorded; it does not establish nobody is connected.
//   - OpenConnections: separate from Intervals, sorted by SessionID. Read
//     fresh observations in the caller's transaction.
type MeetingAttendance struct {
	Subject
	Entered   bool                 // a room record exists for the subject
	Final     bool                 // complete evidence: see above
	Revision  int64                // never decreases as evidence grows
	Intervals []ConnectionInterval // closed, attributed connections only, sorted

	OpenConnectionsKnown bool
	OpenConnections      []OpenConnection
}

// ErrInvalidAttendance: a MeetingAttendance that breaks its own invariants.
var ErrInvalidAttendance = errors.New("meetingus: invalid attendance")

func invalidAttendance(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidAttendance, fmt.Sprintf(format, args...))
}

// Validate checks the self-contained invariants: Final and intervals need
// Entered, Revision is not negative, and every interval has an epoch (>= 1),
// a user, a session, a known kind, a start and an end not before it, in
// (Epoch, Start, SessionID) order without repeats. Open evidence is only
// available for an entered, non-final room and must name a single epoch.
func (a MeetingAttendance) Validate() error {
	if !a.Entered && (a.Final || len(a.Intervals) > 0) {
		return invalidAttendance("final or intervals without a room")
	}
	if a.Revision < 0 {
		return invalidAttendance("negative revision")
	}
	for i, iv := range a.Intervals {
		switch {
		case iv.Epoch < 1:
			return invalidAttendance("interval %d: epoch", i)
		case iv.UserID == "" || iv.SessionID == "":
			return invalidAttendance("interval %d: user or session missing", i)
		case iv.Kind.Validate() != nil:
			return invalidAttendance("interval %d: kind", i)
		case iv.Start.IsZero() || iv.End.Before(iv.Start):
			return invalidAttendance("interval %d: times", i)
		}
		if i > 0 && CompareIntervals(a.Intervals[i-1], iv) >= 0 {
			return invalidAttendance("interval %d: order", i)
		}
	}
	if (a.OpenConnectionsKnown && (!a.Entered || a.Final)) || (!a.OpenConnectionsKnown && len(a.OpenConnections) != 0) {
		return invalidAttendance("open connection evidence is inconsistent")
	}
	for i, cn := range a.OpenConnections {
		switch {
		case cn.Epoch < 1 || cn.Epoch != a.OpenConnections[0].Epoch:
			return invalidAttendance("open connection %d: epoch", i)
		case cn.UserID == "" || cn.SessionID == "" || cn.Kind.Validate() != nil:
			return invalidAttendance("open connection %d: user, session or kind", i)
		case cn.JoinedAt.IsZero() || cn.JoinReceivedAt.IsZero():
			return invalidAttendance("open connection %d: times", i)
		case i > 0 && a.OpenConnections[i-1].SessionID >= cn.SessionID:
			return invalidAttendance("open connection %d: order", i)
		}
	}
	return nil
}

// CompareIntervals orders intervals by (Epoch, Start, SessionID), the order
// of MeetingAttendance.Intervals (for slices.SortFunc).
func CompareIntervals(a, b ConnectionInterval) int {
	if a.Epoch != b.Epoch {
		return cmp.Compare(a.Epoch, b.Epoch)
	}
	if c := a.Start.Compare(b.Start); c != 0 {
		return c
	}
	return strings.Compare(a.SessionID, b.SessionID)
}

// AttendanceSource is the room's READ-ONLY attendance port (implemented by
// room4meetingus.Service). A product (for example CommittedMe paid-minute
// settlement) reads it through its own transaction: it performs every read
// through tx and writes nothing, so the product's transaction fences the
// evidence it settles on. A returned error grants nothing; an unbound
// product or a malformed subject is an error.
type AttendanceSource interface {
	Attendance(ctx context.Context, tx ReadTx, s Subject) (MeetingAttendance, error)
}
