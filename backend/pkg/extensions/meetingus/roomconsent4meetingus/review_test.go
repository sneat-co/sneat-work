package roomconsent4meetingus

// The PR 81 review's reproductions (R1..R9), kept as permanent tests: each
// failed on the reviewed branch and passes with its fix.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// R1 (B1): the call moves between the view the person saw and their
// yes_call. The yes is refused state_changed, nothing is stored, and the
// interlock does not count them for the moved call.
func TestReviewRescheduleBetweenViewAndCallYes(t *testing.T) {
	e := asked(t, ScopeCall)
	e.answered("u1", YesCall)
	e.answered("u3", YesCall)
	v := e.view("u2")
	if v.Request == nil || v.Occurrence == nil || v.Occurrence.Start != "2027-01-15T09:00:00.000000Z" || v.Occurrence.ID != meetingID ||
		v.Request.OccurrenceStart != v.Occurrence.Start {
		t.Fatal(v.Request, v.Occurrence)
	}
	req := e.answerReq("u2", YesCall) // based on the view showing tStart
	n := len(e.stream("u2"))
	s := baseSchedule()
	s.StartsAt = tStart.Add(24 * time.Hour)
	s.EndsAt = s.StartsAt.Add(20 * time.Minute)
	e.sched.Set(s, nil)
	// the call ask named the old date and time: it lapsed; u1 asks again
	// and u1 and u3 agree to the moved call with fresh views
	if v := e.view("u1"); v.Request != nil || v.Mine == MineYesCall {
		t.Fatal("a moved call's ask and yes lapse", v.Request, v.Mine)
	}
	if res := e.ask("u1", ScopeCall); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	e.answered("u1", YesCall)
	e.answered("u3", YesCall)
	res := e.answer(req)
	if res.Outcome != OutcomeRefused || res.Reason != ReasonStateChanged || res.View.Occurrence.Start != "2027-01-16T09:00:00.000000Z" ||
		len(e.stream("u2")) != n {
		t.Fatalf("stale-view yes_call: %+v", res)
	}
	if ok, _, _, err := e.mayRecord(); ok || err != nil {
		t.Fatal("u2's yes to the old date counts", ok, err)
	}
	// the right occurrence but another start, or another id: refused too
	fresh := e.answerReq("u2", YesCall)
	for _, mod := range []func(r *AnswerRequest){
		func(r *AnswerRequest) { r.OccurrenceStart = "2027-01-16T09:00:00.000Z" }, // not microsecond-normalised
		func(r *AnswerRequest) { r.OccurrenceID = "sess2" },
		func(r *AnswerRequest) { r.OccurrenceID, r.OccurrenceStart = "", "" },
	} {
		r := fresh
		mod(&r)
		if res := e.answer(r); res.Reason != ReasonStateChanged {
			t.Fatal(res)
		}
	}
	if res := e.answer(fresh); res.Outcome != OutcomeRecorded || res.View.Mine != MineYesCall {
		t.Fatal(res)
	}
	st := e.stream("u2")
	if last := st[len(st)-1]; !last.Event.OccurrenceStart.Equal(s.StartsAt) || st[len(st)-2].Annex.AskedAt == nil {
		t.Fatal("the stored yes keeps the start shown; the ask keeps askedAt", last.Event, st[len(st)-2].Annex)
	}
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// a yes_series needs no occurrence echo
	e2 := asked(t, ScopeSeries)
	r := e2.answerReq("u2", YesSeries)
	r.OccurrenceID, r.OccurrenceStart = "", ""
	if res := e2.answer(r); res.Outcome != OutcomeRecorded {
		t.Fatal(res)
	}
}

