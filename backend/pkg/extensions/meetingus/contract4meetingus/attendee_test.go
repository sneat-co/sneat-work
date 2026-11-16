package contract4meetingus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
)

func TestAttendeeWrite(t *testing.T) {
	var zero AttendeeWrite
	if zero.Changed() || zero.Apply(context.Background(), nil) != nil {
		t.Fatal("the zero write writes")
	}
	stored := &Attendee{}
	if w := NewAttendeeWrite(stored, stored, nil); w.Changed() || w.Stored != stored || w.Attendee != stored || w.Apply(context.Background(), nil) != nil {
		t.Fatalf("%+v", w)
	}
	boom := errors.New("boom")
	calls := 0
	w := NewAttendeeWrite(nil, stored, func(context.Context, dal.ReadwriteTransaction) error { calls++; return boom })
	if !w.Changed() || w.Stored != nil || !errors.Is(w.Apply(context.Background(), nil), boom) || calls != 1 {
		t.Fatalf("%+v %d", w, calls)
	}
}
