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

func TestMeetingAttendanceValidateOpenEvidence(t *testing.T) {
	joined := time.Unix(1800003600, 0).UTC()
	connection := OpenConnection{
		Epoch: 2, UserID: "u1", ContactID: "c-u1", Kind: KindMember, SessionID: "s1",
		JoinedAt: joined, JoinReceivedAt: joined.Add(time.Second),
	}
	second := connection
	second.UserID, second.Kind, second.SessionID = "u2", KindMentor, "s2"
	for name, mutate := range map[string]func(*MeetingAttendance){
		"unknown with rows": func(a *MeetingAttendance) { a.OpenConnectionsKnown = false },
		"final with rows":   func(a *MeetingAttendance) { a.Final = true },
		"no room":           func(a *MeetingAttendance) { a.Entered = false },
		"unbound epoch":     func(a *MeetingAttendance) { a.OpenConnections[0].Epoch = 0 },
		"multiple epochs":   func(a *MeetingAttendance) { a.OpenConnections[1].Epoch = 1 },
		"missing user":      func(a *MeetingAttendance) { a.OpenConnections[0].UserID = "" },
		"missing session":   func(a *MeetingAttendance) { a.OpenConnections[0].SessionID = "" },
		"unknown kind":      func(a *MeetingAttendance) { a.OpenConnections[0].Kind = "unknown" },
		"missing join":      func(a *MeetingAttendance) { a.OpenConnections[0].JoinedAt = time.Time{} },
		"missing receipt":   func(a *MeetingAttendance) { a.OpenConnections[0].JoinReceivedAt = time.Time{} },
		"duplicate session": func(a *MeetingAttendance) { a.OpenConnections[1].SessionID = "s1" },
	} {
		t.Run(name, func(t *testing.T) {
			a := MeetingAttendance{Entered: true, OpenConnectionsKnown: true, OpenConnections: []OpenConnection{connection, second}}
			if err := a.Validate(); err != nil {
				t.Fatal(err)
			}
			mutate(&a)
			if err := a.Validate(); !errors.Is(err, ErrInvalidAttendance) {
				t.Fatalf("expected invalid attendance, got %v", err)
			}
		})
	}
}
