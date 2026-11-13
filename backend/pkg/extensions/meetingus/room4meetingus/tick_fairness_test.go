package room4meetingus

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Review M1: rows Tick cannot sweep (an unbound product, a gate whose
// transaction always fails) never starve a real room, never keep NextDueAt
// in the past or More true, and are parked after MaxSweepAttempts.
func TestTickPoisonRowsDoNotStarveRealRooms(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.clk.Set(tStart.Add(31 * time.Minute)) // the real epoch is past its close
	early := tStart                         // poison rows sort before the real one
	for i := range TickBatch {
		u := Location{Product: "unbound", SpaceID: space, MeetingID: fmt.Sprintf("u%d", i)}
		e.put(SweepKey(u, 1), &SweepRecord{Product: "unbound", SpaceID: string(space), MeetingID: u.MeetingID, Epoch: 1,
			DueAt: early, Due: dueKey(early, sweepID(u, 1))})
		f := Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("poison%d", i)}
		e.put(SweepKey(f, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: f.MeetingID, Epoch: 1,
			DueAt: early, Due: dueKey(early, sweepID(f, 1))})
	}
	// every transaction touching a poison room fails
	e.db.fault = func(op, key string) error {
		if strings.Contains(key, "poison") && !strings.Contains(key, "roomSweeps") {
			return errors.New("gate down")
		}
		return nil
	}
	r := e.tick()
	if r.Parked != TickBatch || r.Deferred != TickBatch || r.More || !r.NextDueAt.After(e.clk.Now()) {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEnded)
	// the failing rows back off, then are parked; no Tick ever reports past-due work
	for range 200 {
		r = e.tick()
		if r.More || (!r.NextDueAt.IsZero() && !r.NextDueAt.After(e.clk.Now())) {
			t.Fatalf("%+v", r)
		}
		if r.NextDueAt.IsZero() {
			break
		}
		e.clk.Set(r.NextDueAt)
	}
	if !r.NextDueAt.IsZero() {
		t.Fatalf("queue not drained: %+v", r)
	}
	if n, err := e.svc.ParkedSweeps(e.ctx); err != nil || n != 2*TickBatch {
		t.Fatal(n, err)
	}
	e.db.fault = nil
}

// The Tick time budget: no sweep starts once it is spent; More reports the rest.
func TestTickBudget(t *testing.T) {
	e := newEnv(t)
	at := e.clk.Now()
	for i := range 3 {
		l := Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("orphan%d", i)}
		e.put(SweepKey(l, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: l.MeetingID, Epoch: 1, DueAt: at,
			Due: dueKey(at, sweepID(l, 1))})
	}
	e.db.fault = func(op, key string) error {
		e.clk.Add(TickBudget / 4) // storage is slow
		return nil
	}
	r := e.tick()
	e.db.fault = nil
	if r.Swept != 2 || !r.More {
		t.Fatalf("%+v", r)
	}
}
