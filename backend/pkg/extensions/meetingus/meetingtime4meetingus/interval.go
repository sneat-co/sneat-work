// Package meetingtime4meetingus holds the connection-evidence type shared by
// agenda4meetingus and attendance4meetingus, so both packages read the same
// evidence in the same encoding. It is pure and standard-library only.
package meetingtime4meetingus

import "time"

// DefaultGrace is the default tolerance for evidence that arrives late: a
// decision taken at instant B only uses evidence received by B+Grace.
const DefaultGrace = 30 * time.Second

// Interval is one device connection as reported by the provider: the half-open
// interval [Start, End) in PROVIDER time, plus when each end was RECEIVED.
//
//   - End nil means open-ended (no leave event received).
//   - StartReceivedAt nil means "received at Start" (no delay).
//   - EndReceivedAt nil means "received at End" (no delay).
//
// Attendance maths uses only the provider times; the agenda also uses the
// received times to make decisions that later evidence cannot rewrite.
type Interval struct {
	Start           time.Time  `json:"start"`
	End             *time.Time `json:"end,omitempty"`
	StartReceivedAt *time.Time `json:"startReceivedAt,omitempty"`
	EndReceivedAt   *time.Time `json:"endReceivedAt,omitempty"`
}

// JoinReceived returns when the join was received.
func (i Interval) JoinReceived() time.Time {
	if i.StartReceivedAt != nil {
		return *i.StartReceivedAt
	}
	return i.Start
}

// LeaveReceived returns when the leave was received; ok is false for an
// open-ended interval.
func (i Interval) LeaveReceived() (t time.Time, ok bool) {
	switch {
	case i.End == nil:
		return time.Time{}, false
	case i.EndReceivedAt != nil:
		return *i.EndReceivedAt, true
	}
	return *i.End, true
}
