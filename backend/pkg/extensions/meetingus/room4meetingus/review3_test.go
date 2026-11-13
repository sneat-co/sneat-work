package room4meetingus

// Regression tests of the r3 review rulings of PR 78 (2026-11-13):
// retired_live (R3-m1), pruned supersessions and resolution by two clean
// readbacks (R3-m2), the EventRetry key (R3-M1).

import (
	"slices"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func TestRetryKey(t *testing.T) {
	at := time.Unix(10, 5)
	if k := RetryKey("e1", at); k != "e1-10000000005" || k == RetryKey("e1", at.Add(time.Nanosecond)) || k == RetryKey("e2", at) {
		t.Fatal(k)
	}
}

// R3-m1: a confirmed absence is contradicted like a supersession: a session
// that joined at or before Absent and left after Confirmed (plus the skew),
// or is open and was heard of only after Confirmed, or that a readback
// showed. Each stays unresolved until Cleared follows it.
func TestRetiredLiveFromDocument(t *testing.T) {
	through := tStart.Add(10 * time.Minute)
	conf := through.Add(DefaultPresenceFreshness)
	j, early, late := through.Add(-time.Minute), conf.Add(-time.Second), conf.Add(time.Minute)
	for _, tc := range []struct {
		name       string
		s          SessionFact
		shown      bool
		cleared    time.Time
		ever, live bool
	}{
		{"left after the confirmation", SessionFact{Slot: 1, JoinAt: &j, LeaveAt: &late, JoinReceivedAt: &j}, false, time.Time{}, true, true},
		{"left after it, cleared later", SessionFact{Slot: 1, JoinAt: &j, LeaveAt: &late, JoinReceivedAt: &j}, false, late.Add(time.Second), true, false},
		{"left before it", SessionFact{Slot: 1, JoinAt: &j, LeaveAt: &early, JoinReceivedAt: &j}, false, time.Time{}, false, false},
		{"open, heard of after it", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &late}, false, time.Time{}, true, true},
		{"open, known before it (lost leave)", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &j}, false, time.Time{}, false, false},
		{"joined after the absence", SessionFact{Slot: 1, JoinAt: &late, LeaveAt: &late, JoinReceivedAt: &late}, false, time.Time{}, false, false},
		{"another slot", SessionFact{Slot: 2, JoinAt: &j, LeaveAt: &late, JoinReceivedAt: &j}, false, time.Time{}, false, false},
		{"no join instant", SessionFact{Slot: 1, LeaveAt: &late}, false, time.Time{}, false, false},
		{"a readback showed it", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &j}, true, time.Time{}, true, true},
		{"a readback showed it, cleared later", SessionFact{Slot: 1, JoinAt: &j, JoinReceivedAt: &j}, true, late.Add(time.Second), true, false},
	} {
		d := ConnectionsRecord{Sessions: []SessionFact{tc.s}, Absent: []SlotTime{{Slot: 1, At: through}}, Confirmed: []SlotTime{{Slot: 1, At: conf}}}
		if tc.shown {
			d.RetiredShown = []SlotTime{{Slot: 1, At: late}}
		}
		if !tc.cleared.IsZero() {
			d.Cleared = &tc.cleared
		}
		ever, _ := d.contradictions()
		if len(ever) > 0 != tc.ever || d.UnresolvedLive() != tc.live || slices.Contains(d.Gaps(), AnomalyRetiredLive) != tc.ever {
			t.Error(tc.name, ever)
		}
	}
	if GapClassOf(AnomalyRetiredLive) != GapManual {
		t.Fatal("class")
	}
}

// R3-m1/m2: a readback records a shown device of a confirmed absence and
// ends the clean run; clean readbacks at least confirm apart set Cleared;
// the run keeps its latest 16 instants.
func TestObserveRetiredShownAndClean(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	a := e.gate(1).Credentials[0].Alias
	through := tStart.Add(time.Minute)
	j := tStart
	d := &ConnectionsRecord{Sessions: []SessionFact{{SessionID: "old", Slot: 1, JoinAt: &j}}, Absent: []SlotTime{{Slot: 1, At: through}},
		CleanRun: []time.Time{tStart}}
	at := tStart.Add(5 * time.Minute)
	sn := presenceSnapshot{At: at, Present: []p.PresentParticipant{{UserID: a + "-1", SessionID: "old"}}}
	if !d.observe(sn, a, []int{1}, time.Minute, DefaultPresenceFreshness) || len(d.RetiredShown) != 1 || d.CleanRun != nil || d.Cleared != nil {
		t.Fatalf("%+v", d)
	}
	for i := 1; i <= 20; i++ {
		d.observe(presenceSnapshot{At: at.Add(time.Duration(i) * 10 * time.Second)}, a, []int{1}, time.Minute, DefaultPresenceFreshness)
	}
	if len(d.CleanRun) != maxOmissionsPerSlot || d.Cleared == nil || !d.Cleared.Equal(at.Add(140*time.Second)) || d.UnresolvedLive() {
		t.Fatalf("%v %v", d.CleanRun, d.Cleared)
	}
}

