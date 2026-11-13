package room4meetingus

// Regression tests of the presence readback rulings (PR 78 reviews r1 and r2,
// 2026-11-13): allocation on one readback, retirement only on confirmation,
// superseded_live, checking_devices, the per-room snapshot.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/internal/dailyfake"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// r1 P3 under r2: two devices whose leaves were lost. Re-entry takes one
// readback (nobody shown) and is admitted on slot 1, superseding the old
// credential; the markers stay until a second readback ConfirmInterval later
// confirms both devices gone, which retires both credentials.
func TestLostLeavesDoNotLockOut(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.mustApply(f.join("sa", 1, e.clk.Now()))
	e.clk.Add(2 * time.Minute)
	e.mustAdmit("u1", 2)
	e.mustApply(f.join("sb", 2, e.clk.Now()))
	e.clk.Add(3 * time.Minute)
	before := e.tr.presences.Load()
	if r := e.mustAdmit("u1", 3); e.admission("u1", 3).Slot != 1 || e.tr.presences.Load() != before+1 {
		t.Fatalf("%+v", r)
	}
	g := e.gate(1)
	if len(g.Connections) != 2 || len(g.Credentials) != 3 || g.Credentials[0].SupersededAt == nil || g.RetiredCount != 0 {
		t.Fatalf("one readback removed something: %+v %+v", g.Connections, g.Credentials)
	}
	d, _ := e.conns(f.alias)
	if len(d.Absent) != 0 || len(d.Omitted) != 2 || slices.Contains(d.Gaps(), GapLostLeave) {
		t.Fatalf("%+v %v", d, d.Gaps())
	}
	e.clk.Add(DefaultConfirmInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	g = e.gate(1)
	d, _ = e.conns(f.alias)
	if len(g.Connections) != 0 || len(g.Credentials) != 1 || !slices.Equal(d.Gaps(), []string{GapLostLeave}) || len(d.Absent) != 2 {
		t.Fatalf("%+v %+v %v", g.Connections, g.Credentials, d.Gaps())
	}
	// the late leaves still arrive and close the sessions; the gap goes away
	e.mustApply(f.leave("sa", 1, d.Sessions[0].JoinAt.UTC(), time.Minute))
	e.mustApply(f.leave("sb", 2, d.Sessions[1].JoinAt.UTC(), time.Minute))
	if d, _ := e.conns(f.alias); len(d.Gaps()) != 0 {
		t.Fatal(d.Gaps())
	}
}

// r2 probe R2 (ruling R2-M1): one presence response that leaves out two
// connected devices allocates a slot but retires nothing and keeps both
// markers; the next readback shows the superseded device still connected:
// superseded_live, and the room is unsafe to record.
func TestStalePresenceNeverRetires(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	b := e.mustAdmit("u1", 2)
	g := e.gate(1)
	sa, err := e.fake.Join(g.RoomName, f.res.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	sb, err := e.fake.Join(g.RoomName, b.Credential.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	e.mustApply(f.join(sa, 1, e.clk.Now()))
	e.mustApply(f.join(sb, 2, e.clk.Now()))
	e.clk.Add(2 * time.Minute)
	if r := e.enter("u1", 3); r.Reason != c.ReasonTooManyDevices {
		t.Fatalf("honest readback: %+v", r)
	}
	e.clk.Add(10 * time.Second)
	e.fake.Inject("GET", "/v1/rooms/"+g.RoomName+"/presence", dailyfake.Fault{Status: 200, Body: `{"total_count":0,"data":[]}`})
	if r := e.mustAdmit("u1", 4); e.admission("u1", 4).Slot != 1 {
		t.Fatalf("%+v", r)
	}
	g = e.gate(1)
	unretired := 0
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil {
			unretired++
		}
	}
	if len(g.Connections) != 2 || unretired != 3 || g.RetiredCount != 0 || g.RecordingUnsafe() {
		t.Fatalf("%+v %+v", g.Connections, g.Credentials)
	}
	// the next (honest) readback shows device A, which joined before the supersession
	e.clk.Add(DefaultReadbackInterval)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	g = e.gate(1)
	d, _ := e.conns(f.alias)
	if !g.RecordingUnsafe() || !slices.Equal(g.LiveSuperseded, []string{f.alias}) || !slices.Contains(d.Gaps(), AnomalySupersededLive) ||
		GapClassOf(AnomalySupersededLive) != GapManual {
		t.Fatalf("%+v %v", g.LiveSuperseded, d.Gaps())
	}
}

// superseded_live from events is derived from the document, so it does not
// depend on the order events arrive in; a leave before the supersession
// clears it. Each one stays unresolved (unsafe to record) until two clean
// readbacks follow it (Cleared after it; R3-m2), and stays a gap for good.
func TestSupersededLiveFromEvents(t *testing.T) {
	at := tStart.Add(10 * time.Minute)
	j := at.Add(-time.Minute)
	sp := Supersession{Slot: 1, At: at, Through: at.Add(-DefaultPresenceFreshness)}
	before, after := at.Add(-time.Second), at.Add(time.Minute)
	for _, tc := range []struct {
		name       string
		s          SessionFact
		reappear   bool
		cleared    time.Time
		ever, live bool
	}{
		{"left after the supersession", SessionFact{Slot: 1, JoinAt: &j, LeaveAt: &after, JoinReceivedAt: &j}, false, time.Time{}, true, true},
		{"left after it, cleared after the leave", SessionFact{Slot: 1, JoinAt: &j, LeaveAt: &after, JoinReceivedAt: &j}, false,
			after.Add(time.Second), true, false},
		{"left before it", SessionFact{Slot: 1, JoinAt: &j, LeaveAt: &before, JoinReceivedAt: &j}, false, time.Time{}, false, false},
		{"open, join heard of after it", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &after}, false, time.Time{}, true, true},
		{"open, heard of after it, cleared later", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &after}, false,
			after.Add(time.Second), true, false},
		{"open, heard of after it, cleared before", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &after}, false, after, true, true},
		{"open, known at the supersession (lost leave)", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &j}, false, time.Time{}, false, false},
		{"another slot", SessionFact{Slot: 2, JoinAt: &j, LeaveAt: &after, JoinReceivedAt: &j}, false, time.Time{}, false, false},
		{"a newer device", SessionFact{Slot: 1, JoinAt: &after, LeaveAt: &after, JoinReceivedAt: &after}, false, time.Time{}, false, false},
		{"no join instant", SessionFact{Slot: 1, LeaveAt: &after}, false, time.Time{}, false, false},
		{"a readback showed it", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &j}, true, time.Time{}, true, true},
		{"a readback showed it, cleared later", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &j}, true,
			after.Add(time.Second), true, false},
	} {
		d := ConnectionsRecord{Sessions: []SessionFact{tc.s}, Supersessions: []Supersession{sp}}
		if tc.reappear {
			d.Reappeared = []SlotTime{{Slot: 1, At: after}}
		}
		if !tc.cleared.IsZero() {
			d.Cleared = &tc.cleared
		}
		ever, _ := d.contradictions()
		if len(ever) > 0 != tc.ever || d.UnresolvedLive() != tc.live || slices.Contains(d.Gaps(), AnomalySupersededLive) != tc.ever {
			t.Error(tc.name, ever)
		}
	}
	// beyond the cap the last entry widens to every slot
	var d ConnectionsRecord
	for i := range MaxSupersessionsPerAlias + 2 {
		d.addSupersession(Supersession{Slot: 1 + i%2, At: at.Add(time.Duration(i) * time.Minute), Through: at.Add(time.Duration(i) * time.Minute)})
	}
	last := d.Supersessions[MaxSupersessionsPerAlias-1]
	d.addSupersession(Supersession{Slot: 1, At: at.Add(-time.Hour), Through: at})
	if len(d.Supersessions) != MaxSupersessionsPerAlias || d.Supersessions[MaxSupersessionsPerAlias-1].Slot != 0 ||
		!d.Supersessions[MaxSupersessionsPerAlias-1].At.Equal(at.Add(-time.Hour)) || !last.applies(last.Slot) ||
		!d.Supersessions[MaxSupersessionsPerAlias-1].applies(7) {
		t.Fatalf("%+v", d.Supersessions[MaxSupersessionsPerAlias-1])
	}
}

