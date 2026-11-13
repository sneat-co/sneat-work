package room4meetingus

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func (e *env) room() RoomRecord {
	e.t.Helper()
	var r RoomRecord
	if !e.get(RoomKey(loc), &r) {
		e.t.Fatal("no room")
	}
	return r
}

// Before the room opens it follows the schedule: nothing exists to close.
func TestScheduleChangeBeforeOpening(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart.Add(-10 * time.Minute))
	e.sched.Move("rev2", time.Hour)
	if res := e.enter("u1", 1); res.Reason != c.ReasonOpensLater || !res.OpensAt.Equal(tStart.Add(55*time.Minute)) {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleNotOpen || s.RetryAfter != 65*time.Minute {
		t.Fatalf("%+v", s)
	}
	e.sched.Cancel()
	if res := e.enter("u1", 2); res.Reason != c.ReasonCancelled {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleCancelled || s.Reason != c.ReasonCancelled {
		t.Fatalf("%+v", s)
	}
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	if e.tr.providerCalls() != 0 || e.roomExists() {
		t.Fatal("a session before its opening touched the provider")
	}
}

// After opening, a cancellation closes the epoch (cancelled) for everyone.
func TestCancelledAfterOpening(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Cancel()
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	out, err := e.svc.SweepRoom(e.ctx, loc) // already closed: nothing more to do
	if err != nil || out.State != GateClosed || out.CloseReason != CloseCancelled || out.Transitions != 0 {
		t.Fatal(out, err)
	}
	e.assertClosed(1, CloseCancelled)
	if e.fake.RoomCount() != 0 {
		t.Fatal("provider room left")
	}
	if res := e.enter("u1", 3); res.Reason != c.ReasonCancelled {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleCancelled || s.Reason != c.ReasonCancelled || s.Open {
		t.Fatalf("%+v", s)
	}
	// a cancellation that a sweep found first is shown as cancelled, also
	// to a schedule that is no longer cancelled (the room never reopens)
	e.sched.Set(baseSchedule(), nil)
	if s := e.state("u1"); s.Lifecycle != LifecycleCancelled || s.Reason != c.ReasonCancelled {
		t.Fatalf("%+v", s)
	}
	if res := e.enter("u1", 4); res.Reason != c.ReasonCancelled {
		t.Fatalf("%+v", res)
	}
}

// Review M4 (ruling pending owner confirmation): a move of an occurrence
// whose room is open never closes or re-times the live call. The sweep
// records the pending revision; the epoch keeps its own times (entry, State
// and its deadline) and closes normally; then the new revision opens a new
// epoch under a new provider room at its new time.
func TestMoveDuringALiveCallWaitsForTheClose(t *testing.T) {
	e, sess, _ := twoConnected(t)
	first := e.gate(1).RoomName
	created := e.room().CreatedAt
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", time.Hour)
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	if g := e.gate(1); g.State != GateOpen || g.PendingRevision != "rev2" || e.fake.RoomCount() != 1 || e.present(first) != 2 {
		t.Fatalf("a move cut the live call: %+v", g)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen || !s.Open || !s.ClosesAt.Equal(tStart.Add(30*time.Minute)) {
		t.Fatalf("%+v", s)
	}
	// a reconnect still enters the live epoch, on its old times
	e.leave(sess[0])
	if res := e.mustAdmit("u1", 3); res.RoomURL != "https://fake.daily.test/"+first || e.room().CurrentEpoch != 1 {
		t.Fatalf("%+v", res)
	}
	// it closes at its own deadline (ended), not moved
	e.clk.Set(tStart.Add(30 * time.Minute))
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEnded)
	// then the new revision applies: opens_later until its opening
	if res := e.enter("u1", 4); res.Reason != c.ReasonOpensLater || !res.OpensAt.Equal(tStart.Add(55*time.Minute)) {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleMoved || s.RetryAfter != 25*time.Minute {
		t.Fatalf("%+v", s)
	}
	e.clk.Set(tStart.Add(55 * time.Minute))
	res := e.mustAdmit("u1", 5)
	g := e.gate(2)
	if r := e.room(); r.CurrentEpoch != 2 || !r.CreatedAt.Equal(created) || g.RoomName == first || g.OccurrenceRevision != "rev2" ||
		!g.EndsAt.Equal(tStart.Add(80*time.Minute)) || eventTypes(g) != "opened:" {
		t.Fatalf("%+v %+v", r, g)
	}
	e.join(res)
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen || !s.ClosesAt.Equal(tStart.Add(90*time.Minute)) {
		t.Fatalf("%+v", s)
	}
	if _, ok := e.sweepQueued(1); ok {
		t.Fatal("epoch 1 queued")
	}
	if _, ok := e.sweepQueued(2); !ok {
		t.Fatal("epoch 2 not queued")
	}
}

// An entry past the live epoch's own deadline, with a move pending, closes
// the old epoch (ended) itself and opens the next one in the same
// transaction; the sweep then cleans the old provider room.
func TestEntryAfterTheDeadlineOpensTheMovedEpoch(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", 15*time.Minute) // new window 09:10..09:45
	e.clk.Set(tStart.Add(30 * time.Minute))
	e.mustAdmit("u1", 3)
	if g := e.gate(1); g.State != GateClosing || g.CloseReason != CloseEnded {
		t.Fatalf("%+v", g)
	}
	if sr, ok := e.sweepQueued(1); !ok || !sr.DueAt.Equal(e.clk.Now()) {
		t.Fatal(sr, ok)
	}
	if e.fake.RoomCount() != 1 { // the old room expired at its deadline
		t.Fatal(e.fake.RoomCount())
	}
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEnded)
	if g := e.gate(2); g.State != GateOpen || len(g.Credentials) != 1 || g.OccurrenceRevision != "rev2" {
		t.Fatalf("%+v", g)
	}
	if res := e.enter("u1", 1); res.Outcome != OutcomeAlreadyIssued {
		t.Fatalf("%+v", res)
	}
}

// A live epoch whose occurrence moved and then moved back: nothing pending,
// nothing closed, no new epoch.
func TestMovedBackWhileLive(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", 0)
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	if g := e.gate(1); g.PendingRevision != "rev2" || g.State != GateOpen {
		t.Fatalf("%+v", g)
	}
	e.sched.Set(baseSchedule(), nil)
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	if g := e.gate(1); g.PendingRevision != "" || g.State != GateOpen {
		t.Fatalf("%+v", g)
	}
	e.mustAdmit("u1", 3)
	if e.room().CurrentEpoch != 1 {
		t.Fatal(e.room())
	}
}

// A move whose new end is already past (now would be in the new extension)
// does not end the live call either: entry keeps the live epoch's times.
func TestMoveIntoTheExtensionKeepsTheLiveCall(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", -16*time.Minute) // the new end is T+4
	if res := e.mustAdmit("u1", 3); res.Outcome != OutcomeAdmitted {
		t.Fatalf("%+v", res)
	}
	if g := e.gate(1); g.State != GateOpen || e.room().CurrentEpoch != 1 {
		t.Fatalf("%+v", g)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen || !s.EndsAt.Equal(tStart.Add(20*time.Minute)) {
		t.Fatalf("%+v", s)
	}
}

// A move between an entry's transactions (the product did not refuse it)
// does not refuse the entrant: the epoch they are entering is live.
func TestMoveBetweenTransactionsAdmits(t *testing.T) {
	for _, window := range []string{"tx1-tx2", "tx2-tx3"} {
		e := newEnv(t)
		e.clk.Set(tStart)
		hook := func() { e.sched.Move("rev2", time.Hour) }
		if window == "tx1-tx2" {
			e.svc.hooks.afterTx1 = hook
		} else {
			e.svc.hooks.afterMint = hook
		}
		if res := e.enter("u1", 1); res.Outcome != OutcomeAdmitted || e.gate(1).OccurrenceRevision != "rev1" {
			t.Fatalf("%s: %+v", window, res)
		}
	}
}

// Rollovers are bounded: past MaxEpochs the room refuses (fail closed).
func TestRolloverBound(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	for i := 1; i <= MaxEpochs; i++ {
		e.sched.Move("rev"+string(rune('a'+i)), 0)
		e.mustAdmit("u1", i)
		g := e.gate(i)
		g.State, g.CloseReason = GateClosed, CloseEnded // closed normally
		e.put(EpochKey(loc, i), &g)
	}
	if e.room().CurrentEpoch != MaxEpochs {
		t.Fatal(e.room())
	}
	e.sched.Move("revz", 0)
	if res := e.enter("u1", MaxEpochs+1); res.Reason != c.ReasonProviderUnavailable {
		t.Fatalf("%+v", res)
	}
	if g := e.gate(MaxEpochs); g.State != GateClosed || g.CloseReason != CloseEnded {
		t.Fatalf("%+v", g)
	}
}

// The sweep never closes a room on a schedule it cannot read or trust.
func TestSweepScheduleUnavailable(t *testing.T) {
	for name, set := range map[string]func(e *env){
		"read fails": func(e *env) { e.sched.Set(baseSchedule(), errors.New("schedule down")) },
		"invalid": func(e *env) {
			s := baseSchedule()
			s.OccurrenceRevision, s.Cancelled = "", true
			e.sched.Set(s, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			e.clk.Set(tStart.Add(5 * time.Minute))
			set(e)
			if out, err := e.svc.SweepRoom(e.ctx, loc); err != nil || out.State != GateOpen || out.Transitions != 0 {
				t.Fatal(out, err)
			}
		})
	}
}

// ScheduleChangedInTx: a cancellation, or a move of a room that is not
// live, queues the current epoch due now in the caller's transaction (reads
// first, one write); a move of a live epoch is refused with ErrRoomOpen
// (carrying its ClosesAt) and writes nothing; a room nobody entered gets no
// write.
func TestScheduleChangedInTx(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	run := func(l Location, ch c.ScheduleChange) error {
		ch.Subject = c.Subject{Product: l.Product, SpaceID: l.SpaceID, MeetingID: l.MeetingID}
		return facade.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return e.svc.ScheduleChangedInTx(ctx, tx, ch)
		})
	}
	move := c.ScheduleChange{Revision: "rev2"}
	if err := run(loc, move); err != nil || e.has(SweepKey(loc, 1)) {
		t.Fatal(err)
	}
	for _, bad := range []error{run(Location{}, move), run(Location{Product: "other", SpaceID: space, MeetingID: "m"}, move),
		run(loc, c.ScheduleChange{}), run(loc, c.ScheduleChange{Revision: strings.Repeat("r", 129)})} {
		if !errors.Is(bad, ErrInvalidRequest) {
			t.Fatal(bad)
		}
	}
	e.mustAdmit("u1", 1)
	e.clk.Add(10 * time.Second)
	queued, _ := e.sweepQueued(1)
	err := run(loc, move)
	var open *c.RoomOpenError
	if !errors.Is(err, c.ErrRoomOpen) || !errors.As(err, &open) || !open.ClosesAt.Equal(e.gate(1).ClosesAt) || !strings.Contains(err.Error(), "2027-01-15T09:30:00Z") {
		t.Fatal(err)
	}
	if sr, _ := e.sweepQueued(1); !sr.DueAt.Equal(queued.DueAt) {
		t.Fatal("a refused move wrote", sr)
	}
	for _, ch := range []c.ScheduleChange{{Revision: "rev1"}, {Cancelled: true}} { // not a move, or a cancellation
		if err := run(loc, ch); err != nil {
			t.Fatal(ch, err)
		}
		if sr, ok := e.sweepQueued(1); !ok || !sr.DueAt.Equal(e.clk.Now()) {
			t.Fatal(sr, ok)
		}
	}
	for _, n := range []int{1, 2} { // the room or the gate cannot be read
		e.db.fault = failNth("read", []string{"~" + meetingID + "$", "/epochs/1$"}[n-1], 1)
		if err := run(loc, move); err == nil {
			t.Fatal(n, "read error")
		}
	}
	e.db.fault = nil
	// the poke makes the next Tick sweep it; nothing changed, so it is
	// queued again at its regular due time
	if r := e.tick(); r.Swept != 1 || r.Transitions != 0 {
		t.Fatalf("%+v", r)
	}
	// past the live epoch's deadline a move is accepted (the room is closing)
	e.clk.Set(tStart.Add(30 * time.Minute))
	if err := run(loc, move); err != nil {
		t.Fatal(err)
	}
}

// Concurrent entries and sweeps at the live epoch's deadline, with a move
// pending, agree on one rollover: one epoch 2, the old epoch closed once.
func TestConcurrentRollover(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", 15*time.Minute)
	e.clk.Set(tStart.Add(30 * time.Minute))
	var wg sync.WaitGroup
	results := make([]EnterResult, 4)
	errs := make([]error, 6)
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i >= 4 {
				_, errs[i] = e.svc.Tick(e.ctx)
				return
			}
			results[i], errs[i] = e.svc.Enter(e.ctx, EnterRequest{UserID: []string{"u1", "u2"}[i%2], Location: loc, RequestID: rid(20 + i), Role: c.RoleParticipant})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatal(i, err)
		}
	}
	e.clk.Add(time.Second)
	e.tick()
	e.assertClosed(1, CloseEnded)
	if e.room().CurrentEpoch != 2 || e.has(EpochKey(loc, 3)) {
		t.Fatal(e.room())
	}
	for i, r := range results {
		if r.Outcome == OutcomeAdmitted && r.RoomURL != "https://fake.daily.test/"+e.gate(2).RoomName {
			t.Fatal(i, r)
		}
	}
	if g := e.gate(1); strings.Count(eventTypes(g), "closing:") != 1 {
		t.Fatal(eventTypes(g))
	}
}

