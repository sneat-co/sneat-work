package roomagenda4meetingus

import (
	"slices"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
)

func hasSlot(v View, id string) bool {
	return slices.ContainsFunc(v.Timeline.Slots, func(s agenda.TimelineSlot) bool { return s.ID == id })
}

// TestLateEvidenceWithinGrace: evidence received late but within Grace
// changes the timeline provisionally, then finally, and never backdates a
// boundary.
//   - u3 joins at T-10s; the join reaches the feed at T+20s: before that the
//     plan has no turn for u3 (expected, absent); from then on it has one
//     (present at the start by the evidence received by T+30s).
//   - The first speaker leaves at T+50s; the leave reaches the feed at T+80s.
//     At T+65s the turn runs, provisional until T+90s; at T+80s it still runs
//     (the decision at the T+60s boundary waits Grace); at T+95s it is final:
//     skipped absent at T+90s, and the next turn starts at T+90s, not at
//     the boundary or the leave instant.
func TestLateEvidenceWithinGrace(t *testing.T) {
	e := newEnv(t)
	e.at(-4 * time.Minute)
	e.join("u1", 1)
	e.join("u2", 2)
	e.deliverAll()
	e.at(-10 * time.Second)
	e.join("u3", 3)
	look := func(d time.Duration) View {
		e.at(d)
		e.ag.cache.invalidate(loc)
		return e.view("u1")
	}
	if v := look(5 * time.Second); hasSlot(v, "turn-c-u3") || !slices.Contains(v.Timeline.Expected, agenda.TimelineExpected{ID: "c-u3", State: "absent"}) {
		t.Fatalf("T+5 %+v %+v", v.Timeline.Slots, v.Timeline.Expected)
	}
	e.at(20 * time.Second)
	e.deliverAll()
	if v := look(20 * time.Second); !hasSlot(v, "turn-c-u3") || !v.Timeline.Provisional {
		t.Fatalf("T+20 %+v", v.Timeline.Slots)
	}
	order := agenda.SpeakingOrder([]string{"c-u1", "c-u2", "c-u3"}, nil, meetingID)
	first := TurnSlotPrefix + order[0]
	e.at(50 * time.Second)
	e.leave(map[string]string{"c-u1": "u1", "c-u2": "u2", "c-u3": "u3"}[order[0]])
	v := look(65 * time.Second)
	if s := slotByID(t, v, first, 1); s.Status != agenda.StatusCurrent || !s.Provisional || *s.ProvisionalUntil != wireAt(90*time.Second) {
		t.Fatalf("T+65 %+v", s)
	}
	e.at(80 * time.Second)
	e.deliverAll()
	v = look(80 * time.Second)
	if s := slotByID(t, v, first, 1); s.Status != agenda.StatusCurrent || !s.Provisional || v.Timeline.Speaker != order[0] {
		t.Fatalf("T+80 %+v", s)
	}
	v = look(95 * time.Second)
	s := slotByID(t, v, first, 1)
	next := slotByID(t, v, TurnSlotPrefix+order[1], 1)
	if s.Status != agenda.StatusSkipped || s.SkipReason != "absent" || !s.Final || *s.End != wireAt(90*time.Second) ||
		next.Status != agenda.StatusCurrent || *next.Start != wireAt(90*time.Second) || v.Timeline.Speaker != order[1] {
		t.Fatalf("T+95 %+v next %+v", s, next)
	}
}
