package agenda4meetingus

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Topics (T1, rulings 2026-11-13 pending founder confirmation): a timeboxed item with a title and an
// optional owner who presents it but is never a gate.

// ---- wire format ------------------------------------------------------------

func topicWireInput() Input {
	return Input{Start: at(0), End: at(600), Extension: dur(120), Now: at(200),
		Plan: Plan{Slots: []PlanSlot{
			{ID: "open", Kind: KindOpening, Duration: dur(30)},
			{ID: "tA", Kind: KindTurn, Duration: dur(120), OwnerID: "A"},
			{ID: "item-1", Kind: KindTopic, Duration: dur(120), OwnerID: "M", Title: "Budget"},
			{ID: "item-2", Kind: KindTopic, Duration: dur(300), Title: "Hiring"},
			{ID: "item-3", Kind: KindTopic, Duration: dur(60), Title: "Carry-over"},
			{ID: "close", Kind: KindClosing, Duration: dur(60)}}},
		Connections: map[string][]Interval{"A": {{Start: at(-30)}}, "M": {{Start: at(-30)}}},
		Adjustments: []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(10), By: "M"}, {Seq: 2, Kind: AdjExtend, At: at(160), By: "M"}}}
}

// TestWireFormatTopicsGolden pins a topic timeline (a new file: testdata/timeline-wire.json is
// unchanged). Implementation-generated: UPDATE_GOLDEN=1 go test -run TestWireFormatTopicsGolden.
func TestWireFormatTopicsGolden(t *testing.T) {
	res := mustCompute(t, topicWireInput())
	got, _ := json.MarshalIndent(res.Timeline(), "", " ")
	got = append(got, '\n')
	path := "testdata/timeline-wire-topics.json"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Fatalf("topic wire format changed:\n%s", got)
	}
	tl := res.Timeline()
	if tl.Next == nil || tl.Next.SlotID != "item-2" || tl.Next.Kind != KindTopic || tl.Next.Title != "Hiring" || len(tl.Pending) != 0 {
		t.Fatalf("next %+v pending %+v", tl.Next, tl.Pending)
	}
}

// A turn as next keeps its old bytes: no kind, no title.
func TestNextTurnOmitsKindAndTitle(t *testing.T) {
	in := topicWireInput()
	in.Now = at(10)
	b, _ := json.Marshal(mustCompute(t, in).Timeline().Next)
	if string(b) != `{"slotId":"tA","ownerId":"A"}` {
		t.Fatalf("next %s", b)
	}
	in.Plan.Slots[1].Title = "Intro" // a titled turn shows its title, never its kind
	b, _ = json.Marshal(mustCompute(t, in).Timeline().Next)
	if string(b) != `{"slotId":"tA","ownerId":"A","title":"Intro"}` {
		t.Fatalf("next %s", b)
	}
	old, _ := json.Marshal(mustCompute(t, wireInput()).Timeline())
	if strings.Contains(string(old), `"title"`) || !strings.Contains(string(old), `"next":{"slotId":"tB","ownerId":"B"}`) {
		t.Fatalf("new fields on an existing timeline: %s", old)
	}
}

func TestTopicPlanValidation(t *testing.T) {
	in := baseInput()
	in.Plan.Slots = []PlanSlot{{ID: "k1", Kind: KindTopic, Duration: dur(10)}, {ID: "k2", Kind: KindTopic, Duration: dur(10), OwnerID: "A"},
		{ID: "k3", Kind: KindTopic, Duration: dur(10), OwnerID: "A"}, {ID: "tA", Kind: KindTurn, Duration: dur(10), OwnerID: "A"}}
	if _, err := Compute(in); err != nil {
		t.Fatalf("topics without an owner, or sharing an owner with each other or a turn, are valid: %v", err)
	}
	in.Plan.Slots[0].Duration = 0
	if _, err := Compute(in); err != ErrInvalidPlan {
		t.Fatalf("got %v", err)
	}
	in.Plan.Slots[0].Duration, in.Plan.Slots[1].ID = dur(10), "k1"
	if _, err := Compute(in); err != ErrDuplicateSlotID {
		t.Fatalf("got %v", err)
	}
}

