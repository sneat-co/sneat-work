package contract4meetingus

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMeetingAttendanceValidate(t *testing.T) {
	t0 := time.Unix(1800003600, 0).UTC()
	iv := func(epoch int, user, session string, start time.Duration) ConnectionInterval {
		return ConnectionInterval{Epoch: epoch, UserID: user, ContactID: "c-" + user, Kind: KindMember, SessionID: session,
			Start: t0.Add(start), End: t0.Add(start + 45*time.Minute)}
	}
	ok := MeetingAttendance{Entered: true, Final: true, Revision: 7,
		Intervals: []ConnectionInterval{iv(1, "u1", "s1", 0), iv(1, "u2", "s2", 0), iv(1, "u1", "s0", time.Minute), iv(2, "u1", "s3", 0)}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (MeetingAttendance{}).Validate(); err != nil {
		t.Fatal("no room:", err)
	}
	if err := (MeetingAttendance{Entered: true}).Validate(); err != nil {
		t.Fatal("entered, no evidence:", err)
	}
	zeroLength := iv(1, "u1", "s1", 0)
	zeroLength.End = zeroLength.Start
	if err := (MeetingAttendance{Entered: true, Intervals: []ConnectionInterval{zeroLength}}).Validate(); err != nil {
		t.Fatal("zero-length interval:", err)
	}
	for name, mut := range map[string]func(*MeetingAttendance){
		"final without entry":     func(a *MeetingAttendance) { a.Entered = false; a.Intervals = nil },
		"intervals without entry": func(a *MeetingAttendance) { a.Entered, a.Final = false, false },
		"negative revision":       func(a *MeetingAttendance) { a.Revision = -1 },
		"epoch 0":                 func(a *MeetingAttendance) { a.Intervals[0].Epoch = 0 },
		"no user":                 func(a *MeetingAttendance) { a.Intervals[0].UserID = "" },
		"no session":              func(a *MeetingAttendance) { a.Intervals[0].SessionID = "" },
		"unknown kind":            func(a *MeetingAttendance) { a.Intervals[0].Kind = "guest" },
		"zero start":              func(a *MeetingAttendance) { a.Intervals[0].Start = time.Time{} },
		"end before start":        func(a *MeetingAttendance) { a.Intervals[0].End = a.Intervals[0].Start.Add(-time.Second) },
		"epochs unsorted":         func(a *MeetingAttendance) { a.Intervals[0].Epoch = 3 },
		"starts unsorted":         func(a *MeetingAttendance) { a.Intervals[2].Start, a.Intervals[2].End = t0.Add(-time.Hour), t0 },
		"sessions unsorted":       func(a *MeetingAttendance) { a.Intervals[0].SessionID = "s9" },
		"duplicate session":       func(a *MeetingAttendance) { a.Intervals[1].SessionID = "s1" },
	} {
		a := ok
		a.Intervals = append([]ConnectionInterval(nil), ok.Intervals...)
		mut(&a)
		err := a.Validate()
		if !errors.Is(err, ErrInvalidAttendance) || !strings.Contains(err.Error(), "attendance") {
			t.Error(name, err)
		}
	}
}
