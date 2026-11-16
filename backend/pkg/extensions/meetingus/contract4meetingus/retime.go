package contract4meetingus

import (
	"context"
	"errors"
	"time"
)

// MaxRetimeAhead bounds how far ahead a re-timed room may close: the
// provider's own room lifetime cap (provider4meetingus.MaxRoomLifetime).
const MaxRetimeAhead = 24 * time.Hour

var (
	// ErrInvalidRetime: the subject or the close time is malformed, or the
	// close time is not after now or more than MaxRetimeAhead ahead.
	ErrInvalidRetime = errors.New("meetingus: invalid room re-time")
	// ErrRetimeNotAllowed: the product's binding does not allow re-timing.
	ErrRetimeNotAllowed = errors.New("meetingus: re-timing is not allowed for this product")
	// ErrRoomNotOpen: the room's current epoch is not open (closing, or
	// past its close); a closed room is never reopened by a re-time.
	ErrRoomNotOpen = errors.New("meetingus: the room is not open")
)

// Retime moves the close of the meeting's open room to ClosesAt (whole
// seconds). Entry stays open until the close: a re-timed room has no
// informal extension. It is an absolute value, so sending it again is safe.
type Retime struct {
	Subject
	ClosesAt time.Time
}

// Validate checks the subject's ids and a whole-second close after 1970. The
// bound against the clock is the room's (RoomTiming).
func (r Retime) Validate() error {
	if r.Product == "" || r.SpaceID == "" || r.MeetingID == "" || r.ClosesAt.Unix() <= 0 || r.ClosesAt.Nanosecond() != 0 {
		return ErrInvalidRetime
	}
	return nil
}

// RoomTiming is the product's port to move an open room's close (a show's
// go-live, extension or early end). It is opt-in per product binding; a
// group product (CommittedMe) does not use it.
type RoomTiming interface {
	// Retime moves the provider room's expiry first (read back, failing
	// closed), then the epoch's close, and queues the epoch for a sweep. It
	// returns the close now in force.
	Retime(ctx context.Context, r Retime) (time.Time, error)
}