// fillStream appends n call refusals of another call to uid's stream.
func (e *env) fillStream(uid string, n int) {
	e.t.Helper()
	k := streamKey(loc, series, uid)
	for done := 0; done < n; {
		if err := e.db.DB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			rw := consentstore4meetingus.On(tx)
			evs, err := rw.Load(ctx, k)
			if err != nil {
				return err
			}
			base := len(evs)
			var out []consent.Event
			for i := 0; i < 400 && done+i < n; i++ {
				o, err := consent.Apply(evs, consent.Command{ID: fmt.Sprintf("n:other%06d", len(evs)), Type: consent.CmdAnswer, User: consent.UserID(uid),
					Answer: consent.AnswerNo, Scope: consent.Scope{Kind: consent.ScopeCall, Occurrence: "sess2"}, OccurrenceStart: tStart.Add(7 * 24 * time.Hour),
					At: e.clk.Now(), Cause: consent.Cause{Kind: consent.CauseUser, By: consent.UserID(uid)}})
				if err != nil {
					return err
				}
				evs, out = append(evs, o...), append(out, o...)
			}
			done += len(out)
			return rw.AppendStored(ctx, k, base, out, nil, e.clk.Now())
		}); err != nil {
			e.t.Fatal(err)
		}
	}
}

// R3 (M2, round 2 M3c): no permanent lockout. A generation at its bound
// still counts; the next append that does not fit starts a new generation
// in which nothing earlier is in force (every yes void), and the person can
// consent again in it.
func TestReviewFullStream(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	n := len(e.stream("u2"))
	e.fillStream("u2", consentstore4meetingus.MaxEvents-n)
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal("a full generation still counts", ok, err)
	}
	// a yes that does not fit: a new generation of [ask, yes]
	e.ask("u1", ScopeCall)
	if res := e.answered("u2", YesCall); res.View.Mine != MineYesCall {
		t.Fatal(res.View.Mine)
	}
	if st := e.stream("u2"); len(st) != 2 || st[1].Event.Seq != 2 || st[1].Event.Scope.Kind != consent.ScopeCall {
		t.Fatal(st)
	}
	// the series yes of the earlier generation is void: the call yes alone counts
	if v := e.view("u2"); v.Mine != MineYesCall {
		t.Fatal(v.Mine)
	}
	// a reduction that does not fit: a new generation that starts with it
	e.fillStream("u2", consentstore4meetingus.MaxEvents-2)
	if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); res.Outcome != OutcomeRecorded {
		t.Fatal(res)
	}
	if st := e.stream("u2"); len(st) != 1 || st[0].Event.Answer != consent.AnswerNo {
		t.Fatal("a reduction during rollover is never lost", st)
	}
	if ok, _, _, err := e.mayRecord(); ok || err != nil {
		t.Fatal(ok, err)
	}
	// alternating reductions that change nothing append nothing (M3a)
	for i := range 20 {
		ch := []Choice{WithdrawSeries, NoSeries}[i%2]
		if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, Choice: ch, BasedOnSeq: i}); res.Outcome != OutcomeReplayed {
			t.Fatal(i, res)
		}
	}
	if len(e.stream("u2")) != 1 {
		t.Fatal(len(e.stream("u2")))
	}
	// the system withdrawal rolls over too
	e.fillStream("u2", consentstore4meetingus.MaxEvents-3)
	if res := e.answered("u2", YesSeries); res.View.Mine != MineYesSeries || len(e.stream("u2")) != consentstore4meetingus.MaxEvents {
		t.Fatal(res.View.Mine, len(e.stream("u2")))
	}
	w := c.ConsentWithdrawal{Product: product, SpaceID: space, SeriesID: series, UserID: "u2", RequestID: "membership-end-0001"}
	if err := e.cs.Withdraw(e.ctx, w); err != nil {
		t.Fatal(err)
	}
	if st := e.stream("u2"); len(st) != 1 || st[0].Event.Type != consent.EventWithdrawn {
		t.Fatal(st)
	}
	if ok, _, _, err := e.mayRecord(); ok || err != nil {
		t.Fatal(ok, err)
	}
	// the same withdrawal again appends nothing
	if err := e.cs.Withdraw(e.ctx, w); err != nil || len(e.stream("u2")) != 1 {
		t.Fatal(err)
	}
}

// R4 (m1): the same yes body after a withdrawal is not "replayed": it is
// decided afresh and refused (its view is stale), nothing stored.
func TestReviewYesReplayAfterWithdrawal(t *testing.T) {
	e := asked(t, ScopeSeries)
	yes := e.answerReq("u2", YesSeries)
	e.answer(yes)
	e.answered("u2", WithdrawSeries)
	n := len(e.stream("u2"))
	if res := e.answer(yes); res.Outcome != OutcomeRefused || res.Reason != ReasonStateChanged || res.View.Mine != MineWithdrawn || len(e.stream("u2")) != n {
		t.Fatal(res)
	}
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("a wrong yes")
	}
}