// R3-m2: keepHistory stores the codes a change makes underivable; prune
// drops the supersessions whose credentials all retired (a widened one is
// kept by any credential superseded at or after its earliest instant).
func TestKeepHistoryAndPrune(t *testing.T) {
	at := tStart.Add(10 * time.Minute)
	j, after := at.Add(-time.Minute), at.Add(time.Minute)
	d := &ConnectionsRecord{Sessions: []SessionFact{{Slot: 1, JoinAt: &j, LeaveAt: &after, JoinReceivedAt: &j}},
		Supersessions: []Supersession{{Slot: 1, At: at, Through: at.Add(-DefaultPresenceFreshness)}}}
	if !d.keepHistory(func() { d.Supersessions = nil }) || !slices.Equal(d.Anomalies, []string{AnomalySupersededLive}) ||
		d.keepHistory(func() {}) || !slices.Contains(d.Gaps(), AnomalySupersededLive) {
		t.Fatal(d.Anomalies)
	}
	sup := func(slot int, t time.Time, retired bool) CredentialEntry {
		cr := CredentialEntry{UserID: "u", Slot: slot, SupersededAt: &t}
		if retired {
			cr.RetiredAt = &t
		}
		return cr
	}
	t1, t2 := at, at.Add(time.Minute)
	g := &GateRecord{Credentials: []CredentialEntry{sup(1, t1, true), sup(2, t2, false), {UserID: "u", Slot: 1}, sup(1, t2, false)}}
	g.Credentials[3].UserID = "other"
	d = &ConnectionsRecord{Supersessions: []Supersession{{Slot: 1, At: t1}, {Slot: 2, At: t2}, {Slot: 1, At: t2}, {Slot: 0, At: t1}}}
	d.Reappeared = []SlotTime{{Slot: 1, At: t2}} // an unresolved superseded_live keeps them all
	if d.prune(g, "u") || len(d.Supersessions) != 4 {
		t.Fatalf("%+v", d.Supersessions)
	}
	d.Cleared = new(t2.Add(time.Second))
	if !d.prune(g, "u") || !slices.Equal(d.Supersessions, []Supersession{{Slot: 2, At: t2}, {Slot: 0, At: t1}}) || d.prune(g, "u") {
		t.Fatalf("%+v", d.Supersessions)
	}
	if g := (&GateRecord{LiveSuperseded: []string{"a"}}); !g.retirable(at, DefaultPresenceFreshness) ||
		!g.unsettled(ParticipantEntry{UserID: "x", Alias: "a"}) {
		t.Fatal("an unresolved contradiction needs readbacks")
	}
	if got := knownSlots(&GateRecord{}, &ConnectionsRecord{Absent: []SlotTime{{Slot: 2}}, RetiredShown: []SlotTime{{Slot: 5}},
		Supersessions: []Supersession{{Slot: 0}, {Slot: 3}}}, "u", "a"); !slices.Equal(got, []int{2, 5, 3}) {
		t.Fatal(got)
	}
}

// R3-m3: tx1's read of the gate and admission of an existing epoch fails
// (joinEpoch), deterministically: no concurrency, one fresh request.
func TestJoinEpochReadFault(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	id := AttemptID("u2", rid(1))
	ent := &entry{s: e.svc, b: e.svc.cf.products[product], loc: loc, id: id,
		req: EnterRequest{UserID: "u2", Location: loc, RequestID: rid(1), Role: c.RoleParticipant}}
	e.put(AttemptKey(id), &AttemptRecord{UserID: "u2", Product: string(product), SpaceID: string(space), MeetingID: meetingID,
		Role: c.RoleParticipant, State: AttemptReceived})
	e.db.fault = failNth("read", "/admissions/"+id, 1)
	if _, err := ent.tx1(e.ctx); err == nil || !strings.Contains(err.Error(), "injected read fault") {
		t.Fatal(err)
	}
	e.db.fault = nil
	if st, err := ent.tx1(e.ctx); err != nil || st.epoch != 1 {
		t.Fatalf("%+v %v", st, err)
	}
}
