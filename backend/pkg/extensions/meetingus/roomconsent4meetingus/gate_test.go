package roomconsent4meetingus

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// allYes: u1..u3 in the room, all agreed to the series.
func allYes(t *testing.T) *env {
	e := asked(t, ScopeSeries)
	for _, u := range []string{"u1", "u2", "u3"} {
		e.answered(u, YesSeries)
	}
	return e
}

// MayRecordNow: everyone in the safety set must consent, under a current
// disclosure, and the gate must be safe.
func TestMayRecordNow(t *testing.T) {
	stamp := tStart
	for name, tc := range map[string]struct {
		mod    func(e *env, g *room4meetingus.GateRecord)
		ok     bool
		block  int
		unsafe bool
	}{
		"everyone agreed": {func(*env, *room4meetingus.GateRecord) {}, true, 0, false},
		"a live superseded credential of someone who did not agree": {func(_ *env, g *room4meetingus.GateRecord) {
			g.Credentials = append(g.Credentials, room4meetingus.CredentialEntry{AdmissionID: "adm-u4", UserID: "u4", Alias: "alias-u4", SupersededAt: &stamp})
		}, false, 1, false},
		"a retired credential does not count": {func(_ *env, g *room4meetingus.GateRecord) {
			g.Credentials = append(g.Credentials, room4meetingus.CredentialEntry{AdmissionID: "adm-u4", UserID: "u4", Alias: "alias-u4", RetiredAt: &stamp})
		}, true, 0, false},
		"an open admission counts": {func(_ *env, g *room4meetingus.GateRecord) {
			g.OpenAdmissions = append(g.OpenAdmissions, room4meetingus.OpenAdmissionEntry{AdmissionID: "adm-u5", UserID: "u5"})
		}, false, 1, false},
		"a connection the gate cannot map": {func(_ *env, g *room4meetingus.GateRecord) {
			g.Connections = append(g.Connections, room4meetingus.ConnectionEntry{SessionID: "x", Alias: "ghost"})
		}, false, 0, true},
		"a left connection of an unknown alias does not count": {func(_ *env, g *room4meetingus.GateRecord) {
			g.Connections = append(g.Connections, room4meetingus.ConnectionEntry{SessionID: "x", Alias: "ghost", LeftAt: &stamp})
		}, true, 0, false},
		"a live device the room lost track of": {func(_ *env, g *room4meetingus.GateRecord) {
			g.LiveSuperseded = []string{"alias-u1"}
		}, false, 0, true},
		"one refused":  {func(e *env, _ *room4meetingus.GateRecord) { e.answered("u2", NoCall) }, false, 1, false},
		"one withdrew": {func(e *env, _ *room4meetingus.GateRecord) { e.answered("u3", WithdrawSeries) }, false, 1, false},
		"the disclosure changed": {func(e *env, _ *room4meetingus.GateRecord) {
			d := baseDisclosure()
			d.Version = 2
			e.disc.Set(d, nil)
		}, false, 3, false},
		"the call moved (series yes still counts)": {func(e *env, _ *room4meetingus.GateRecord) {
			s := baseSchedule()
			s.StartsAt = tStart.Add(time.Hour)
			e.sched.Set(s, nil)
		}, true, 0, false},
	} {
		e := allYes(t)
		g := gateWith("u1", "u2", "u3")
		tc.mod(e, &g)
		e.inRoom(g)
		ok, n, unsafe, err := e.mayRecord()
		if err != nil || ok != tc.ok || n != tc.block || unsafe != tc.unsafe {
			t.Errorf("%s: ok=%v blocking=%d unsafe=%v err=%v", name, ok, n, unsafe, err)
		}
	}
}

// A call yes counts only for its call as scheduled.
func TestMayRecordNowCallYes(t *testing.T) {
	e := asked(t, ScopeCall)
	for _, u := range []string{"u1", "u2", "u3"} {
		e.answered(u, YesCall)
	}
	if ok, _, _, _ := e.mayRecord(); !ok {
		t.Fatal("not ok")
	}
	s := baseSchedule()
	s.StartsAt = tStart.Add(time.Hour)
	e.sched.Set(s, nil)
	if ok, n, _, _ := e.mayRecord(); ok || n != 3 {
		t.Fatal("a moved call", ok, n)
	}
}

