package roomagenda4meetingus

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// PR 79 review round 3 carry-overs.

// R3-m1: a reorder is stored as roster indices, at most PersonalReorders per person.
func TestReorderStoredAsIndicesAndCapped(t *testing.T) {
	e := started(t)
	o := owners(e.view("u1"))
	if len(o) < 2 {
		t.Fatal("needs two pending turns")
	}
	rev := slices.Clone(o)
	slices.Reverse(rev)
	for i := range PersonalReorders {
		order := rev
		if i%2 == 1 {
			order = o
		}
		e.applied("u1", KindReorder, func(r *AdjustRequest) { r.Order = order })
	}
	roster := basePlan(20 * time.Minute).Roster
	n := 0
	for _, en := range e.logRecord().Entries {
		if en.Kind != agenda.AdjReorder {
			continue
		}
		n++
		if en.Order != nil || len(en.OrderIdx) != len(o) || !slices.Equal(decodeOrder(en.OrderIdx, roster), rev) && !slices.Equal(decodeOrder(en.OrderIdx, roster), o) {
			t.Fatalf("stored reorder %+v", en)
		}
	}
	if n != PersonalReorders {
		t.Fatal(n)
	}
	if v := fresh(e, "u1"); v.Allowed.Reorder || v.Timeline.Pending[0].OwnerID != rev[0] {
		t.Fatalf("%+v %+v", *v.Allowed, v.Timeline.Pending)
	}
	refusedWith(t, e.adjust("u1", KindReorder, func(r *AdjustRequest) { r.Order = o }), ReasonAdjustmentLimit)
}

func TestOrderEncoding(t *testing.T) {
	roster := []string{"a", "b"}
	if got := encodeOrder([]string{"b", "x", "a"}, roster); !slices.Equal(got, []int{1, -1, 0}) {
		t.Fatal(got)
	}
	if encodeOrder(nil, roster) != nil {
		t.Fatal("no order, no indices")
	}
	if got := decodeOrder([]int{0, 5, -1}, roster); !slices.Equal(got, []string{"a", "", ""}) {
		t.Fatal(got)
	}
	legacy := LogRecord{Entries: []LogEntry{{Seq: 1, Kind: agenda.AdjReorder, Order: []string{"x"}}, {Seq: 2, Kind: agenda.AdjReorder, OrderIdx: []int{1}}}}
	adjs := legacy.adjustments(roster)
	if !slices.Equal(adjs[0].Order, []string{"x"}) || !slices.Equal(adjs[1].Order, []string{"b"}) {
		t.Fatal(adjs)
	}
}

func TestLogBytes(t *testing.T) {
	en := LogEntry{Seq: 1, Kind: agenda.AdjPause, By: "b", UserID: "u", RequestID: "r", Digest: "d"}
	if n := entryBytes(en); n != 69 {
		t.Fatal(n)
	}
	en.OrderIdx = []int{1, 2}
	if n := entryBytes(en); n != 69+9+16 {
		t.Fatal(n)
	}
	en.OrderIdx, en.Order = nil, []string{"ab"}
	if n := entryBytes(en); n != 69+6+3 {
		t.Fatal(n)
	}
	empty := logBytes(loc, 1, LogRecord{})
	if want := len(LogKey(loc, 1).String()) + 1 + 32 + 4 + 8 + 8; empty != want {
		t.Fatal(empty, want)
	}
	if logBytes(loc, 1, LogRecord{Entries: []LogEntry{en}}) != empty+entryBytes(en) {
		t.Fatal("sum")
	}
	// the reserve covers the largest possible entry
	big := LogEntry{Seq: 1 << 30, Kind: agenda.AdjEndEarlyApprove, By: strings.Repeat("c", 128), UserID: strings.Repeat("u", 128),
		RequestID: strings.Repeat("r", 64), Digest: strings.Repeat("d", 32), OrderIdx: make([]int, maxRoster)}
	if entryBytes(big) > entryReserve {
		t.Fatal(entryBytes(big))
	}
}

