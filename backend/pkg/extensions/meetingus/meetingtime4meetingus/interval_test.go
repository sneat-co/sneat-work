package meetingtime4meetingus

import (
	"testing"
	"time"
)

func TestInterval(t *testing.T) {
	a := time.Date(2026, 11, 12, 19, 0, 0, 0, time.UTC)
	b := a.Add(time.Minute)
	r := a.Add(time.Hour)
	if (Interval{Start: a}).JoinReceived() != a {
		t.Fatal("join default")
	}
	if (Interval{Start: a, StartReceivedAt: &r}).JoinReceived() != r {
		t.Fatal("join explicit")
	}
	if _, ok := (Interval{Start: a}).LeaveReceived(); ok {
		t.Fatal("open interval has no leave")
	}
	if got, ok := (Interval{Start: a, End: &b}).LeaveReceived(); !ok || got != b {
		t.Fatal("leave default")
	}
	if got, ok := (Interval{Start: a, End: &b, EndReceivedAt: &r}).LeaveReceived(); !ok || got != r {
		t.Fatal("leave explicit")
	}
	if DefaultGrace != 30*time.Second {
		t.Fatal("grace")
	}
}