// R5 (M2): a refusal while the product's schedule (or authority) is down
// is held: the meeting is not recorded with the person in it, their view
// shows it, and their next answer stores it.
func TestReviewNoWhileScheduleDown(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	e.sched.Set(baseSchedule(), errors.New("down"))
	_, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries})
	var np *NotPersistedError
	if !errors.As(err, &np) || !np.Held || !errors.Is(err, consent.ErrBlockingNotPersisted) {
		t.Fatal(err)
	}
	// the same body again is held once
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries}); !errors.As(err, &np) || !np.Held {
		t.Fatal(err)
	}
	var h HoldRecord
	if !e.get(HoldKey(loc, "u2"), &h) || len(h.Entries) != 1 || h.Entries[0].Choice != WithdrawSeries {
		t.Fatal(h)
	}
	if ok, _, _, err := e.mayRecord(); ok || err == nil {
		t.Fatal("the schedule is down: nothing is recorded", ok, err)
	}
	e.sched.Set(baseSchedule(), nil)
	if ok, blocking, _, err := e.mayRecord(); ok || blocking != 1 || err != nil {
		t.Fatal("a held withdrawal blocks", ok, blocking, err)
	}
	n := len(e.stream("u2"))
	v := e.view("u2")
	if v.Mine != MineWithdrawn || v.BasedOnSeq != n+1 {
		t.Fatal("the view shows the held withdrawal", v.Mine, v.BasedOnSeq, n)
	}
	// the next answer stores the hold first (then its own answer; the
	// series ask is still open)
	if res := e.answered("u2", YesSeries); res.View.Mine != MineYesSeries {
		t.Fatal(res.View.Mine)
	}
	st := e.stream("u2")
	if len(st) != n+3 || st[n].Event.Type != consent.EventWithdrawn || !st[n].Annex.Held || st[n].Event.ClaimedAt.After(st[n+2].Event.At) {
		t.Fatal(st[n:])
	}
	if e.get(HoldKey(loc, "u2"), &h) {
		t.Fatal("the hold is stored and gone")
	}
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// a held reduction that the stream already has is not stored twice
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		{Scope: HoldSeries, Series: series, MeetingID: meetingID, CommandID: st[n].Event.CommandID, Choice: WithdrawSeries, At: tStart}}})
	if res := e.answered("u2", NoCall); len(e.stream("u2")) != n+4 || e.get(HoldKey(loc, "u2"), &h) {
		t.Fatal(res)
	}
}

// R6 (product-owner item 5, documented): a person the authority no longer
// authorises gets not_found and nothing is held for them.
func TestReviewNoWhenNoLongerMember(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	res, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "stranger-u2", Location: loc, Choice: WithdrawSeries})
	if err != nil || res.Outcome != OutcomeRefused || res.Reason != string(c.ReasonNotFound) || e.get(HoldKey(loc, "stranger-u2"), &HoldRecord{}) {
		t.Fatal(res, err)
	}
}

// R7: the yes transaction has read everything and is about to write; a
// withdrawal commits in between; the yes must not overtake it.
func TestReviewDeterministicYesWithdrawalInterleaving(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	e.ask("u1", ScopeCall)
	yes := e.answerReq("u2", YesCall)
	w := e.answerReq("u2", WithdrawSeries)
	paused, release := make(chan struct{}), make(chan struct{})
	first := make(chan struct{}, 1)
	first <- struct{}{}
	e.db.setFault(func(op, key string) error {
		if op != "write" {
			return nil
		}
		select {
		case <-first:
			close(paused)
			<-release
		default:
		}
		return nil
	})
	done := make(chan struct{})
	var yesErr error
	go func() { defer close(done); _, yesErr = e.cs.Answer(e.ctx, yes) }()
	<-paused
	_, wErr := e.cs.Answer(e.ctx, w)
	close(release)
	<-done
	e.db.setFault(nil)
	if wErr != nil {
		t.Fatal(wErr, yesErr)
	}
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("a wrong yes after an interleaved withdrawal")
	}
	if v := e.view("u2"); v.Mine != MineWithdrawn {
		t.Fatal("the withdrawal was overtaken:", v.Mine)
	}
}

