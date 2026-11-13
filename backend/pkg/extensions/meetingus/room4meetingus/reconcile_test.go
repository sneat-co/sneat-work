package room4meetingus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Review PR 78 probe P3 (ruling M1): two devices whose leaves were lost keep
// both slots busy; re-entry performs a fresh readback, the provider shows
// nobody, the markers are cleared, the credentials retired and the member is
// admitted again.
func TestLostLeavesDoNotLockOut(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.mustApply(f.join("sa", 1, e.clk.Now()))
	e.clk.Add(2 * time.Minute)
	e.mustAdmit("u1", 2) // slot 1 is busy (marker + expired credential): slot 2
	if e.admission("u1", 2).Slot != 2 {
		t.Fatal(e.admission("u1", 2).Slot)
	}
	e.mustApply(f.join("sb", 2, e.clk.Now()))
	e.clk.Add(3 * time.Minute)
	before := e.tr.presences.Load()
	r := e.enter("u1", 3)
	if r.Outcome != OutcomeAdmitted || e.attempt("u1", 3).State != AttemptAdmitted || e.tr.presences.Load() != before+1 {
		t.Fatalf("%+v", r)
	}
	g := e.gate(1)
	if len(g.Connections) != 0 || len(g.Credentials) != 1 || e.admission("u1", 3).Slot != 1 {
		t.Fatalf("%+v %+v", g.Connections, g.Credentials)
	}
	d, _ := e.conns(f.alias)
	if !slices.Equal(d.Gaps(), []string{GapLostLeave}) || d.Readback == nil || len(d.Readback.Shown) != 0 || len(d.Absent) != 2 {
		t.Fatalf("%+v %v", d, d.Gaps())
	}
	// the late leaves still arrive and close the sessions; the gap goes away
	e.mustApply(f.leave("sa", 1, d.Sessions[0].JoinAt.UTC(), time.Minute))
	e.mustApply(f.leave("sb", 2, d.Sessions[1].JoinAt.UTC(), time.Minute))
	if d, _ := e.conns(f.alias); len(d.Gaps()) != 0 {
		t.Fatal(d.Gaps())
	}
}