// ApplyConnection maintains the gate's LiveSuperseded in any delivery order.
func TestLiveSupersededOrderIndependent(t *testing.T) {
	results := map[string]bool{}
	for _, leaveFirst := range []bool{false, true} {
		for _, leaveAfter := range []bool{false, true} {
			f := newConnFixture(t)
			e := f.e
			j := e.clk.Now()
			e.clk.Add(reuseAfter)
			e.mustAdmit("u1", 2)
			e.mustAdmit("u1", 3) // slot 1 superseded on this entry's readback
			if e.gate(1).Credentials[0].SupersededAt == nil {
				t.Fatal("not superseded")
			}
			d := time.Second
			if leaveAfter {
				d = reuseAfter + time.Minute
			}
			ins := []ConnectionInput{f.join("old", 1, j), f.leave("old", 1, j, d)}
			if leaveFirst {
				ins[0], ins[1] = ins[1], ins[0]
			}
			for _, in := range ins {
				e.mustApply(in)
			}
			results[fmt.Sprint(leaveAfter)+fmt.Sprint(leaveFirst)] = e.gate(1).RecordingUnsafe()
		}
	}
	if !results["truefalse"] || !results["truetrue"] || results["falsefalse"] || results["falsetrue"] {
		t.Fatal(results)
	}
	// the open join heard of after the supersession flags it; its earlier leave clears it again
	f := newConnFixture(t)
	e := f.e
	j := e.clk.Now()
	e.clk.Add(reuseAfter)
	e.mustAdmit("u1", 2)
	e.mustAdmit("u1", 3)
	e.clk.Add(time.Second)
	e.mustApply(f.join("late", 1, j))
	if !e.gate(1).RecordingUnsafe() {
		t.Fatal("late join not flagged")
	}
	e.mustApply(f.leave("late", 1, j, time.Second))
	if e.gate(1).RecordingUnsafe() {
		t.Fatal("cleared leave still flagged")
	}
}