// ---- properties -------------------------------------------------------------

// TestTopicStartIndependentOfOwnerPresence: a topic owned by someone outside the roster (the
// adversarial generator with its topics re-owned by T1/T2, voters and the master seat restricted to
// the roster, and no adjustment by them or of kind done, since a master's done legitimately depends
// on the owner being absent) gets the same slots whatever the owners' evidence: none, connected all
// along, or the adversarial evidence of another participant.
func TestTopicStartIndependentOfOwnerPresence(t *testing.T) {
	r := rand.New(rand.NewSource(1113))
	checked := 0
	for n := 0; n < 3000; n++ {
		in := advInput(r)
		owners := []string{"T1", "T2"}
		topics := 0
		for i, p := range in.Plan.Slots {
			if p.Kind == KindTopic {
				in.Plan.Slots[i].OwnerID = owners[topics%2]
				topics++
			}
		}
		if topics == 0 {
			continue
		}
		in.Voters, in.MasterEligible = []string{"A", "B", "C", "D", "E", "F"}, []string{"A", "B", "C", "D", "E", "F"}
		in.Adjustments = slices.DeleteFunc(in.Adjustments, func(a Adjustment) bool { return a.Kind == AdjDone })
		variants := []map[string][]Interval{
			{},
			{"T1": {{Start: at(-60)}}, "T2": {{Start: at(-60)}}},
			{"T1": in.Connections["A"], "T2": in.Connections["F"]},
			{"T1": {{Start: at(200), End: atp(500), EndReceivedAt: atp(560)}}},
		}
		var base []SlotResult
		for v, extra := range variants {
			x := cloneInput(in)
			for id, ivs := range extra {
				if len(ivs) > 0 {
					x.Connections[id] = ivs
				}
			}
			res := mustCompute(t, x)
			if v == 0 {
				base = res.Slots
				continue
			}
			checked++
			if !reflect.DeepEqual(base, res.Slots) {
				t.Fatalf("topic slots depend on the owners' presence (variant %d)\nbase %+v\ngot  %+v\ninput %s", v, base, res.Slots, dumpInput(x))
			}
		}
	}
	if checked < 3000 {
		t.Fatalf("property exercised too rarely: %d", checked)
	}
}

