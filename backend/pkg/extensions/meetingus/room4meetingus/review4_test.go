package room4meetingus

// Regression tests for the feed-review carry-over m2 of F16b (2026-11-13):
// a live retired_live / superseded_live clears ONLY through Cleared.

import (
	"slices"
	"testing"
	"time"
)

var m2Base = time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)

func m2At(sec int) time.Time { return m2Base.Add(time.Duration(sec) * time.Second) }

func m2Ptr(sec int) *time.Time { t := m2At(sec); return &t }

// a slot-1 absence confirmed at 115 (through 100) and a device that joined at
// 50 and left at 200: retired_live at 200, unresolved.
func m2Doc() *ConnectionsRecord {
	return &ConnectionsRecord{Epoch: 1, Alias: "a",
		Sessions:  []SessionFact{{SessionID: "s1", Slot: 1, JoinAt: m2Ptr(50), JoinReceivedAt: m2Ptr(50), LeaveAt: m2Ptr(200), LeaveReceivedAt: m2Ptr(200), Joins: 1, Leaves: 1}},
		Absent:    []SlotTime{{Slot: 1, At: m2At(100)}},
		Confirmed: []SlotTime{{Slot: 1, At: m2At(115)}}}
}

func TestReview4LiveContradictionKeptUntilCleared(t *testing.T) {
	d := m2Doc()
	if !d.UnresolvedLive() {
		t.Fatal("setup: retired_live expected")
	}
	// a change that keeps the contradiction derivable stores nothing
	if d.keepHistory(func() { d.OverflowEvents = 0 }) || len(d.Contradicted) != 0 {
		t.Fatal("kept a still-derivable contradiction")
	}
	// a newer confirmed absence (through 300, confirmed 315) hides the source
	stored := d.keepHistory(func() {
		laterSlotTime(&d.Absent, 1, m2At(300))
		laterSlotTime(&d.Confirmed, 1, m2At(315))
	})
	if !stored || len(d.derive()) != 0 || !d.UnresolvedLive() || !slices.Contains(d.Anomalies, AnomalyRetiredLive) ||
		!slices.Equal(d.Contradicted, []SlotCode{{Slot: 1, Code: AnomalyRetiredLive, At: m2At(200)}}) {
		t.Fatalf("stored %v live %v kept %+v anomalies %v", stored, d.UnresolvedLive(), d.Contradicted, d.Anomalies)
	}
	if !slices.Contains(d.Gaps(), AnomalyRetiredLive) {
		t.Fatal("the gap must stay in the facts")
	}
	d.Cleared = m2Ptr(200) // not after the contradiction
	if !d.UnresolvedLive() {
		t.Fatal("cleared at the contradiction instant must not resolve it")
	}
	d.Cleared = m2Ptr(201)
	if d.UnresolvedLive() || !slices.Contains(d.Gaps(), AnomalyRetiredLive) {
		t.Fatal("Cleared after the contradiction resolves it; the gap stays")
	}
	// a contradiction already resolved when its source goes is not kept
	d = m2Doc()
	d.Cleared = m2Ptr(250)
	d.keepHistory(func() { laterSlotTime(&d.Confirmed, 1, m2At(315)) })
	if len(d.Contradicted) != 0 {
		t.Fatal(d.Contradicted)
	}
}

func TestReview4KeepContradicted(t *testing.T) {
	d := &ConnectionsRecord{}
	if !d.keepContradicted(SlotCode{Slot: 2, Code: AnomalyRetiredLive, At: m2At(10)}) ||
		!d.keepContradicted(SlotCode{Slot: 1, Code: AnomalySupersededLive, At: m2At(10)}) ||
		!d.keepContradicted(SlotCode{Slot: 1, Code: AnomalyRetiredLive, At: m2At(10)}) ||
		d.keepContradicted(SlotCode{Slot: 1, Code: AnomalyRetiredLive, At: m2At(5)}) ||
		!d.keepContradicted(SlotCode{Slot: 1, Code: AnomalyRetiredLive, At: m2At(20)}) {
		t.Fatal("keep results")
	}
	want := []SlotCode{{1, AnomalyRetiredLive, m2At(20)}, {1, AnomalySupersededLive, m2At(10)}, {2, AnomalyRetiredLive, m2At(10)}}
	if !slices.Equal(d.Contradicted, want) || !d.contradictedAt(1).Equal(m2At(20)) || !d.contradictedAt(3).IsZero() {
		t.Fatalf("%+v", d.Contradicted)
	}
}

// An omission readback taken at or before the contradiction (here 3 s
// before the leave, within the skew) is never paired with a later one: the
// newer absence that would have hidden the retired_live is not confirmed.
func TestReview4OmissionsBeforeTheContradictionAreNotPaired(t *testing.T) {
	d := m2Doc()
	d.Omitted = []SlotTime{{Slot: 1, At: m2At(197)}, {Slot: 2, At: m2At(150)}}
	d.omit(1, m2At(217), 20*time.Second, 15*time.Second)
	if at, _ := slotTime(d.Absent, 1); !at.Equal(m2At(100)) || !d.UnresolvedLive() ||
		!slices.Equal(d.Omitted, []SlotTime{{Slot: 1, At: m2At(217)}, {Slot: 2, At: m2At(150)}}) {
		t.Fatalf("absent %v live %v omitted %+v", at, d.UnresolvedLive(), d.Omitted)
	}
	// two omissions after the contradiction confirm a newer absence; the
	// contradiction it hides is kept (through keepHistory) until Cleared
	d.keepHistory(func() { d.omit(1, m2At(240), 20*time.Second, 15*time.Second) })
	if at, _ := slotTime(d.Absent, 1); !at.Equal(m2At(202)) || !d.UnresolvedLive() || len(d.Contradicted) != 1 {
		t.Fatalf("absent %v live %v kept %+v", at, d.UnresolvedLive(), d.Contradicted)
	}
}
