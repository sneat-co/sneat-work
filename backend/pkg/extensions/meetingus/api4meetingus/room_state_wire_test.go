package api4meetingus

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// TestRoomStateLifecycleWire pins the room_state body for each lifecycle
// state (F11): new golden file, the earlier fields unchanged.
func TestRoomStateLifecycleWire(t *testing.T) {
	setupMockVerify(t)
	at := time.Unix(1800000000, 0).UTC()
	sched := func(s room4meetingus.StateResult) room4meetingus.StateResult {
		s.OpensAt, s.StartsAt, s.EndsAt, s.ClosesAt = at.Add(-5*time.Minute), at, at.Add(20*time.Minute), at.Add(30*time.Minute)
		return s
	}
	cases := []struct {
		name  string
		state room4meetingus.StateResult
	}{
		{"not_open", sched(room4meetingus.StateResult{Reason: c.ReasonOpensLater, Class: c.ClassPolicy, Label: room4meetingus.LabelNone,
			Lifecycle: room4meetingus.LifecycleNotOpen, RetryAfter: 90*time.Second + time.Millisecond})},
		{"open", sched(room4meetingus.StateResult{Open: true, Present: 1, PresenceKnown: true, Label: room4meetingus.LabelJoin,
			Lifecycle: room4meetingus.LifecycleOpen})},
		{"closing", sched(room4meetingus.StateResult{Reason: c.ReasonEnded, Class: c.ClassPolicy, Label: room4meetingus.LabelNone,
			Lifecycle: room4meetingus.LifecycleClosing})},
		{"closed", sched(room4meetingus.StateResult{Reason: c.ReasonEnded, Class: c.ClassPolicy, Label: room4meetingus.LabelNone,
			Lifecycle: room4meetingus.LifecycleClosed})},
		{"cancelled", sched(room4meetingus.StateResult{Reason: c.ReasonCancelled, Class: c.ClassPolicy, Label: room4meetingus.LabelNone,
			Lifecycle: room4meetingus.LifecycleCancelled})},
		{"moved", sched(room4meetingus.StateResult{Reason: c.ReasonOpensLater, Class: c.ClassPolicy, Label: room4meetingus.LabelNone,
			Lifecycle: room4meetingus.LifecycleMoved, RetryAfter: time.Hour})},
		{"revoked", room4meetingus.StateResult{Reason: c.ReasonRevokedMisconduct, Class: c.ClassPolicy, Label: room4meetingus.LabelNone}},
	}
	out := map[string]json.RawMessage{}
	f := &fakeRoom{}
	r := routes(f)
	for _, tc := range cases {
		f.state = tc.state
		rec := call(t, r[RoomStatePath], `{"product":"commitius","spaceID":"s1","meetingID":"m1"}`)
		if rec.Code != 200 {
			t.Fatal(tc.name, rec.Code)
		}
		out[tc.name] = json.RawMessage(rec.Body.Bytes())
	}
	got, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	const path = "testdata/room-state-lifecycle-wire.json"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s changed (regenerate with UPDATE_GOLDEN=1 after a deliberate wire change):\n%s", path, got)
	}
}