// R2-m1: another member's readback never refuses an entry: the room's
// snapshot is reused for everyone within the interval.
func TestSnapshotIsSharedByTheRoom(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.mustAdmit("u1", 2)
	e.mustAdmit("u2", 1)
	e.mustAdmit("u2", 2)
	e.clk.Add(reuseAfter)
	e.mustAdmit("u1", 3) // takes the readback
	calls := e.tr.presences.Load()
	if r := e.mustAdmit("u2", 3); r.Outcome != OutcomeAdmitted || e.tr.presences.Load() != calls {
		t.Fatalf("%+v", r)
	}
}

// A readback in flight, or one that failed within the interval: the
// retryable checking_devices with the wait; a failed readback itself is the
// service presence_unavailable.
func TestReadbackThrottleAndFailure(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.mustAdmit("u1", 2)
	e.clk.Add(reuseAfter)
	e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
	if r := e.enter("u1", 3); r.Reason != c.ReasonPresenceUnavailable || r.Class != c.ClassService || e.attempt("u1", 3).ReviewExcluded {
		t.Fatalf("%+v", r)
	}
	e.clk.Add(2 * time.Second)
	if r := e.enter("u1", 4); r.Reason != c.ReasonCheckingDevices || r.RetryAfter != 3*time.Second || !e.attempt("u1", 4).ReviewExcluded {
		t.Fatalf("%+v", r)
	}
	// in flight: one second
	e2 := newEnv(t)
	e2.mustAdmit("u1", 1)
	e2.mustAdmit("u1", 2)
	e2.clk.Add(reuseAfter)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e2.tr.presenceHook = func() { once.Do(func() { close(started) }); <-release }
	done := make(chan EnterResult)
	go func() { done <- e2.enter("u1", 3) }()
	<-started
	if r := e2.enter("u1", 4); r.Reason != c.ReasonCheckingDevices || r.RetryAfter != time.Second {
		t.Fatalf("%+v", r)
	}
	close(release)
	if r := <-done; r.Outcome != OutcomeAdmitted {
		t.Fatalf("%+v", r)
	}
}