func TestMayRecordNowFailsClosed(t *testing.T) {
	e := allYes(t)
	run := func(loc room4meetingus.Location, epoch int) error {
		return e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			ok, _, _, err := e.cs.MayRecordNow(ctx, tx, loc, epoch)
			if ok {
				t.Fatal("ok on a failure")
			}
			return err
		})
	}
	if err := run(loc, 0); err == nil {
		t.Fatal("epoch 0")
	}
	if err := run(room4meetingus.Location{Product: noConsent, SpaceID: space, MeetingID: meetingID}, 1); err == nil {
		t.Fatal("a product without consent")
	}
	if err := run(loc, 2); err == nil {
		t.Fatal("an epoch without a gate")
	}
	e.disc.Set(c.ConsentDisclosure{}, errors.New("down"))
	if err := run(loc, 1); err == nil {
		t.Fatal("disclosure down")
	}
	e.disc.Set(baseDisclosure(), nil)
	e.sched.Set(c.Schedule{}, errors.New("down"))
	if err := run(loc, 1); err == nil {
		t.Fatal("schedule down")
	}
	e.sched.Set(baseSchedule(), nil)
	for _, part := range []string{"/epochs/1", "recordingConsents/"} {
		p := part
		e.db.setFault(func(op, key string) error {
			if strings.Contains(key, p) {
				return errors.New("read failed")
			}
			return nil
		})
		if err := run(loc, 1); err == nil {
			t.Fatal(p)
		}
	}
	e.db.setFault(nil)
	// the view's waiting line fails with the streams it reads
	e.db.setFault(func(op, key string) error {
		if strings.Contains(key, consentstore4meetingus.HeadKey(streamKey(loc, series, "u3")).String()) {
			return errors.New("read failed")
		}
		return nil
	})
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u1", Location: loc}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
}

// A meeting without a series is its own series.
func TestMeetingWithoutSeries(t *testing.T) {
	e := newEnv(t)
	s := baseSchedule()
	s.SeriesID = ""
	e.sched.Set(s, nil)
	e.inRoom(gateWith("u1"))
	e.ask("u1", ScopeSeries)
	e.answered("u1", YesSeries)
	var r RequestsRecord
	if !e.get(RequestsKey(loc, meetingID), &r) || r.Series != meetingID {
		t.Fatal(r)
	}
	if _, n, _, _ := e.mayRecord(); n != 0 {
		t.Fatal(n)
	}
	if d, last := e.disc.Calls(); d == 0 || last.SeriesID != meetingID {
		t.Fatal(last)
	}
}

// NO participant view tells refused from unanswered, or counts anyone: the
// views of two rooms that differ only in another person's refusal versus
// silence are byte-identical, for every other viewer, and name no count.
func TestNoCountsAndNoRefusedVersusUnanswered(t *testing.T) {
	var views [2][]string
	for i, refuse := range []bool{false, true} {
		e := asked(t, ScopeSeries)
		e.answered("u1", YesSeries)
		if refuse {
			e.answered("u3", NoSeries)
		}
		for _, viewer := range []string{"u1", "u2", "mentor1"} {
			v := e.view(viewer)
			views[i] = append(views[i], mustJSON(t, v))
			ask, _ := e.cs.Ask(e.ctx, AskRequest{UserID: viewer, Location: loc, RequestID: "ask-request-leak01", Scope: ScopeSeries})
			views[i] = append(views[i], mustJSON(t, ask))
		}
		res := e.answer(e.answerReq("u2", YesCall))
		views[i] = append(views[i], mustJSON(t, res))
	}
	for j := range views[0] {
		if views[0][j] != views[1][j] {
			t.Fatalf("differs:\n%s\n%s", views[0][j], views[1][j])
		}
		for _, w := range []string{"blocking", "count", `"no_`, "u3", "c-u3", "unanswered"} {
			if strings.Contains(views[0][j], w) {
				t.Fatalf("%q in %s", w, views[0][j])
			}
		}
	}
}

