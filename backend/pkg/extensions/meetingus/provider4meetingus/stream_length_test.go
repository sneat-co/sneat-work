package provider4meetingus

import (
	"errors"
	"testing"
	"time"
)

// A show's longest legitimate stream is its 4-hour live limit plus the
// 2-minute wrap-up (askstage spec show-length-limit). It must fit the
// shared cap with a little margin. The 15000 s comparison below uses an
// UNVERIFIED assumed Daily default; this unit test proves neither that
// provider default nor actual stream termination at maxDuration.
func TestStreamCapFitsTheLongestShow(t *testing.T) {
	t.Parallel()
	if MaxStreamMaxDuration != 4*time.Hour+5*time.Minute {
		t.Fatalf("cap %v, want 4h5m", MaxStreamMaxDuration)
	}
	if MaxStreamMaxDuration >= 15000*time.Second {
		t.Fatal("the cap must stay below the unverified 15000 s reference")
	}
	r := validStart()
	// The fallback when a running stream cannot be lengthened: start every
	// show stream with the longest allowed time and stop it early.
	for _, d := range []time.Duration{4*time.Hour + 2*time.Minute, 4*time.Hour + 5*time.Minute} {
		r.MaxDuration = d
		if err := r.Validate(); err != nil {
			t.Fatalf("%v refused: %v", d, err)
		}
	}
	for _, d := range []time.Duration{4*time.Hour + 5*time.Minute + time.Second, 246 * time.Minute} {
		r.MaxDuration = d
		if !errors.Is(r.Validate(), ErrInvalidRequest) {
			t.Fatalf("over-cap duration %v accepted", d)
		}
	}
}