// A slot taken between tx1 and tx2 is checking_devices (retry decides it).
func TestSlotTakenAfterTx1(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	taken := false
	e.svc.hooks.afterTx1 = func() {
		if !taken { // the nested entry runs this hook too
			taken = true
			e.mustAdmit("u1", 9)
		}
	}
	if r := e.enter("u1", 2); r.Reason != c.ReasonCheckingDevices || r.RetryAfter != time.Second {
		t.Fatalf("%+v", r)
	}
}

// Storage faults of the readback transaction and of tx2's supersession read.
func TestReadbackStorageFaults(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.mustAdmit("u1", 2)
	e.clk.Add(reuseAfter)
	e.db.fault = failNth("read", "/connections/", 1) // applyReadback's
	if r := e.enter("u1", 3); r.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("%+v", r)
	}
	e.db.fault = failNth("read", "/connections/", 2) // tx2's supersession read
	if r := e.enter("u1", 4); r.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("%+v", r)
	}
	e.db.fault = failNth("read", "/epochs/1$", 1)
	if _, err := e.svc.applyReadback(e.ctx, loc, 1, presenceSnapshot{At: e.clk.Now()}, ""); err == nil {
		t.Fatal("gate read fault")
	}
	e.db.fault = nil
	e.clk.Add(time.Minute)
	e.tr.presenceHook = func() { e.deleteDoc(EpochKey(loc, 1)) }
	if _, err := e.svc.RetireCredentials(e.ctx, loc, 1); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
}

// Unit cases of the snapshot evaluation and the omission runs.
func TestCheckSlotsAndOmissions(t *testing.T) {
	at := tStart
	cr := func(slot int, minted time.Time) CredentialEntry {
		return CredentialEntry{UserID: "u", Alias: "a", Slot: slot, PlannedAt: minted, PlannedExpiry: minted.Add(time.Minute)}
	}
	g := &GateRecord{Credentials: []CredentialEntry{cr(1, at), cr(2, at.Add(-time.Minute))},
		Connections: []ConnectionEntry{{Alias: "a", Slot: 2, JoinedAt: at.Add(10 * time.Second)}}}
	sn := presenceSnapshot{At: at.Add(15 * time.Second)}
	// both undecided: the earliest instant either becomes decidable
	sc := g.checkSlots("u", "a", 2, sn, DefaultPresenceFreshness)
	if sc.slot != 0 || sc.allShown || !sc.until.Equal(at.Add(25*time.Second)) {
		t.Fatalf("%+v", sc)
	}
	if d := retryAfter(sc, sn, DefaultReadbackInterval, sn.At); d != 10*time.Second {
		t.Fatal(d)
	}
	if d := retryAfter(slotCheck{}, sn, DefaultReadbackInterval, sn.At); d != DefaultReadbackInterval {
		t.Fatal(d)
	}
	if d := retryAfter(slotCheck{until: sn.At.Add(time.Minute + 300*time.Millisecond)}, sn, DefaultReadbackInterval, sn.At); d != 61*time.Second {
		t.Fatal(d)
	}
	if ceilSecond(0) != time.Second || ceilSecond(1500*time.Millisecond) != 2*time.Second {
		t.Fatal("ceil")
	}
	// the stale snapshot changes nothing; omissions are capped per slot
	d := &ConnectionsRecord{Readback: &ReadbackFact{At: sn.At}}
	if d.observe(sn, "a", []int{1}, time.Minute, DefaultPresenceFreshness) {
		t.Fatal("stale snapshot applied")
	}
	d = &ConnectionsRecord{}
	for i := range maxOmissionsPerSlot + 4 {
		d.omit(1, at.Add(time.Duration(i)*time.Second), time.Hour, DefaultPresenceFreshness)
	}
	d.omit(2, at, time.Hour, DefaultPresenceFreshness)
	if len(d.Omitted) != maxOmissionsPerSlot+1 || len(d.Absent) != 0 || d.Omitted[maxOmissionsPerSlot].Slot != 2 {
		t.Fatalf("%+v", d.Omitted)
	}
	// overflowed sessions of the slot never confirm by leave; neither does a credential without sessions
	j := at
	if (ConnectionsRecord{OverflowJoins: []SlotTime{{Slot: 1, At: at}}, Sessions: []SessionFact{{Slot: 1, JoinAt: &j, LeaveAt: &j}}}).leftAll(cr(1, at)) ||
		(ConnectionsRecord{}).leftAll(cr(1, at)) {
		t.Fatal("leftAll")
	}
	// LiveSuperseded set operations
	if !g.setLiveSuperseded("b", true) || !g.setLiveSuperseded("a", true) || g.setLiveSuperseded("a", true) ||
		!slices.Equal(g.LiveSuperseded, []string{"a", "b"}) || !g.setLiveSuperseded("a", false) || g.setLiveSuperseded("z", false) {
		t.Fatal(g.LiveSuperseded)
	}
}