// R8: refusals and withdrawals with odd client disclosure refs are
// recorded and block.
func TestReviewOddDisclosureRefusals(t *testing.T) {
	for i, ref := range []AnswerRequest{
		{Kind: "bogus", Hash: "zz", Version: 3, WordingID: "w", Locale: "xx"},
		{Kind: "group", Hash: "", Version: 5},
		{Kind: "", Hash: "abc", Version: 0},
		{Kind: "one_to_one", Hash: "abc", Version: 1},
		{Kind: "group", Hash: "abc", Version: 99},
	} {
		for _, ch := range []Choice{NoSeries, NoCall, WithdrawSeries, WithdrawCall} {
			e := asked(t, ScopeSeries)
			e.answered("u1", YesSeries)
			e.answered("u2", YesSeries)
			e.answered("u3", YesSeries)
			r := ref
			r.UserID, r.Location, r.Choice = "u2", loc, ch
			res, err := e.cs.Answer(e.ctx, r)
			ok, _, _, _ := e.mayRecord()
			if err != nil || res.Outcome != OutcomeRecorded || !res.Mismatch || ok {
				t.Errorf("ref %d %s: %+v %v (mayRecord=%v)", i, ch, res.Outcome+"/"+res.Reason, err, ok)
			}
		}
	}
}

// R9 (M3): every series id the consent store accepts is accepted by the
// membership-end withdrawer; a series id it does not makes consent
// unavailable.
func TestReviewMembershipWithdrawalSeriesIDShape(t *testing.T) {
	for _, id := range []string{"grp:2026.autumn", "a~b", "x.y-z_1"} {
		e := newEnv(t)
		s := baseSchedule()
		s.SeriesID = id
		e.sched.Set(s, nil)
		e.inRoom(gateWith("u1", "u2"))
		if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRequested {
			t.Fatal(id, res)
		}
		e.answered("u1", YesSeries)
		e.answered("u2", YesSeries)
		w := c.ConsentWithdrawal{Product: product, SpaceID: space, SeriesID: id, UserID: "u2", RequestID: "membership-end-0001"}
		if err := e.cs.Withdraw(e.ctx, w); err != nil {
			t.Fatal(id, err)
		}
		if ok, _, _, _ := e.mayRecord(); ok {
			t.Fatal(id, "u2's series yes still counts")
		}
	}
	// a series id the store cannot key: consent is unavailable, and an
	// invalid withdrawal still wraps ErrBlockingNotPersisted
	e := newEnv(t)
	s := baseSchedule()
	s.SeriesID = "a/b"
	e.sched.Set(s, nil)
	e.inRoom(gateWith("u1", "u2"))
	if v := e.view("u2"); v.Reason != ReasonConsentUnavailable {
		t.Fatal(v)
	}
	if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, RequestID: "some-request-00001", Choice: YesSeries}); res.Reason != ReasonConsentUnavailable {
		t.Fatal(res)
	}
	var np *NotPersistedError
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); !errors.As(err, &np) || !np.Held ||
		!errors.Is(err, ErrInvalidSeries) {
		t.Fatal(err)
	}
	if ok, _, _, err := e.mayRecord(); ok || !errors.Is(err, ErrInvalidSeries) {
		t.Fatal(ok, err)
	}
	for _, w := range []c.ConsentWithdrawal{
		{Product: product, SpaceID: space, SeriesID: "a/b", UserID: "u2", RequestID: "membership-end-0001"},
		{Product: product, SpaceID: space, SeriesID: series, UserID: "u2", RequestID: "short"},
	} {
		if err := e.cs.Withdraw(e.ctx, w); !errors.Is(err, consent.ErrBlockingNotPersisted) {
			t.Fatal(w, err)
		}
		if err := e.db.DB.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return e.cs.WithdrawInTx(ctx, tx, w)
		}); !errors.Is(err, consent.ErrBlockingNotPersisted) {
			t.Fatal(w, err)
		}
	}
	_ = strings.Contains
}
