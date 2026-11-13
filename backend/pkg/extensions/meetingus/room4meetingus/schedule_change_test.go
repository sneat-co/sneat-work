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

// After opening, a move closes the epoch (moved); entry answers the
// retryable opens_later with the new opening until then, and the next entry
// rolls the room over to epoch 2 under a new provider room.
func TestMovedAfterOpening(t *testing.T) {
	e, _, _ := twoConnected(t)
	first := e.gate(1).RoomName
	created := e.room().CreatedAt
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", time.Hour)
	if s := e.state("u1"); s.Lifecycle != LifecycleMoved || s.Reason != c.ReasonOpensLater || s.RetryAfter != 50*time.Minute ||
		!s.OpensAt.Equal(tStart.Add(55*time.Minute)) {
		t.Fatalf("%+v", s)
	}
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseMoved)
	if e.fake.RoomCount() != 0 {
		t.Fatal("old provider room left")
	}
	if res := e.enter("u1", 3); res.Reason != c.ReasonOpensLater || !res.OpensAt.Equal(tStart.Add(55*time.Minute)) {
		t.Fatalf("%+v", res)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleMoved {
		t.Fatalf("%+v", s)
	}
	e.clk.Set(tStart.Add(55 * time.Minute))
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen || !s.Open {
		t.Fatalf("%+v", s)
	}
	res := e.mustAdmit("u1", 4)
	g := e.gate(2)
	if r := e.room(); r.CurrentEpoch != 2 || !r.CreatedAt.Equal(created) || g.RoomName == first || g.OccurrenceRevision != "rev2" ||
		!g.EndsAt.Equal(tStart.Add(80*time.Minute)) || eventTypes(g) != "opened:" {
		t.Fatalf("%+v %+v", r, g)
	}
	e.join(res)
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen || !s.ClosesAt.Equal(tStart.Add(90*time.Minute)) {
		t.Fatalf("%+v", s)
	}
	// the old epoch is gone from the queue; the new one is queued
	if _, ok := e.sweepQueued(1); ok {
		t.Fatal("epoch 1 queued")
	}
	if _, ok := e.sweepQueued(2); !ok {
		t.Fatal("epoch 2 not queued")
	}
}

// An entry that finds the occurrence moved before any sweep did closes the
// old epoch itself and opens the next one in the same transaction; the
// sweep then cleans the old provider room.
func TestEntryRollsAMovedRoomOver(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", time.Minute) // still in the window: no wait
	e.mustAdmit("u1", 3)
	if g := e.gate(1); g.State != GateClosing || g.CloseReason != CloseMoved {
		t.Fatalf("%+v", g)
	}
	if sr, ok := e.sweepQueued(1); !ok || !sr.DueAt.Equal(e.clk.Now()) {
		t.Fatal(sr, ok)
	}
	if e.fake.RoomCount() != 2 {
		t.Fatal(e.fake.RoomCount())
	}
	r := e.tick()
	if r.Closed != 1 || e.fake.RoomCount() != 1 {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseMoved)
	if g := e.gate(2); g.State != GateOpen || len(g.Credentials) != 1 {
		t.Fatalf("%+v", g)
	}
	// a stale request against the closed epoch is reported as it was
	if res := e.enter("u1", 1); res.Outcome != OutcomeAlreadyIssued {
		t.Fatalf("%+v", res)
	}
}

// A closed moved epoch whose occurrence went back to its old revision still
// rolls over (the closed room is never re-entered).
func TestMovedBackRollsOver(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", 0)
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	e.assertClosed(1, CloseMoved)
	e.sched.Set(baseSchedule(), nil)
	e.mustAdmit("u1", 3)
	if e.room().CurrentEpoch != 2 || e.gate(2).OccurrenceRevision != "rev1" {
		t.Fatal(e.room())
	}
}

// A move into the new occurrence's extension rolls nobody over: nobody
// entered the new epoch, so nobody reconnects to it.
func TestMovedIntoTheExtension(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", -16*time.Minute) // the new end is T+4: now is in the new extension
	if res := e.enter("u1", 3); res.Reason != c.ReasonEnded {
		t.Fatalf("%+v", res)
	}
	if g := e.gate(1); g.State != GateClosing || g.CloseReason != CloseMoved || e.room().CurrentEpoch != 1 {
		t.Fatalf("%+v", g)
	}
	if s := e.state("u1"); s.Lifecycle != LifecycleClosed || s.Reason != c.ReasonEnded {
		t.Fatalf("%+v", s)
	}
}

// Rollovers are bounded: past MaxEpochs the room refuses (fail closed).
func TestRolloverBound(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	for i := 1; i <= MaxEpochs; i++ {
		e.sched.Move("rev"+string(rune('a'+i)), 0)
		e.mustAdmit("u1", i)
	}
	if e.room().CurrentEpoch != MaxEpochs {
		t.Fatal(e.room())
	}
	e.sched.Move("revz", 0)
	if res := e.enter("u1", MaxEpochs+1); res.Reason != c.ReasonProviderUnavailable {
		t.Fatalf("%+v", res)
	}
	if g := e.gate(MaxEpochs); g.State != GateClosing || g.CloseReason != CloseMoved {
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

// ScheduleChangedInTx queues the current epoch due now in the caller's
// transaction (reads first, one write), and writes nothing for a room
// nobody entered.
func TestScheduleChangedInTx(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	run := func(l Location) error {
		return facade.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return e.svc.ScheduleChangedInTx(ctx, tx, c.Subject{Product: l.Product, SpaceID: l.SpaceID, MeetingID: l.MeetingID})
		})
	}
	if err := run(loc); err != nil || e.has(SweepKey(loc, 1)) {
		t.Fatal(err)
	}
	if err := run(Location{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	if err := run(Location{Product: "other", SpaceID: space, MeetingID: "m"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	e.mustAdmit("u1", 1)
	e.clk.Add(10 * time.Second)
	if err := run(loc); err != nil {
		t.Fatal(err)
	}
	if sr, ok := e.sweepQueued(1); !ok || !sr.DueAt.Equal(e.clk.Now()) {
		t.Fatal(sr, ok)
	}
	e.db.fault = failNth("read", "~"+meetingID+"$", 1)
	if err := run(loc); err == nil {
		t.Fatal("room read")
	}
	e.db.fault = nil
	// the poke makes the next Tick sweep it; nothing changed, so it is
	// queued again at its regular due time
	if r := e.tick(); r.Swept != 1 || r.Transitions != 0 {
		t.Fatalf("%+v", r)
	}
}

// Concurrent entries and sweeps after a move agree on one rollover: one
// epoch 2, the old epoch closed once.
func TestConcurrentRollover(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(5 * time.Minute))
	e.sched.Move("rev2", time.Minute)
	var wg sync.WaitGroup
	results := make([]EnterResult, 4)
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i >= 4 {
				_, _ = e.svc.Tick(e.ctx, e.clk.Now())
				return
			}
			results[i], _ = e.svc.Enter(e.ctx, EnterRequest{UserID: []string{"u1", "u2"}[i%2], Location: loc, RequestID: rid(20 + i), Role: c.RoleParticipant})
		}()
	}
	wg.Wait()
	e.tick()
	e.assertClosed(1, CloseMoved)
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
