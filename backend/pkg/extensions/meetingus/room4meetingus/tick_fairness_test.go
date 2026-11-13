package room4meetingus

import (
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"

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

// Review M2: a readback that fails or is throttled re-dates the work to the
// throttle or backoff time, never "now": Ticks every 100 ms for 10 s run a
// bounded number of transactions, both for a ban awaiting confirmation and
// for after-end emptiness.
func TestFailedReadbacksDoNotHotLoop(t *testing.T) {
	for name, setup := range map[string]func(e *env){
		"ban confirmation": func(e *env) {
			e.clk.Set(tStart.Add(6 * time.Minute))
			e.revoke("u2", c.ReasonRevokedMisconduct)
		},
		"after-end emptiness": func(e *env) { e.clk.Set(tStart.Add(21 * time.Minute)) },
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := twoConnected(t)
			setup(e)
			e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
			e.db.mu.Lock()
			before := e.db.rwTx
			e.db.mu.Unlock()
			presences := e.tr.presences.Load()
			for range 100 {
				e.clk.Add(100 * time.Millisecond)
				if r := e.tick(); r.More || (!r.NextDueAt.IsZero() && !r.NextDueAt.After(e.clk.Now())) {
					t.Fatalf("%+v", r)
				}
			}
			e.db.mu.Lock()
			n := e.db.rwTx - before
			e.db.mu.Unlock()
			// at most one sweep (two transactions) per readback interval
			if n > 2*int(10*time.Second/DefaultReadbackInterval+1) || e.tr.presences.Load()-presences > 3 {
				t.Fatalf("%d transactions, %d readbacks in 10s", n, e.tr.presences.Load()-presences)
			}
		})
	}
}