// An answer racing a withdrawal: the withdrawal is never lost. Either it
// is recorded after the yes (and is in force) or the yes, which did not see
// it, is refused. go test -count=30.
func TestYesRacingWithdrawal(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	yes := e.answerReq("u2", YesCall) // based on the head before the withdrawal
	w := e.answerReq("u2", WithdrawSeries)
	var wg sync.WaitGroup
	var yesRes, wRes AnswerResult
	var yesErr, wErr error
	wg.Add(2)
	go func() { defer wg.Done(); yesRes, yesErr = e.cs.Answer(e.ctx, yes) }()
	go func() { defer wg.Done(); wRes, wErr = e.cs.Answer(e.ctx, w) }()
	wg.Wait()
	if wErr != nil || wRes.Outcome != OutcomeRecorded {
		t.Fatal("the withdrawal must be recorded", wRes, wErr)
	}
	st := e.stream("u2")
	var wSeq, yesSeq int
	for _, s := range st {
		switch {
		case s.Event.Type == consent.EventWithdrawn:
			wSeq = s.Event.Seq
		case s.Event.Type == consent.EventAnswered && s.Event.Scope.Kind == consent.ScopeCall:
			yesSeq = s.Event.Seq
		}
	}
	switch {
	case yesErr == nil && yesRes.Outcome == OutcomeRecorded:
		if yesSeq == 0 || wSeq < yesSeq {
			t.Fatalf("a recorded yes must come before the withdrawal: yes %d withdrawal %d", yesSeq, wSeq)
		}
	case yesErr == nil && yesRes.Reason == ReasonStateChanged:
		if yesSeq != 0 {
			t.Fatal("a refused yes was stored")
		}
	case yesErr != nil:
		if yesSeq != 0 || !errors.Is(yesErr, room4meetingus.ErrServiceUnavailable) {
			t.Fatal(yesErr)
		}
	default:
		t.Fatal(yesRes)
	}
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("recordable after a withdrawal")
	}
	if v := e.view("u2"); v.Mine != MineWithdrawn {
		t.Fatal(v.Mine)
	}
}

// Many withdrawals and refusals at once: each is stored, none lost.
func TestConcurrentRefusals(t *testing.T) {
	e := allYes(t)
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i, u := range []string{"u1", "u2", "u3"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.cs.Answer(e.ctx, AnswerRequest{UserID: u, Location: loc, Choice: []Choice{WithdrawSeries, NoSeries, NoCall}[i]})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatal(i, err)
		}
	}
	if ok, n, _, _ := e.mayRecord(); ok || n != 3 {
		t.Fatal(ok, n)
	}
}

// An invalid generation counts as nobody consenting; the next answer
// starts a new generation (nothing earlier in force) with it.
func TestInvalidStreamRefusesAndBlocks(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.invalidStream("u2")
	if v := e.view("u2"); v.Mine != MineNone || v.Recording != RecordingWaiting {
		t.Fatal(v)
	}
	if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); res.Outcome != OutcomeRecorded || res.View.Mine != MineNoSeries {
		t.Fatal(res)
	}
	if st := e.stream("u2"); len(st) != 1 || st[0].Event.Answer != consent.AnswerNo {
		t.Fatal(st)
	}
}

// The answer is stored but the fresh view cannot be read.
func TestAnswerFreshViewFails(t *testing.T) {
	e := asked(t, ScopeSeries)
	req := e.answerReq("u2", YesSeries)
	calls := 0
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		if calls++; calls > 1 {
			return c.EntryDecision{}, errors.New("down")
		}
		return c.EntryDecision{Allowed: true, DecisionID: "d", ValidUntil: q.At.Add(time.Hour), SpaceID: space, ContactID: "c-u2", Kind: c.KindMember, MaxDevices: 2}, nil
	})
	if _, err := e.cs.Answer(e.ctx, req); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	if len(e.stream("u2")) != 2 {
		t.Fatal("not stored")
	}
}

