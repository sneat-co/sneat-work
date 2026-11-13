package roomconsent4meetingus

// Tests of the consent follow-ups after PR 81 (round 4 m1, view = gate for
// held entries, the unknown-scope repair path, member status).

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// R4-m1, the reviewer's reproduction kept as a test: a yes that commits
// inside the withdrawal's last attempt (after its read, before its failing
// write) must not audit the held withdrawal away. The hold records the
// stream head when it is written, so the yes is not "later".
func TestR4YesCommitsInsideLastAttempt(t *testing.T) {
	e, _ := twoMeetings(t)
	d := baseDisclosure()
	d.Version = 2 // u2's series yes no longer counts
	e.disc.Set(d, nil)
	if v := e.view("u2"); v.Request == nil {
		e.clk.Add(2 * time.Minute)
		e.ask("u1", ScopeSeries)
	}
	e.answered("u1", YesSeries)
	e.answered("u3", YesSeries)
	y := e.answerReq("u2", YesSeries) // the yes, prepared from the view
	e.clk.Add(time.Second)
	var attempts, inYes int32
	var yres AnswerResult
	var yerr error
	e.db.setFault(func(op, key string) error {
		if op != "write" || !strings.Contains(key, "recordingConsents/") || atomic.LoadInt32(&inYes) == 1 {
			return nil
		}
		if atomic.AddInt32(&attempts, 1) == int32(consent.MaxBlockingAttempts) {
			atomic.StoreInt32(&inYes, 1)
			yres, yerr = e.cs.Answer(e.ctx, y) // commits inside the last attempt
			atomic.StoreInt32(&inYes, 0)
		}
		return errors.New("store write failed")
	})
	_, werr := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries, BasedOnSeq: 77})
	e.db.setFault(nil)
	if yerr != nil || yres.Outcome != OutcomeRecorded || !StopsRecording(werr) {
		t.Fatal("precondition", yres, yerr, werr)
	}
	var h HoldRecord
	if !e.get(HoldKey(loc, "u2"), &h) || len(h.Entries) != 1 || h.Entries[0].BasedOnSeq != len(e.stream("u2")) {
		t.Fatalf("the hold records the head when written: %+v (head %d)", h.Entries, len(e.stream("u2")))
	}
	e.clk.Add(time.Hour)
	e.answer(e.reqAt(locB, "u2", NoCall))
	if ok, _, err := e.mayRecordAt(loc); ok || err != nil {
		t.Fatal("the held withdrawal must revoke the yes that committed during its attempt", ok, err)
	}
	if e.get(HoldAuditKey(loc, "u2", h.Entries[0].CommandID), &HoldAuditRecord{}) {
		t.Fatal("applied, not audited")
	}
}

// The hold's head read is best effort: unreadable, the entry records -1
// (always applied).
func TestHoldHeadUnreadable(t *testing.T) {
	e, _ := twoMeetings(t)
	e.db.setFault(func(op, key string) error {
		if strings.Contains(key, "recordingConsents/") && (op == "write" || op == "read" && !strings.Contains(key, "/calls/")) {
			return errors.New("store down")
		}
		return nil
	})
	_, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries})
	e.db.setFault(nil)
	var h HoldRecord
	if !StopsRecording(err) || !e.get(HoldKey(loc, "u2"), &h) || h.Entries[0].Scope != HoldSeries || h.Entries[0].BasedOnSeq != -1 {
		t.Fatalf("%v %+v", err, h.Entries)
	}
}

