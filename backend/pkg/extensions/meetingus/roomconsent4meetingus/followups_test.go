package roomconsent4meetingus

// Tests of the consent follow-ups after PR 81 (round 4 m1, view = gate for
// held entries, the unknown-scope repair path, member status).

import (
	"errors"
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
