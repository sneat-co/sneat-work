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