var subj = c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}

// A new occurrence revision after the room ended is a new occurrence: it
// opens a new epoch at its new time; the ended room is never re-entered.
func TestNewRevisionAfterTheEnd(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(30 * time.Minute))
	e.tick()
	e.assertClosed(1, CloseEnded)
	e.sched.Move("rev2", 24*time.Hour)
	if res := e.enter("u1", 3); res.Reason != c.ReasonOpensLater {
		t.Fatalf("%+v", res)
	}
	e.clk.Set(tStart.Add(24 * time.Hour))
	e.mustAdmit("u1", 4)
	if e.room().CurrentEpoch != 2 || e.gate(1).State != GateClosed || e.gate(1).CloseReason != CloseEnded {
		t.Fatal(e.room(), e.gate(1).CloseReason)
	}
}

// recheck: an admission for another revision than the schedule's (the live
// epoch closed and the move applied between the transactions) is moved.
func TestRecheckMoved(t *testing.T) {
	g := &GateRecord{State: GateOpen, OccurrenceRevision: "rev1", ClosesAt: tStart.Add(time.Hour), EndsAt: tStart.Add(time.Hour)}
	adm := &AdmissionRecord{OccurrenceRevision: "rev1", Deadline: tStart.Add(time.Minute), DecisionValidUntil: tStart.Add(time.Hour)}
	v := verdict{dec: c.EntryDecision{ValidUntil: tStart.Add(time.Hour)}, sched: c.Schedule{OccurrenceRevision: "rev2"}}
	if r := recheck(v, adm, g, tStart, false); r != c.ReasonMoved {
		t.Fatal(r)
	}
}
