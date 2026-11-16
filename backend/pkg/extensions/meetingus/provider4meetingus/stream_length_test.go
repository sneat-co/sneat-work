package provider4meetingus

import (
	"errors"
	"testing"
	"time"
)

// A show's longest legitimate stream is its 4-hour live limit plus the
// 2-minute wrap-up (askstage spec show-length-limit). It must fit the
// shared cap with a little margin, and the cap must stay below Daily's own
// 15000 s default so the explicit maxDuration always bounds the stream.
func TestStreamCapFitsTheLongestShow(t *testing.T) {
	if MaxStreamMaxDuration != 4*time.Hour+5*time.Minute {
		t.Fatalf("cap %v, want 4h5m", MaxStreamMaxDuration)
	}
	if MaxStreamMaxDuration >= 15000*time.Second {
		t.Fatal("the cap must stay below Daily's 15000 s default")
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
	r.MaxDuration = 4*time.Hour + 5*time.Minute + time.Second
	if !errors.Is(r.Validate(), ErrInvalidRequest) {
		t.Fatal("over the cap accepted")
	}
}