// The limiter's snapshot cache and wait.
func TestReadbackLimiterCache(t *testing.T) {
	l := newReadbackLimiter()
	if _, ok := l.cached("k", tStart, time.Second); ok {
		t.Fatal("empty cache hit")
	}
	rel, _ := l.acquire(tStart, 5*time.Second, "k")
	if l.wait("k", tStart, 5*time.Second) != time.Second {
		t.Fatal("in flight")
	}
	l.store("k", presenceSnapshot{At: tStart})
	rel()
	if _, ok := l.cached("k", tStart.Add(4*time.Second), 5*time.Second); !ok {
		t.Fatal("fresh")
	}
	if _, ok := l.cached("k", tStart.Add(5*time.Second), 5*time.Second); ok {
		t.Fatal("stale")
	}
	if w := l.wait("k", tStart.Add(2*time.Second), 5*time.Second); w != 3*time.Second {
		t.Fatal(w)
	}
}

// Config bounds of the confirm interval.
func TestConfirmIntervalBounds(t *testing.T) {
	if _, err := New(append(validOpts(), WithConfirmInterval(4*time.Second))...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := New(append(validOpts(), WithConfirmInterval(6*time.Minute))...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := New(append(validOpts(), WithReadbackInterval(30*time.Second), WithConfirmInterval(20*time.Second))...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal(err) // shorter than the readback interval
	}
	if _, err := New(append(validOpts(), WithConfirmInterval(10*time.Second))...); err != nil {
		t.Fatal(err)
	}
}

var errQuery = errors.New("injected query fault")

// queryFaultTx fails every query (the harness only injects key reads).
type queryFaultTx struct {
	dal.ReadwriteTransaction
	next bool // fail on Next instead of on the query
}

type failingReader struct{ dal.RecordsReader }

func (failingReader) Next() (record.Record, error) { return nil, errQuery }
func (failingReader) Close() error                 { return nil }

func (t queryFaultTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if t.next {
		return failingReader{}, nil
	}
	return nil, errQuery
}

// The credential-log query, its reader and the admission read fail like any read.
func TestAttributionReadFaults(t *testing.T) {
	for _, next := range []bool{false, true} {
		f := newConnFixture(t)
		e := f.e
		old := f.join("s0", 1, e.gate(1).Credentials[0].PlannedAt.Add(-time.Hour)) // only the credential log could explain it
		err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, _, err := ApplyConnection(ctx, queryFaultTx{ReadwriteTransaction: tx, next: next}, old, e.clk.Now())
			return err
		})
		if !errors.Is(err, errQuery) {
			t.Fatal(next, err)
		}
	}
	f := newConnFixture(t)
	f.e.db.fault = failNth("read", "/admissions/", 1)
	if _, err := f.e.applyConn(f.join("s1", 1, f.e.clk.Now())); err == nil {
		t.Fatal("admission read fault")
	}
}