// A2: a held entry that a later yes would leave in force (it is audited
// when stored) still blocks MayRecordNow while it is held, so the person's
// own view shows the reduction, not the yes; once stored (audited) both
// show the yes.
func TestViewMatchesGateForHeldEntries(t *testing.T) {
	e, _ := twoMeetings(t)
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{{Scope: HoldSeries, Series: series,
		MeetingID: meetingID, CommandID: "h:held", Choice: WithdrawSeries, At: e.clk.Now().Add(-time.Minute), BasedOnSeq: 0}}})
	for _, l := range []room4meetingus.Location{loc, locB} {
		ok, _, err := e.mayRecordAt(l)
		v, verr := e.cs.Consent(e.ctx, Request{UserID: "u2", Location: l})
		if ok || err != nil || verr != nil || v.Mine != MineWithdrawn || v.Recording != RecordingWaiting {
			t.Fatalf("%s: gate %v %v; view %s %s %v", l.MeetingID, ok, err, v.Mine, v.Recording, verr)
		}
	}
	// a held entry stored already (the hold not yet rewritten) shows too
	w := newWriter(consentstore4meetingus.Summary{}, "u2", false)
	st := &state{key: streamKey(loc, series, "u2"), series: series, occ: consent.Occurrence{ID: meetingID, Start: tStart},
		hold: HoldRecord{Entries: []HoldEntry{{Scope: HoldSeries, Series: series, MeetingID: meetingID, CommandID: "h:x", Choice: NoSeries, At: tStart}}}}
	if _, _, err := w.apply(reductionCommand("h:x", WithdrawSeries, "u2", st.occ, tStart, consent.Disclosure{}), consentstore4meetingus.Annex{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.held(st, true, tStart); err != nil || len(w.out) != 1 {
		t.Fatal("in force already: nothing more", err, len(w.out))
	}
	// stored by an answer in B: audited (the yes came later), both show it
	e.answer(e.reqAt(locB, "u2", NoCall))
	if ok, _, _ := e.mayRecordAt(loc); !ok || e.mineAt(loc, "u2") != MineYesSeries {
		t.Fatal("after the audit the gate and the view agree on the yes", ok, e.mineAt(loc, "u2"))
	}
}

// The recording line is MayRecordNow's: a cancelled meeting with a request
// open is waiting, never off.
func TestViewRecordingLineCancelled(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	if v := e.view("u2"); v.Recording != RecordingOff {
		t.Fatal("precondition", v.Recording)
	}
	s := baseSchedule()
	s.Cancelled = true
	e.sched.Set(s, nil)
	if v := e.view("u2"); v.Recording != RecordingWaiting {
		t.Fatal(v.Recording)
	}
}

// repairEnv: twoMeetings (sess1, sess2 of series1, everyone agreed) plus
// schedules of other meetings the person's held entries may name: sess3 of
// series1, sessX of series2, sessC of series2 (cancelled) and sessBad of a
// series the store cannot key. Any other meeting's schedule fails.
func repairEnv(t *testing.T) (*env, *multiSched) {
	e, ms := twoMeetings(t)
	add := func(id, ser string, cancelled bool) {
		s := baseSchedule()
		s.MeetingID, s.SeriesID, s.OccurrenceRevision, s.Cancelled = id, ser, "rev-"+id, cancelled
		ms.mu.Lock()
		ms.by[id] = s
		ms.mu.Unlock()
	}
	add("sess3", series, false)
	add("sessX", "series2", false)
	add("sessC", "series2", true)
	add("sessBad", "bad/series", false)
	return e, ms
}

func (e *env) holdOf(uid string) HoldRecord {
	e.t.Helper()
	var h HoldRecord
	e.get(HoldKey(loc, uid), &h)
	return h
}

func unknownEntry(meeting, cmd string, ch Choice, at time.Time) HoldEntry {
	return HoldEntry{Scope: HoldUnknown, MeetingID: meeting, CommandID: cmd, Choice: ch, At: at, BasedOnSeq: -1}
}

// A3: a read in another meeting re-scopes an entry of unknown scope from
// its meeting's schedule: a series refusal to its series, a call one to its
// call, a cancelled meeting's call refusal to a series withdrawal (the
// widest it could have meant). The person is then unblocked where the
// entry does not apply, and an answer in its series stores it.
func TestRepairResolvesUnknownScope(t *testing.T) {
	e, _ := repairEnv(t)
	now := e.clk.Now()
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		unknownEntry("sess3", "h:call3", NoCall, now),
		unknownEntry("sessX", "h:seriesX", NoSeries, now),
		unknownEntry("sessC", "h:callC", WithdrawCall, now),
	}})
	if ok, _, _ := e.mayRecordAt(locB); ok {
		t.Fatal("precondition: unknown scope blocks every meeting")
	}
	v := e.view("u2") // a read in sess1 repairs the hold
	if v.Mine != MineYesSeries || v.MineHeld {
		t.Fatalf("nothing applies to sess1 any more: %s %v", v.Mine, v.MineHeld)
	}
	h := e.holdOf("u2")
	want := map[string]HoldEntry{
		"h:call3":   {Scope: HoldCall, Series: series, Choice: NoCall},
		"h:seriesX": {Scope: HoldSeries, Series: "series2", Choice: NoSeries},
		"h:callC":   {Scope: HoldSeries, Series: "series2", Choice: WithdrawSeries},
	}
	for _, x := range h.Entries {
		w, ok := want[x.CommandID]
		if !ok || x.Scope != w.Scope || x.Series != w.Series || x.Choice != w.Choice || x.BasedOnSeq != -1 {
			t.Errorf("%+v", x)
		}
		delete(want, x.CommandID)
	}
	// the two series2 entries share a key: the newest wins (equal At: the later one)
	if len(want) != 1 {
		t.Fatalf("left %v of %+v", want, h.Entries)
	}
	for _, l := range []room4meetingus.Location{loc, locB} {
		if ok, _, err := e.mayRecordAt(l); !ok || err != nil {
			t.Fatal(l.MeetingID, "series1's meetings are recordable again", ok, err)
		}
	}
	if !h.blocks("series2", "any") || !h.blocks(series, "sess3") {
		t.Fatal("the resolved entries block their series and call")
	}
}

