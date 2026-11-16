package contract4meetingus

import (
	"errors"
	"testing"
	"time"
)

func TestRetimeValidate(t *testing.T) {
	sub := Subject{Product: "askstage", SpaceID: "s1", MeetingID: "m1"}
	at := time.Unix(1_800_000_000, 0)
	if err := (Retime{Subject: sub, ClosesAt: at}).Validate(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]Retime{
		"no product":  {Subject: Subject{SpaceID: "s1", MeetingID: "m1"}, ClosesAt: at},
		"no space":    {Subject: Subject{Product: "askstage", MeetingID: "m1"}, ClosesAt: at},
		"no meeting":  {Subject: Subject{Product: "askstage", SpaceID: "s1"}, ClosesAt: at},
		"zero time":   {Subject: sub},
		"fractional":  {Subject: sub, ClosesAt: at.Add(time.Millisecond)},
		"before 1970": {Subject: sub, ClosesAt: time.Unix(-5, 0)},
	} {
		if err := r.Validate(); !errors.Is(err, ErrInvalidRetime) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