// m5 (review PR 78): the settled read-error branch of writeIntent,
// deterministically. An attempt bound to epoch 1 by another execution: the
// non-owner's admission read fails.
func TestSettledAdmissionReadFault(t *testing.T) {
	for range 20 {
		e := newEnv(t)
		e.mustAdmit("u1", 1)
		e.put(AttemptKey(AttemptID("u1", rid(2))), &AttemptRecord{UserID: "u1", Product: string(product), SpaceID: string(space),
			MeetingID: meetingID, Role: c.RoleParticipant, State: AttemptReceived, Epoch: 1, AdmissionID: AttemptID("u1", rid(2))})
		e.db.fault = failNth("read", "/admissions/"+AttemptID("u1", rid(2)), 1)
		r, err := e.svc.Enter(e.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(2), Role: c.RoleParticipant})
		if err == nil && r.Outcome != OutcomeInProgress {
			t.Fatalf("%+v", r)
		}
		e.db.fault = nil
	}
}

// R2-m2: tx1 finding its attempt settled (done) or failing to read the bound
// admission (error), deterministically (no concurrency).
func TestTx1FindsAttemptSettled(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	ent := &entry{s: e.svc, b: e.svc.cf.products[product], loc: loc, id: AttemptID("u1", rid(1)),
		req: EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}}
	if st, err := ent.tx1(e.ctx); err != nil || !st.done || st.res.Outcome != OutcomeAlreadyIssued {
		t.Fatalf("%+v %v", st, err)
	}
	e.put(AttemptKey(AttemptID("u1", rid(2))), &AttemptRecord{UserID: "u1", Product: string(product), SpaceID: string(space),
		MeetingID: meetingID, Role: c.RoleParticipant, State: AttemptReceived, Epoch: 1, AdmissionID: AttemptID("u1", rid(2))})
	ent.id, ent.req.RequestID = AttemptID("u1", rid(2)), rid(2)
	e.db.fault = failNth("read", "/admissions/"+AttemptID("u1", rid(2)), 1)
	if _, err := ent.tx1(e.ctx); err == nil {
		t.Fatal("settled read fault")
	}
	e.db.fault = nil
}

// Edge branches of the readback helpers.
func TestReadbackHelperEdges(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	if err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		d, rec, err := readConnections(ctx, tx, loc, 1, "nobody")
		if err != nil || rec.Exists() || d.Alias != "nobody" || d.Sessions == nil {
			t.Fatal(d, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	g := &GateRecord{Participants: []ParticipantEntry{{UserID: "u", Alias: "a"}}, Connections: []ConnectionEntry{{Alias: "a", Slot: 3}}}
	if sc := g.checkSlots("u", "a", 2, presenceSnapshot{}, DefaultPresenceFreshness); sc.slot != 1 {
		t.Fatalf("%+v", sc) // a free slot needs no readback
	}
	if !g.unsettled(g.Participants[0]) || g.unsettled(ParticipantEntry{UserID: "x", Alias: "x"}) {
		t.Fatal("unsettled")
	}
	if got := knownSlots(g, &ConnectionsRecord{OverflowJoins: []SlotTime{{Slot: 4}}}, "u", "a"); !slices.Equal(got, []int{3, 4}) {
		t.Fatal(got)
	}
	// a readback matches a superseded device by its session id when it reports no join instant
	j := tStart
	d := &ConnectionsRecord{Sessions: []SessionFact{{SessionID: "old", Slot: 1, JoinAt: &j}},
		Supersessions: []Supersession{{Slot: 1, At: tStart.Add(time.Minute), Through: tStart.Add(time.Second)}}}
	a := e.gate(1).Credentials[0].Alias
	sn := presenceSnapshot{At: tStart.Add(2 * time.Minute), Present: []p.PresentParticipant{{UserID: "b-1", SessionID: "x"},
		{UserID: a + "-1", SessionID: "new"}, {UserID: a + "-1", SessionID: "old"}}}
	if !d.observe(sn, a, []int{1}, time.Minute, DefaultPresenceFreshness) || len(d.Reappeared) != 1 || d.joinedBy("nope", tStart) {
		t.Fatalf("%+v", d)
	}
	// a credential's session still open never confirms by leave
	cr := CredentialEntry{Slot: 1, PlannedAt: tStart, PlannedExpiry: tStart.Add(time.Minute)}
	if (ConnectionsRecord{Sessions: []SessionFact{{Slot: 1, JoinAt: &j}}}).leftAll(cr) {
		t.Fatal("open session confirmed")
	}
}