// A3: an entry of unknown scope whose meeting cannot be resolved (its
// schedule fails, names another meeting, or a series the store cannot key)
// keeps blocking, is surfaced as mineHeld, and an answer in a meeting
// stores it there as a series withdrawal: from then on it blocks every
// other series, not that one; it is never dropped.
func TestRepairUnresolvableKeepsBlocking(t *testing.T) {
	for _, meeting := range []string{"gone1", "sessBad", "bad id"} {
		e, _ := repairEnv(t)
		e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
			unknownEntry(meeting, "h:gone", NoCall, e.clk.Now())}})
		v := e.view("u2")
		if v.Mine != MineWithdrawn || !v.MineHeld {
			t.Fatalf("%s: %s %v", meeting, v.Mine, v.MineHeld)
		}
		if ok, _, _ := e.mayRecordAt(loc); ok {
			t.Fatal(meeting, "it blocks")
		}
		// the person confirms: their yes here stores the withdrawal first
		e.clk.Add(time.Minute)
		if res := e.answer(e.reqAt(loc, "u2", YesSeries)); res.Outcome != OutcomeRecorded || res.View.MineHeld || res.View.Mine != MineYesSeries {
			t.Fatal(meeting, res)
		}
		st := e.stream("u2")
		if ev := st[len(st)-3].Event; ev.CommandID != "h:gone" || ev.Type != consent.EventWithdrawn || ev.Scope.Kind != consent.ScopeSeries {
			t.Fatalf("%s: %+v", meeting, ev)
		}
		if ok, _, _ := e.mayRecordAt(locB); !ok {
			t.Fatal(meeting, "series1 is decided by its stream now")
		}
		if h := e.holdOf("u2"); len(h.Entries) != 1 || !h.blocks("series2", "sessX") || h.blocks(series, "sess2") {
			t.Fatalf("%s: kept for every other series: %+v", meeting, h.Entries)
		}
	}
}

// A3 bounds: at most maxResolve schedules per request; past
// MaxAppliedSeries an unresolved entry is not stored any more and keeps
// blocking; a resolved entry older than one of its key is superseded.
func TestRepairBounds(t *testing.T) {
	e, ms := repairEnv(t)
	now := e.clk.Now()
	var entries []HoldEntry
	for i := range maxResolve + 1 {
		id := fmt.Sprintf("sessY%d", i)
		s := baseSchedule()
		s.MeetingID, s.SeriesID, s.OccurrenceRevision = id, fmt.Sprintf("seriesY%d", i), "r"
		ms.by[id] = s
		entries = append(entries, unknownEntry(id, "h:"+id, NoSeries, now))
	}
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: entries})
	unknown := func() int {
		n := 0
		for _, x := range e.holdOf("u2").Entries {
			if x.Scope == HoldUnknown {
				n++
			}
		}
		return n
	}
	if e.view("u2"); unknown() != 1 {
		t.Fatal("one read repairs maxResolve entries", unknown())
	}
	if e.view("u2"); unknown() != 0 {
		t.Fatal("the next read repairs the rest", unknown())
	}
	// newest wins: a later series2 entry supersedes the resolved one
	h := HoldRecord{Entries: []HoldEntry{{Scope: HoldSeries, Series: "series2", CommandID: "newer", Choice: WithdrawSeries, At: now.Add(time.Minute)}}}
	if got := h.newest(HoldEntry{Scope: HoldSeries, Series: "series2", CommandID: "older", Choice: NoSeries, At: now}); len(got.Entries) != 1 ||
		got.Entries[0].CommandID != "newer" {
		t.Fatal(got.Entries)
	}
	// AppliedIn full: not stored here, keeps blocking, shown as held
	full := unknownEntry("gone1", "h:full", NoSeries, now)
	for i := range MaxAppliedSeries {
		full.AppliedIn = append(full.AppliedIn, fmt.Sprintf("other%d", i))
	}
	e2, _ := repairEnv(t)
	e2.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{full}})
	n := len(e2.stream("u2"))
	if res := e2.answer(e2.reqAt(loc, "u2", NoCall)); !res.View.MineHeld || len(e2.stream("u2")) != n+1 {
		t.Fatal("only the answer is stored", res, len(e2.stream("u2"))-n)
	}
	if ok, _, _ := e2.mayRecordAt(loc); ok || len(e2.holdOf("u2").Entries) != 1 {
		t.Fatal("it keeps blocking")
	}
}