// Membership end: a system withdrawal in the caller's transaction or its own.
func TestMembershipEndWithdrawal(t *testing.T) {
	e := allYes(t)
	w := c.ConsentWithdrawal{Product: product, SpaceID: space, SeriesID: series, UserID: "u2", RequestID: "membership-end-0001"}
	other := record.NewKeyWithID("memberships", "u2")
	err := e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := e.cs.WithdrawInTx(ctx, tx, w); err != nil {
			return err
		}
		return tx.Set(ctx, record.NewRecordWithData(other, &map[string]any{"ended": true}))
	})
	if err != nil {
		t.Fatal(err)
	}
	st := e.stream("u2")
	last := st[len(st)-1].Event
	if last.Type != consent.EventWithdrawn || last.Cause.Kind != consent.CauseSystem || last.Cause.Code != consent.CodeMembershipEnded {
		t.Fatalf("%+v", last)
	}
	if err := e.cs.Withdraw(e.ctx, w); err != nil || len(e.stream("u2")) != len(st) {
		t.Fatal("the same request replays", err)
	}
	if ok, n, _, _ := e.mayRecord(); ok || n != 1 {
		t.Fatal(ok, n)
	}
	w3 := w
	w3.UserID, w3.RequestID = "u3", "membership-end-0003"
	if err := e.cs.Withdraw(e.ctx, w3); err != nil {
		t.Fatal(err)
	}
	if v := e.view("u3"); v.Mine != MineWithdrawn {
		t.Fatal(v)
	}
	// invalid withdrawals
	for _, bad := range []c.ConsentWithdrawal{
		{Product: product, SpaceID: space, SeriesID: series, UserID: "u2", RequestID: "short"},
		{Product: "Bad", SpaceID: space, SeriesID: series, UserID: "u2", RequestID: "membership-end-0001"},
		{Product: product, SpaceID: space, SeriesID: series, UserID: "", RequestID: "membership-end-0001"},
	} {
		if err := e.cs.Withdraw(e.ctx, bad); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal(bad, err)
		}
		_ = e.db.RunReadwriteTransaction(e.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := e.cs.WithdrawInTx(ctx, tx, bad); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
				t.Fatal(bad, err)
			}
			return nil
		})
	}
	// storage failing: typed, after every attempt
	e.db.setFault(func(op, key string) error {
		if op == "write" {
			return errors.New("write failed")
		}
		return nil
	})
	w1 := w
	w1.UserID, w1.RequestID = "u1", "membership-end-0002"
	if err := e.cs.Withdraw(e.ctx, w1); !errors.Is(err, consent.ErrBlockingNotPersisted) {
		t.Fatal(err)
	}
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "recordingConsents/") {
			return errors.New("read failed")
		}
		return nil
	})
	if err := e.cs.Withdraw(e.ctx, w1); !errors.Is(err, consent.ErrBlockingNotPersisted) {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	// an invalid generation: a new one starts with the withdrawal
	e.invalidStream("u9")
	w9 := w
	w9.UserID = "u9"
	if err := e.cs.Withdraw(e.ctx, w9); err != nil {
		t.Fatal(err)
	}
	if st := e.stream("u9"); len(st) != 1 || st[0].Event.Cause.Code != consent.CodeMembershipEnded {
		t.Fatal(st)
	}
	// a summary that cannot be appended to (its base is invalid): typed
	put := consentstore4meetingus.HeadRecord{Product: string(product), Series: series, UserID: "u8", Seq: 1, V: consentstore4meetingus.SummaryVersion,
		Last: &consentstore4meetingus.EventRecord{Seq: 1, UserID: "u8"}}
	e.put(consentstore4meetingus.HeadKey(streamKey(loc, series, "u8")), &put)
	w8 := w
	w8.UserID = "u8"
	if err := e.cs.Withdraw(e.ctx, w8); !errors.Is(err, consent.ErrBlockingNotPersisted) {
		t.Fatal(err)
	}
}

// A series ask outlives its call. In a room not open yet the safety set is
// empty and an empty set never records (fail closed): the line is waiting.
func TestSeriesAskBeforeTheRoomOpens(t *testing.T) {
	e := newEnv(t)
	e.put(RequestsKey(loc, series), &RequestsRecord{Product: string(product), Series: series,
		SeriesAsk: &Ask{ID: "earlier-series-ask-0001", Scope: ScopeSeries, AskedBy: "u1", AskedByContact: "c-u1", LapsesAt: tStart.Add(time.Hour)}})
	if v := e.view("u2"); v.Request == nil || v.Request.RequestID != "earlier-series-ask-0001" || v.Mine != MineAnswerNeeded || v.Recording != RecordingWaiting {
		t.Fatalf("%+v", v)
	}
	if res := e.answered("u2", YesSeries); res.View.Mine != MineYesSeries {
		t.Fatal(res.View)
	}
}