// Devices the provider still shows are genuinely busy: the policy refusal,
// and entries within the readback interval reuse that readback.
func TestShownDevicesStayBusy(t *testing.T) {
	e := newEnv(t)
	a := e.mustAdmit("u1", 1)
	b := e.mustAdmit("u1", 2)
	room := e.gate(1).RoomName
	for _, r := range []EnterResult{a, b} {
		if _, err := e.fake.Join(room, r.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
	}
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	for i := 3; i < 6; i++ {
		if r := e.enter("u1", i); r.Reason != c.ReasonTooManyDevices || r.Class != c.ClassPolicy {
			t.Fatalf("%d: %+v", i, r)
		}
	}
	if got := e.tr.presences.Load(); got != 1 {
		t.Fatal("presence calls:", got)
	}
	// the readback evidence ages out after the interval: one more call
	e.clk.Add(DefaultReadbackInterval)
	if r := e.enter("u1", 6); r.Reason != c.ReasonTooManyDevices || e.tr.presences.Load() != 2 {
		t.Fatalf("%+v", r)
	}
}

// A failed or throttled readback is the SERVICE refusal presence_unavailable,
// which counts toward review, never the policy too_many_devices.
func TestFailedReadbackIsServiceRefusal(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.mustAdmit("u1", 2)
	e.mustApply(f.join("sa", 1, e.clk.Now()))
	e.mustApply(f.join("sb", 2, e.clk.Now()))
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	e.tr.presenceErr.Store(p.NewError(p.KindUnavailable, "presence", 503))
	r := e.enter("u1", 3)
	att := e.attempt("u1", 3)
	if r.Reason != c.ReasonPresenceUnavailable || r.Class != c.ClassService || att.State != AttemptRefusedService || att.ReviewExcluded ||
		e.admission("u1", 3).State == AdmissionMinted {
		t.Fatalf("%+v %+v", r, att)
	}
}

func TestThrottledReadbackIsServiceRefusal(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.mustAdmit("u1", 2)
	e.mustApply(f.join("sa", 1, e.clk.Now()))
	e.mustApply(f.join("sb", 2, e.clk.Now()))
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	// another readback of the room is in flight
	release, ok := e.svc.readbacks.acquire(e.clk.Now(), e.svc.cf.readback, roomReadbackKey(loc, 1))
	if !ok {
		t.Fatal("acquire")
	}
	if r := e.enter("u1", 4); r.Reason != c.ReasonPresenceUnavailable {
		t.Fatalf("%+v", r)
	}
	release()
	e.clk.Add(DefaultReadbackInterval)
	if r := e.enter("u1", 5); r.Outcome != OutcomeAdmitted {
		t.Fatalf("%+v", r)
	}
}

// A blocker younger than F cannot be settled by any readback yet: refused
// presence_unavailable at once, with no provider call.
func TestUnsettledUncertaintyNeedsNoReadback(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.mustAdmit("u1", 2)
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	e.mustApply(f.join("fresh", 1, e.clk.Now().Add(-time.Second))) // each slot: a marker one second old
	e.mustApply(f.join("fresh2", 2, e.clk.Now().Add(-time.Second)))
	before := e.tr.presences.Load()
	if r := e.enter("u1", 3); r.Reason != c.ReasonPresenceUnavailable || e.tr.presences.Load() != before ||
		e.has(AdmissionKey(loc, 1, AttemptID("u1", rid(3)))) {
		t.Fatalf("%+v", r)
	}
}

// After a successful readback a slot can still be uncertain (a second session
// of the slot joined within F of the readback): tx2 refuses
// presence_unavailable, not too_many_devices.
func TestStillUncertainAfterReadback(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	now := e.clk.Now()
	e.mustAdmit("u1", 2) // slot 2: a live credential
	e.mustApply(f.join("old", 1, now.Add(-time.Minute)))
	e.mustApply(f.join("new", 1, now.Add(-time.Second)))
	if r := e.enter("u1", 3); r.Reason != c.ReasonPresenceUnavailable || e.admission("u1", 3).Reason != c.ReasonPresenceUnavailable {
		t.Fatalf("%+v", r)
	}
	g := e.gate(1)
	if len(g.Connections) != 1 || g.Connections[0].SessionID != "new" {
		t.Fatalf("%+v", g.Connections)
	}
	// the same, with tx2's document read failing (tx1, reconcile and tx2 each read it)
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	e.mustApply(f.join("newer", 1, e.clk.Now().Add(-time.Second)))
	e.mustApply(f.join("oldest", 1, e.clk.Now().Add(-time.Minute)))
	e.mustApply(f.join("newer2", 2, e.clk.Now().Add(-time.Second)))
	e.mustApply(f.join("oldest2", 2, e.clk.Now().Add(-time.Minute)))
	e.db.fault = failNth("read", "/connections/", 3)
	if r := e.enter("u1", 4); r.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("%+v", r)
	}
	e.db.fault = nil
}

// Review PR 78 probe P2 (ruling M1): five sessions of one slot give the same
// markers and the same re-entry in either delivery order.
func TestUnresolvedMarkersDoNotDependOnOrder(t *testing.T) {
	run := func(interleave bool) (string, EnterResult) {
		f := newConnFixture(t)
		e := f.e
		base := e.clk.Now()
		var ins []ConnectionInput
		for i := range 5 {
			at := base.Add(time.Duration(i) * time.Second)
			j, l := f.join(fmt.Sprintf("tab%d", i), 1, at), f.leave(fmt.Sprintf("tab%d", i), 1, at, 2*time.Minute)
			if interleave {
				ins = append(ins, j, l)
			} else {
				ins = slices.Insert(ins, i, j)
				ins = append(ins, l)
			}
		}
		for _, in := range ins {
			e.mustApply(in)
		}
		e.clk.Add(5 * time.Minute)
		g := e.gate(1)
		return fmt.Sprint(g.Connections, g.HasUnresolvedConnections()), e.enter("u1", 9)
	}
	m1, r1 := run(false)
	m2, r2 := run(true)
	if m1 != m2 || m1 != "[] false" || r1.Outcome != OutcomeAdmitted || r2.Outcome != OutcomeAdmitted {
		t.Fatalf("%s %+v / %s %+v", m1, r1, m2, r2)
	}
}