// TestTopicsOnlyPlanRunsAtCumulativeOffsets: with no adjustments a topics-only plan (an optional
// opening, topics, an optional closing) gives slots exactly at the cumulative planned offsets until
// the closing anchor C, whatever the evidence: a topic running at C is truncated, one that would get
// less than min(MinTurn, its planned duration) before C (PR 80 m1) waits and is dropped no_time at
// C, while a later topic that does fit still runs; the closing starts when the queue is empty, at C at
// the latest.
func TestTopicsOnlyPlanRunsAtCumulativeOffsets(t *testing.T) {
	r := rand.New(rand.NewSource(20261113))
	for n := 0; n < 3000; n++ {
		end := float64(600 + r.Intn(900))
		in := Input{Start: at(0), End: at(end), Grace: dur(float64(1 + r.Intn(40))), Now: at(float64(r.Intn(int(end)+200) - 60))}
		in.Plan.MinTurn = dur(float64(r.Intn(4) * 30))
		in.Plan.LateTurnDuration = dur(float64(r.Intn(2) * 60))
		if r.Intn(2) == 0 {
			in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "open", Kind: KindOpening, Duration: dur(float64(10 + r.Intn(60)))})
		}
		for k := 1 + r.Intn(6); k > 0; k-- {
			in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: fmt.Sprintf("k%d", k), Kind: KindTopic, Duration: dur(float64(30 + r.Intn(370))),
				OwnerID: topicOwners[r.Intn(len(topicOwners))], Title: fmt.Sprintf("Item %d", k)})
		}
		closeDur := 0.0
		if r.Intn(3) > 0 {
			closeDur = float64(30 + r.Intn(90))
			in.Plan.Slots = append(in.Plan.Slots, PlanSlot{ID: "close", Kind: KindClosing, Duration: dur(closeDur)})
		}
		if r.Intn(2) == 0 {
			in.Connections = map[string][]Interval{}
			for _, id := range []string{"A", "D", "E", "F"} {
				if r.Intn(2) == 0 {
					s := float64(r.Intn(int(end)) - 100)
					in.Connections[id] = []Interval{{Start: at(s), End: atp(s + float64(1+r.Intn(400))), StartReceivedAt: atp(s + float64(r.Intn(80)))}}
				}
			}
		}
		res := mustCompute(t, in)

		type want struct {
			id         string
			start, end float64
			status     string // ran, dropped
			truncated  bool
		}
		c := end - closeDur
		tt, minTurn := 0.0, in.Plan.MinTurn.Seconds()
		var exp, dropped []want
		for _, p := range in.Plan.Slots {
			if p.Kind == KindClosing {
				continue
			}
			d := p.Duration.Seconds()
			left := c - tt
			if p.Kind == KindTopic && (left <= 0 || left < min(minTurn, d)) {
				dropped = append(dropped, want{id: p.ID, start: c, end: c, status: "dropped"})
				continue
			}
			e := min(tt+d, c)
			exp = append(exp, want{id: p.ID, start: tt, end: e, status: "ran", truncated: tt+d > c})
			tt = e
		}
		if len(dropped) > 0 {
			exp, tt = append(exp, dropped...), c
		}
		if closeDur > 0 {
			exp = append(exp, want{id: "close", start: tt, end: tt + closeDur, status: "ran"})
		}
		var got []want
		for _, s := range res.Slots {
			w := want{id: s.ID, start: s.Start.Sub(epoch).Seconds(), end: s.End.Sub(epoch).Seconds(), truncated: s.Truncated}
			switch {
			case s.Status == StatusDropped && s.SkipReason == "no_time":
				w.status = "dropped"
			case s.Status == StatusPending || s.Status == StatusCurrent || s.Status == StatusDone:
				w.status = "ran"
			default:
				w.status = string(s.Status)
			}
			got = append(got, w)
		}
		if !reflect.DeepEqual(exp, got) {
			t.Fatalf("topics-only plan off the cumulative offsets\nwant %+v\ngot  %+v\ninput %s", exp, got, dumpInput(in))
		}
		for _, s := range res.Slots {
			if s.Kind == KindTopic && !strings.HasPrefix(s.Title, "Item ") {
				t.Fatalf("title not passed through: %+v", s)
			}
		}
	}
}

// PR 80 m2 in Check: the master may close an owner's topic only once the
// owner has been gone for Grace; a reconnect within Grace keeps it theirs.
func TestCheckMasterDoneNeedsOwnerGoneForGrace(t *testing.T) {
	base := func(m []Interval, now float64) Result {
		in := Input{Start: at(0), End: at(1200), Now: at(now),
			Plan:        Plan{Slots: []PlanSlot{{ID: "open", Kind: KindOpening, Duration: dur(60)}, {ID: "k1", Kind: KindTopic, Duration: dur(300), OwnerID: "M"}}},
			Connections: map[string][]Interval{"P": {{Start: at(-60)}}, "M": m},
			Adjustments: []Adjustment{{Seq: 1, Kind: AdjMasterSet, By: "P", At: at(10)}}}
		return mustCompute(t, in)
	}
	left := []Interval{{Start: at(-60), End: atp(100)}}
	back := []Interval{{Start: at(-60), End: atp(100)}, {Start: at(120)}}
	for _, c := range []struct {
		m    []Interval
		now  float64
		want Error
	}{{left, 115, ErrNotSpeaker}, {left, 129, ErrNotSpeaker}, {left, 130, ""}, {left, 140, ""}, {back, 140, ErrNotSpeaker}} {
		if got := base(c.m, c.now).Check(AdjDone, "P", nil); got != c.want {
			t.Errorf("now %v reconnect %v: %q, want %q", c.now, len(c.m) == 2, got, c.want)
		}
	}
}
