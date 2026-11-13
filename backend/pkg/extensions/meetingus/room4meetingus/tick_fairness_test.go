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
			DueAt: early, Due: dueKey("unbound", early, sweepID(u, 1))})
		f := Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("poison%d", i)}
		e.put(SweepKey(f, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: f.MeetingID, Epoch: 1,
			DueAt: early, Due: dueKey(string(product), early, sweepID(f, 1))})
	}
	// every transaction touching a poison room fails
	e.db.fault = func(op, key string) error {
		if strings.Contains(key, "poison") && !strings.Contains(key, "roomSweeps") {
			return errors.New("gate down")
		}
		return nil
	}
	r := e.tick()
	if r.Parked != 0 || r.Deferred != TickBatch || r.More || !r.NextDueAt.After(e.clk.Now()) {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEnded)
	// the failing rows back off, then are parked; the unbound ones are
	// never seen (another product's range); no Tick reports past-due work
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
	if n, err := e.svc.ParkedSweeps(e.ctx); err != nil || n != TickBatch {
		t.Fatal(n, err)
	}
	if _, err := e.svc.RequeueParked(e.ctx); err != nil {
		t.Fatal(err)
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
			Due: dueKey(string(product), at, sweepID(l, 1))})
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

// Failed sweeps have their own allowance: a Tick stops once TickBatch sweeps
// succeeded, mid-round, and the next round starts past the rows it saw.
func TestTickStopsAtTheBatchMidRound(t *testing.T) {
	e := newEnv(t)
	at := e.clk.Now()
	put := func(name string, i int, due time.Time) {
		l := Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("%s%d", name, i)}
		e.put(SweepKey(l, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: l.MeetingID, Epoch: 1,
			DueAt: due, Due: dueKey(string(product), due, sweepID(l, 1))})
	}
	for i := range 30 {
		put("poison", i, at.Add(-time.Minute)) // first in the queue
	}
	for i := range 60 {
		put("orphan", i, at)
	}
	e.db.fault = func(op, key string) error {
		if strings.Contains(key, "poison") && !strings.Contains(key, "roomSweeps") {
			return errors.New("gate down")
		}
		return nil
	}
	r := e.tick()
	e.db.fault = nil
	if r.Swept != 30+TickBatch || r.Deferred != 30 || !r.More {
		t.Fatalf("%+v", r)
	}
}

// The re-dating and parking transactions fail safe: a row they cannot
// change stays as it is (logged), and is reported neither parked nor
// deferred; a row someone else re-dated is left alone.
func TestTickRowStorageFaults(t *testing.T) {
	e := newEnv(t)
	at := e.clk.Now()
	bad := Location{Product: "unbound", SpaceID: space, MeetingID: "m"}
	row := sweepRow{id: sweepID(bad, 1), SweepRecord: SweepRecord{Product: "unbound", SpaceID: string(space), MeetingID: "m", Epoch: 1,
		DueAt: at, Due: dueKey(string(product), at, sweepID(bad, 1))}}
	for _, op := range []string{"read", "write"} { // the row cannot be read, or written
		e.put(SweepKey(bad, 1), &row.SweepRecord)
		e.db.fault = failNth(op, "/roomSweeps/", 1)
		if n := e.svc.park(e.ctx, row, "unbound"); n != 0 {
			t.Fatal(op, n)
		}
		e.db.fault = failNth(op, "/roomSweeps/", 1)
		if p, d := e.svc.deferSweep(e.ctx, row); p != 0 || d != 0 {
			t.Fatal(op, p, d)
		}
		e.db.fault = nil
	}
	// gone, or re-dated by someone else: nothing to do
	moved := row
	moved.Due = dueKey(string(product), at.Add(time.Minute), row.id)
	e.put(SweepKey(bad, 1), &moved.SweepRecord)
	if p, d := e.svc.deferSweep(e.ctx, row); p != 0 || d != 0 {
		t.Fatal(p, d)
	}
	e.deleteDoc(SweepKey(bad, 1))
	if p, d := e.svc.deferSweep(e.ctx, row); p != 0 || d != 0 {
		t.Fatal(p, d)
	}
	if n := e.svc.park(e.ctx, row, "unbound"); n != 1 { // nothing to move, still reported once
		t.Fatal(n)
	}
	// ParkedSweeps reports storage errors
	if _, err := e.svc.ParkedSweeps(noDB()); err == nil {
		t.Fatal("no database")
	}
	base := e.db.queries
	e.db.queryErr = func(n int) error {
		if n == base+1 {
			return errors.New("query down")
		}
		return nil
	}
	if _, err := e.svc.ParkedSweeps(e.ctx); err == nil {
		t.Fatal("query error")
	}
	e.db.queryErr = nil
	e.db.nextErr = errors.New("next down")
	if _, err := e.svc.ParkedSweeps(e.ctx); err == nil {
		t.Fatal("reader error")
	}
	e.db.nextErr = nil
}