// A3 repair failures change nothing: a hold that cannot be read or written
// for the repair leaves the entry blocking and the view is served; a person
// without a hold, or whose entries cannot be resolved, writes nothing.
func TestRepairFailures(t *testing.T) {
	e, _ := repairEnv(t)
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		unknownEntry("sessX", "h:x", NoSeries, e.clk.Now())}})
	e.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, holdsCollection) {
			return errors.New("hold down")
		}
		return nil
	})
	if v := e.view("u2"); v.Mine != MineNoSeries || !v.MineHeld {
		t.Fatal("the unrepaired hold still blocks the view", v.Mine)
	}
	e.db.setFault(nil)
	if h := e.holdOf("u2"); h.Entries[0].Scope != HoldUnknown {
		t.Fatal(h.Entries)
	}
	b, _ := e.cs.binding(loc)
	if e.cs.repair(e.ctx, b, loc, "u7") {
		t.Fatal("no hold: nothing to repair")
	}
	e.put(HoldKey(loc, "u7"), &HoldRecord{Product: string(product), UserID: "u7", Entries: []HoldEntry{unknownEntry("gone1", "h:g", NoSeries, e.clk.Now())}})
	if e.cs.repair(e.ctx, b, loc, "u7") {
		t.Fatal("unresolvable: unchanged")
	}
	e.put(HoldKey(loc, "u8"), &HoldRecord{Product: string(product), UserID: "someone-else", Entries: []HoldEntry{unknownEntry("sessX", "h:g", NoSeries, e.clk.Now())}})
	if e.cs.repair(e.ctx, b, loc, "u8") {
		t.Fatal("a hold of someone else is never repaired")
	}
	e.db.setFault(func(op, key string) error {
		if strings.Contains(key, holdsCollection) {
			return errors.New("hold down")
		}
		return nil
	})
	if e.cs.repair(e.ctx, b, loc, "u2") {
		t.Fatal("an unreadable hold is not repaired")
	}
	e.db.setFault(nil)
}

// A5: a schedule without an OccurrenceRevision makes only the call-scoped
// prompt and answers unavailable; series consent keeps working.
func TestNoRevisionSeriesOnly(t *testing.T) {
	e := newEnv(t)
	s := baseSchedule()
	s.OccurrenceRevision = ""
	e.sched.Set(s, nil)
	e.inRoom(gateWith("u1", "u2", "u3"))
	if v := e.view("u2"); v.Reason != "" || v.Disclosure == nil || v.Occurrence.Revision != "" {
		t.Fatalf("series consent is available: %+v", v)
	}
	if res := e.ask("u1", ScopeCall); res.Outcome != OutcomeRefused || res.Reason != ReasonConsentUnavailable {
		t.Fatal("no call ask", res)
	}
	e.clk.Add(time.Minute)
	if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	if res := e.answer(e.answerReq("u2", YesCall)); res.Reason != ReasonConsentUnavailable {
		t.Fatal("no call yes", res)
	}
	for _, u := range []string{"u1", "u2", "u3"} {
		e.answered(u, YesSeries)
	}
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal("series consent records", ok, err)
	}
	// a call refusal is still accepted (against the series prompt: no mismatch)
	if res := e.answered("u2", NoCall); res.Mismatch || res.View.Mine != MineSeriesExceptCall {
		t.Fatal(res)
	}
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("refused")
	}
	// a call request stored without a revision is not shown
	r := e.requests()
	r.SeriesAsk = nil
	r.CallAsks = []Ask{{ID: "q1", Scope: ScopeCall, MeetingID: meetingID, OccurrenceStart: tStart, AskedBy: "u1", ClientRequestID: "client-request-0001",
		LapsesAt: tStart.Add(time.Hour)}}
	e.put(RequestsKey(loc, series), &r)
	if v := e.view("u3"); v.Request != nil {
		t.Fatal(v.Request)
	}
}