// R3-m1: the byte budget is checked before the write; done keeps working
// below the hard cap.
func TestByteBudget(t *testing.T) {
	e := started(t)
	l := e.logRecord()
	for logBytes(loc, 1, l)+entryReserve <= MaxLogBytes {
		l.Seq++
		l.Entries = append(l.Entries, LogEntry{Seq: l.Seq, Kind: agenda.AdjPause, At: tStart.Add(61 * time.Second),
			By: fmt.Sprintf("c-filler-%03d-%s", l.Seq, strings.Repeat("x", 100)), UserID: strings.Repeat("u", 128),
			RequestID: fmt.Sprintf("filler-request-%04d", l.Seq), Digest: strings.Repeat("d", 32), OrderIdx: make([]int, maxRoster)})
	}
	if len(l.Entries) >= MaxAdjustments-ReservedAdjustments {
		t.Fatal("the byte budget must bind before the entry count", len(l.Entries))
	}
	e.put(LogKey(loc, 1), &l)
	refusedWith(t, e.adjust("u1", KindPause), ReasonAdjustmentLimit)
	if v := fresh(e, "u1"); v.Allowed.Pause || v.Allowed.Skip {
		t.Fatalf("%+v", *v.Allowed)
	}
	sp := speakerUser(e.view("u1"))
	if v := fresh(e, sp); !v.Allowed.Done {
		t.Fatal("done not offered under the byte budget")
	}
	e.applied(sp, KindDone)
	if r, _ := budget(nil, agenda.Result{}, "c-u1", agenda.AdjDone, tStart, HardLogBytes-entryReserve); r != "" {
		t.Fatal(r)
	}
	if r, _ := budget(nil, agenda.Result{}, "c-u1", agenda.AdjDone, tStart, HardLogBytes-entryReserve+1); r != ReasonAdjustmentLimit {
		t.Fatal("done past the hard cap", r)
	}
}

// R3-m2: after the start, a timeline computed without a pin is provisional
// and shows no final slot until a pin exists.
func TestUnpinnedTimelineAfterStartIsProvisional(t *testing.T) {
	e := newEnv(t) // nobody enters: no pin
	e.at(90 * time.Second)
	v := agendaOf(t, e, "u1")
	if v.Reason != "" || *v.PlanPinned || !v.Timeline.Provisional || len(v.Timeline.Slots) == 0 {
		t.Fatalf("%+v", v)
	}
	provisional := 0
	for _, sl := range v.Timeline.Slots {
		if sl.Final {
			t.Fatalf("final slot without a pin: %+v", sl)
		}
		if sl.Provisional && sl.ProvisionalUntil == nil {
			provisional++ // a slot the core decided, held provisional until the pin
		}
	}
	if provisional == 0 {
		t.Fatal("vacuous: no slot was decided")
	}
	// with a pin the same instant shows final slots
	p := newEnv(t)
	three(p)
	p.at(90 * time.Second)
	pv := agendaOf(t, p, "u1")
	final := false
	for _, sl := range pv.Timeline.Slots {
		final = final || sl.Final
	}
	if !*pv.PlanPinned || !final {
		t.Fatalf("pinned timeline shows no final slot: %+v", pv.Timeline.Slots)
	}
}

func outageLogs() int {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	n := 0
	for _, l := range logs.entries {
		if strings.Contains(l, "live agenda plan unavailable") {
			n++
		}
	}
	return n
}

// R3 nit: a plan-source outage logs one ERROR per room per minute, with
// the count held back.
func TestPlanOutageLogIsRateLimited(t *testing.T) {
	e := started(t)
	e.plan.Set(c.AgendaPlan{}, errors.New("plan store down"))
	before := outageLogs()
	for range 3 {
		agendaOf(t, e, "u1")
		e.clk.Add(time.Second)
	}
	if outageLogs() != before+1 {
		t.Fatal("logged more than once a minute", outageLogs()-before)
	}
	e.clk.Add(PlanLogInterval)
	agendaOf(t, e, "u1")
	if outageLogs() != before+2 {
		t.Fatal("no log after a minute")
	}
	logs.mu.Lock()
	last := logs.entries[len(logs.entries)-1]
	logs.mu.Unlock()
	if !strings.Contains(last, "(2 failures not logged") {
		t.Fatal(last)
	}
}

func TestLogLimiterEvicts(t *testing.T) {
	l := &logLimiter{rooms: map[room4meetingus.Location]*logRoom{}}
	now := tStart
	for i := range maxLogRooms {
		l.allow(room4meetingus.Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("m%d", i)}, now)
	}
	fresh := room4meetingus.Location{Product: product, SpaceID: space, MeetingID: "fresh"}
	now = now.Add(PlanLogInterval)
	l.allow(fresh, now.Add(-time.Second)) // one recent room is kept
	if ok, _ := l.allow(room4meetingus.Location{Product: product, SpaceID: space, MeetingID: "new"}, now); !ok || len(l.rooms) != 2 {
		t.Fatal(len(l.rooms))
	}
}