// An unresolved (overflowed) slot is cleared by the entry's readback.
func TestReconcileClearsUnresolved(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	now := e.clk.Now()
	d := ConnectionsRecord{Epoch: 1, Alias: f.alias, OverflowEvents: 1, OverflowJoins: []SlotTime{{Slot: 1, At: now}}}
	e.put(ConnectionsKey(loc, 1, f.alias), &d)
	g := e.gate(1)
	g.setMarkers(f.alias, d.Markers())
	e.put(EpochKey(loc, 1), &g)
	e.mustAdmit("u1", 2)
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	r := e.enter("u1", 3)
	if g := e.gate(1); r.Outcome != OutcomeAdmitted || g.HasUnresolvedConnections() {
		t.Fatalf("%+v", r)
	}
}

func TestReconcileEdges(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	// nobody to reconcile for
	if err := e.svc.reconcile(e.ctx, loc, 1, "stranger"); err != nil {
		t.Fatal(err)
	}
	// an unknown epoch
	if err := e.svc.reconcile(e.ctx, loc, 2, "u1"); err == nil {
		t.Fatal("unknown epoch")
	}
	// a fresher readback already recorded is kept
	at := e.clk.Now().Add(time.Hour)
	alias := e.gate(1).Credentials[0].Alias
	e.put(ConnectionsKey(loc, 1, alias), &ConnectionsRecord{Epoch: 1, Alias: alias, Sessions: []SessionFact{},
		Readback: &ReadbackFact{At: at, Shown: []int{1}}})
	if err := e.svc.reconcile(e.ctx, loc, 1, "u1"); err != nil {
		t.Fatal(err)
	}
	if d, _ := e.conns(alias); !d.Readback.At.Equal(at) {
		t.Fatal(d.Readback)
	}
	// storage faults: the gate and the document inside the transaction
	for target, n := range map[string]int{"/epochs/1$": 2, "/connections/": 1} {
		e.clk.Add(DefaultReadbackInterval)
		e.db.fault = failNth("read", target, n)
		if err := e.svc.reconcile(e.ctx, loc, 1, "u1"); err == nil {
			t.Fatal(target)
		}
		e.db.fault = nil
	}
}

// The tx1 and tx2 document reads fail like any storage read.
func TestNoSlotDocumentReadFaults(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	e.mustAdmit("u1", 2)
	e.db.fault = failNth("read", "/connections/", 1)
	if r := e.enter("u1", 3); r.Reason != c.ReasonStorageUnavailable {
		t.Fatalf("%+v", r)
	}
	e.db.fault = nil
	ent := &entry{s: e.svc, req: EnterRequest{UserID: "u1"}, loc: loc}
	reason := func(g *GateRecord) (c.Reason, error) {
		var r c.Reason
		err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			var err error
			r, err = ent.noSlotReason(ctx, tx, g, "a", 2, e.clk.Now())
			return err
		})
		return r, err
	}
	e.db.fault = failNth("read", "/connections/", 1)
	if _, err := reason(&GateRecord{Epoch: 1}); err == nil {
		t.Fatal("no error")
	}
	e.db.fault = nil
	if r, err := reason(&GateRecord{Epoch: 1}); err != nil || r != c.ReasonPresenceUnavailable {
		t.Fatal(r, err)
	}
	g := e.gate(1)
	if r, err := reason(&g); err != nil || r != c.ReasonTooManyDevices {
		t.Fatal(r, err)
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

// RetireCredentials keeps the credential of a person the provider still shows.
func TestRetireCredentialsKeepsShownPerson(t *testing.T) {
	e := newEnv(t)
	a := e.mustAdmit("u1", 1)
	e.mustAdmit("u2", 1)
	if _, err := e.fake.Join(e.gate(1).RoomName, a.Credential.Reveal()); err != nil {
		t.Fatal(err)
	}
	e.clk.Add(DefaultTokenLifetime + DefaultPresenceFreshness)
	if n, err := e.svc.RetireCredentials(e.ctx, loc, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, ok := e.logged("u1", 1); ok {
		t.Fatal("a shown person's credential retired")
	}
}

// m5 (review PR 78): the settled read-error branch, deterministically. An
// attempt bound to epoch 1 by another execution: the non-owner's admission
// read fails.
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
