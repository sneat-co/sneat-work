package room4meetingus

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// sibling is a second service on the same database bound only to another
// product: an old revision during a rolling deploy, a flag that differs
// between instances, or a second host.
func (e *env) sibling() *Service {
	e.t.Helper()
	svc, err := New(WithClock(e.clk.Now), WithTransport("acct1", p.ModeTest, e.tr), WithAliasKey(p.NewSecret(aliasKey)),
		WithProduct(ProductBinding{Product: "otherproduct", Authority: e.auth, Schedule: roomtest.NewSchedule(baseSchedule()),
			Meetings: meetingFactory{ext: "otherproduct"}}),
		WithIntentRecovery(e.rec), WithRateLimiter(allowAll{}))
	if err != nil {
		e.t.Fatal(err)
	}
	return svc
}

// Review N1 (ported TestReview2UnboundSiblingParksLiveRoom): a service
// without the product's binding never parks a live room's row; the bound
// service still closes the epoch past its close.
func TestUnboundSiblingLeavesALiveRoomQueued(t *testing.T) {
	e, _, _ := twoConnected(t)
	sib := e.sibling()
	e.clk.Set(tStart.Add(time.Minute))
	r, err := sib.Tick(e.ctx)
	if err != nil || r.Swept != 0 || r.Parked != 0 || r.Failures != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if n, _ := e.svc.ParkedSweeps(e.ctx); n != 0 {
		t.Fatal("parked", n)
	}
	e.clk.Set(tStart.Add(45 * time.Minute)) // 15 minutes past ClosesAt
	for range 10 {
		if _, err := sib.Tick(e.ctx); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.clk.Add(time.Second)
	}
	e.assertClosed(1, CloseEnded)
}

// Review N1: a row parked after MaxSweepAttempts is not permanent. Tick
// restores it after ParkedRetryAfter for one sweep (parked again at once if
// it still fails), so a room past its close still ends up closed once the
// cause is gone; RequeueParked does it at once, attempts reset.
func TestParkedRowIsRetriedAndTheRoomCloses(t *testing.T) {
	e, _, _ := twoConnected(t)
	e.clk.Set(tStart.Add(31 * time.Minute))
	e.db.fault = func(op, key string) error {
		if op == "write" && !strings.Contains(key, "roomSweeps") {
			return errors.New("gate down")
		}
		return nil
	}
	for i := 0; i < 100; i++ {
		if n, _ := e.svc.ParkedSweeps(e.ctx); n == 1 {
			break
		}
		r := e.tick()
		if !r.NextDueAt.IsZero() {
			e.clk.Set(r.NextDueAt)
		}
	}
	if n, _ := e.svc.ParkedSweeps(e.ctx); n != 1 {
		t.Fatal("not parked", n)
	}
	// still failing: restored after the rest, one sweep, parked again
	e.clk.Add(ParkedRetryAfter)
	if r := e.tick(); r.Restored != 1 || r.Parked != 1 || r.Swept != 1 {
		t.Fatalf("%+v", r)
	}
	if r := e.tick(); r.Restored != 0 || r.Swept != 0 {
		t.Fatalf("resting: %+v", r)
	}
	// the cause is gone: the next restore closes the room
	e.db.fault = nil
	e.clk.Add(ParkedRetryAfter)
	if r := e.tick(); r.Restored != 1 || r.Parked != 0 {
		t.Fatalf("%+v", r)
	}
	e.assertClosed(1, CloseEnded)
	if n, _ := e.svc.ParkedSweeps(e.ctx); n != 0 {
		t.Fatal(n)
	}
}

func TestRequeueParked(t *testing.T) {
	e := newEnv(t)
	at := e.clk.Now()
	l1 := Location{Product: product, SpaceID: space, MeetingID: "m1"}
	l2 := Location{Product: product, SpaceID: space, MeetingID: "m2"}
	for _, l := range []Location{l1, l2} {
		e.put(ParkedSweepKey(sweepID(l, 1)), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: l.MeetingID, Epoch: 1,
			DueAt: at.Add(time.Hour), Due: dueKey(string(product), at.Add(time.Hour), sweepID(l, 1)), Attempts: MaxSweepAttempts, ParkedAt: &at})
	}
	// m2 was re-queued by a trigger meanwhile: its own row stands
	e.put(SweepKey(l2, 1), &SweepRecord{Product: string(product), SpaceID: string(space), MeetingID: "m2", Epoch: 1,
		DueAt: at.Add(time.Minute), Due: dueKey(string(product), at.Add(time.Minute), sweepID(l2, 1))})
	if n, err := e.svc.RequeueParked(e.ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	var row SweepRecord
	e.get(SweepKey(l1, 1), &row)
	if row.Attempts != 0 || row.ParkedAt != nil || !row.DueAt.Equal(at) {
		t.Fatalf("%+v", row)
	}
	e.get(SweepKey(l2, 1), &row)
	if !row.DueAt.Equal(at.Add(time.Minute)) {
		t.Fatalf("%+v", row)
	}
	if n, _ := e.svc.ParkedSweeps(e.ctx); n != 0 {
		t.Fatal(n)
	}
	// storage faults: nothing restored, the error or the row left as it was
	if _, err := e.svc.RequeueParked(noDB()); err == nil {
		t.Fatal("no database")
	}
	base := e.db.queries
	e.db.queryErr = func(n int) error {
		if n == base+1 {
			return errors.New("query down")
		}
		return nil
	}
	if _, err := e.svc.RequeueParked(e.ctx); err == nil {
		t.Fatal("query error")
	}
	base = e.db.queries
	if _, err := e.svc.Tick(e.ctx); err == nil {
		t.Fatal("the restore query error fails the Tick")
	}
	e.db.queryErr = nil
	r := sweepRow{id: sweepID(l1, 1), SweepRecord: SweepRecord{Due: "x"}}
	e.put(ParkedSweepKey(r.id), &r.SweepRecord)
	for _, op := range []string{"read", "write"} {
		e.db.fault = failNth(op, "roomSweeps", 1)
		if n := e.svc.restoreRow(e.ctx, r, true); n != 0 {
			t.Fatal(op, n)
		}
		e.db.fault = nil
	}
	if n := e.svc.restoreRow(e.ctx, sweepRow{id: r.id, SweepRecord: SweepRecord{Due: "other"}}, true); n != 0 {
		t.Fatal("changed meanwhile", n)
	}
}
