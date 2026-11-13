package roomconsent4meetingus

import (
	"errors"
	"strings"
	"testing"
	"time"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// asked: u1..u3 in the room, u1 asked for the series.
func asked(t *testing.T, scope Scope) *env {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	if res := e.ask("u1", scope); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	return e
}

func TestYesSeries(t *testing.T) {
	e := asked(t, ScopeSeries)
	req := e.answerReq("u2", YesSeries)
	res := e.answer(req)
	if res.Outcome != OutcomeRecorded || res.View.Mine != MineYesSeries || res.View.BasedOnSeq != 2 || res.RecordedAs != "" || res.Mismatch {
		t.Fatalf("%+v", res)
	}
	st := e.stream("u2")
	if len(st) != 2 || st[0].Event.Type != consent.EventAsked || st[0].Event.Cause.By != "u1" || st[1].Event.Answer != consent.AnswerYes ||
		st[1].Annex.Choice != string(YesSeries) || st[1].Annex.WordingID != wordingV1 || st[1].Annex.Locale != "en" ||
		!strings.Contains(st[1].Annex.Facts, `"groupName":"Morning group"`) || st[1].Annex.RequestID != req.RequestID ||
		st[1].Event.Disclosure.Hash != req.Hash || st[1].Event.Disclosure.Version != 1 || st[1].Event.Disclosure.Kind != consent.KindGroup {
		t.Fatalf("%+v", st)
	}
	// the same body again replays, appending nothing
	if again := e.answer(req); again.Outcome != OutcomeReplayed || len(e.stream("u2")) != 2 {
		t.Fatal(again)
	}
	// u3 has not answered: still waiting, for everyone
	if v := e.view("u2"); v.Recording != RecordingWaiting {
		t.Fatal(v)
	}
	e.answered("u1", YesSeries)
	e.answered("u3", YesSeries)
	if v := e.view("u2"); v.Recording != RecordingOff || v.Mine != MineYesSeries {
		t.Fatal("everyone agreed: not waiting", v)
	}
}

func TestYesCall(t *testing.T) {
	e := asked(t, ScopeCall)
	res := e.answered("u2", YesCall)
	if res.View.Mine != MineYesCall {
		t.Fatal(res.View)
	}
	if st := e.stream("u2"); st[0].Event.Scope.Kind != consent.ScopeCall || !st[1].Event.OccurrenceStart.Equal(tStart) {
		t.Fatalf("%+v", st)
	}
	// yes_series to a call request is refused
	if res := e.answer(e.answerReq("u3", YesSeries)); res.Reason != ReasonScopeNotOffered {
		t.Fatal(res)
	}
	// a call yes lapses when the call is moved
	moved := baseSchedule()
	moved.StartsAt = tStart.Add(time.Hour)
	e.sched.Set(moved, nil)
	if v := e.view("u2"); v.Mine == MineYesCall {
		t.Fatal("a moved call keeps a call yes", v)
	}
	// a call yes to a series request
	s := asked(t, ScopeSeries)
	if res := s.answered("u2", YesCall); res.View.Mine != MineYesCall {
		t.Fatal(res.View)
	}
}

// A yes is refused unless all five disclosure fields are the current ones.
func TestYesStaleDisclosure(t *testing.T) {
	e := asked(t, ScopeSeries)
	for name, mod := range map[string]func(*AnswerRequest){
		"hash":      func(r *AnswerRequest) { r.Hash = strings.Repeat("0", 64) },
		"version":   func(r *AnswerRequest) { r.Version = 2 },
		"wordingId": func(r *AnswerRequest) { r.WordingID = "other" },
		"kind":      func(r *AnswerRequest) { r.Kind = "one_to_one" },
		"locale":    func(r *AnswerRequest) { r.Locale = "de" }, // de's hash differs
		"case":      func(r *AnswerRequest) { r.Locale = "EN" },
	} {
		req := e.answerReq("u2", YesSeries)
		mod(&req)
		res := e.answer(req)
		if res.Outcome != OutcomeRefused || res.Reason != ReasonStaleDisclosure || res.View.Disclosure == nil || res.View.Mine != MineAnswerNeeded {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if n := len(e.stream("u2")); n != 0 {
		t.Fatal("a refused yes stored", n)
	}
	// a yes in another supported locale with its own hash
	v := e.view("u2", "ru")
	req := AnswerRequest{UserID: "u2", Location: loc, RequestID: v.Request.RequestID, Choice: YesSeries, WordingID: v.Disclosure.WordingID,
		Locale: "ru", Version: 1, Hash: v.Disclosure.Hash, Kind: "group", BasedOnSeq: v.BasedOnSeq}
	if res := e.answer(req); res.Outcome != OutcomeRecorded || res.View.Mine != MineYesSeries || res.View.Disclosure.Locale != "ru" {
		t.Fatal(res)
	}
	if v := e.view("u2", "de"); v.Mine != MineYesSeries {
		t.Fatal("a yes counts whatever locale the room is viewed in", v)
	}
	// the wording changes: the yes is stale and the viewer must answer again
	next := baseDisclosure()
	next.Version = 2
	next.Facts["groupName"] = "Evening group"
	e.disc.Set(next, nil)
	if v := e.view("u2"); v.Mine != MineAnswerNeeded || v.Recording != RecordingWaiting {
		t.Fatal(v)
	}
	if res := e.answer(req); res.Reason != ReasonStaleDisclosure || len(e.stream("u2")) != 2 {
		t.Fatal("the same body is decided afresh once its yes is no longer in force (PR 81 m1)", res)
	}
	req.BasedOnSeq = 2
	if res := e.answer(req); res.Reason != ReasonStaleDisclosure || res.View.Disclosure.Version != 2 {
		t.Fatal("the old disclosure", res)
	}
}

func TestYesLocaleUnsupported(t *testing.T) {
	e := asked(t, ScopeSeries)
	req := e.answerReq("u2", YesSeries)
	req.Locale = "fr"
	if res := e.answer(req); res.Reason != ReasonWordingUnsupported || res.View.Reason != ReasonWordingUnsupported {
		t.Fatal(res)
	}
}

// A disclosure version going down fails closed: no yes counts, none is taken.
func TestVersionGoingDown(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	v3 := baseDisclosure()
	v3.Version = 3
	e.disc.Set(v3, nil)
	e.ask("u1", ScopeSeries)
	e.answered("u1", YesSeries)
	e.answered("u2", YesSeries)
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	e.disc.Set(baseDisclosure(), nil) // version 1 again
	if v := e.view("u1"); v.Mine != MineNone && v.Mine != MineAnswerNeeded || v.Recording != RecordingWaiting {
		t.Fatal(v)
	}
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("recordable after the version went down")
	}
	if res := e.answer(e.answerReq("u1", YesSeries)); res.Reason != ReasonConsentUnavailable {
		t.Fatal(res)
	}
}

func TestYesRefusals(t *testing.T) {
	e := asked(t, ScopeSeries)
	req := e.answerReq("u2", YesSeries)
	bad := req
	bad.RequestID = "no-such-request-1"
	if res := e.answer(bad); res.Reason != ReasonNoRequest {
		t.Fatal(res)
	}
	stale := req
	stale.BasedOnSeq = 5
	if res := e.answer(stale); res.Reason != ReasonStateChanged {
		t.Fatal(res)
	}
	// the request lapsed
	e.clk.Add(SeriesAskLifetime)
	if res := e.answer(req); res.Reason != ReasonNoRequest {
		t.Fatal(res)
	}
	e = asked(t, ScopeSeries)
	e.disc.Set(c.ConsentDisclosure{}, errors.New("down"))
	if res := e.answer(req); res.Reason != ReasonConsentUnavailable {
		t.Fatal(res)
	}
	if res := e.answer(AnswerRequest{UserID: "stranger1", Location: loc, RequestID: req.RequestID, Choice: YesSeries}); res.Reason != string(c.ReasonNotFound) {
		t.Fatal(res)
	}
	nc := req
	nc.Location = room4meetingus.Location{Product: noConsent, SpaceID: space, MeetingID: meetingID}
	if res := e.answer(nc); res.Reason != string(c.ReasonNotFound) {
		t.Fatal(res)
	}
	for _, r := range []AnswerRequest{
		{UserID: "u2", Location: loc, Choice: YesSeries},                         // a yes needs a request id
		{UserID: "u2", Location: loc, Choice: "maybe", RequestID: req.RequestID}, // unknown choice
		{UserID: "u2", Location: loc, Choice: NoSeries, Hash: strings.Repeat("h", 129)},
		{UserID: "u2", Location: loc, Choice: NoSeries, BasedOnSeq: -1},
		{UserID: "u2", Location: loc, Choice: NoSeries, Version: -1},
	} {
		if _, err := e.cs.Answer(e.ctx, r); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal(r, err)
		}
	}
	e.lim.set(room4meetingus.OpConsentAnswer, true)
	var rl *room4meetingus.RateLimitedError
	if _, err := e.cs.Answer(e.ctx, req); !errors.As(err, &rl) {
		t.Fatal("a yes is rate-limited", err)
	}
}

// A no with a mismatched or stale disclosure is accepted and flagged.
func TestNoAlwaysAccepted(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	req := e.answerReq("u2", NoCall)
	req.Hash, req.Version, req.Kind, req.WordingID = "old-hash", 9, "weird", "w0"
	res := e.answer(req)
	if res.Outcome != OutcomeRecorded || !res.Mismatch || res.View.Mine != MineSeriesExceptCall {
		t.Fatalf("%+v", res)
	}
	st := e.stream("u2")
	last := st[len(st)-1]
	if !last.Annex.Mismatch || last.Annex.Client == nil || last.Annex.Client.Hash != "old-hash" || last.Annex.Client.Version != 9 ||
		last.Event.Disclosure.Hash != "old-hash" || last.Event.Scope.Kind != consent.ScopeCall {
		t.Fatalf("%+v", last)
	}
	// with the source down (consent unavailable) a no is still recorded
	e.disc.Set(c.ConsentDisclosure{}, errors.New("down"))
	res = e.answer(AnswerRequest{UserID: "u3", Location: loc, Choice: NoSeries})
	if res.Outcome != OutcomeRecorded || !res.Mismatch || res.View.Reason != ReasonConsentUnavailable {
		t.Fatalf("%+v", res)
	}
	// a matching no is not flagged
	e.disc.Set(baseDisclosure(), nil)
	e.answered("u1", YesSeries)
	if res := e.answered("u1", NoSeries); res.Mismatch || res.View.Mine != MineNoSeries {
		t.Fatalf("%+v", res)
	}
	if ok, n, _, _ := e.mayRecord(); ok || n != 3 {
		t.Fatal(ok, n)
	}
}

func TestWithdrawals(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	if res := e.answered("u2", WithdrawCall); res.View.Mine != MineSeriesExceptCall {
		t.Fatal(res.View)
	}
	e.answered("u2", YesSeries)
	if res := e.answered("u2", WithdrawSeries); res.View.Mine != MineWithdrawn {
		t.Fatal(res.View)
	}
	// a call withdrawal without a series yes is a call no
	e.answered("u3", YesCall)
	if res := e.answered("u3", WithdrawCall); res.View.Mine != MineNoCall {
		t.Fatal(res.View)
	}
	if res := e.answered("u1", NoCall); res.View.Mine != MineNoCall {
		t.Fatal(res.View)
	}
}

// The same withdrawal body after a later yes is a new withdrawal, never a
// replay that would leave the yes in force.
func TestRepeatedWithdrawalIsNotAReplay(t *testing.T) {
	e := asked(t, ScopeSeries)
	w := AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries} // no basedOnSeq: always the same body
	e.answered("u2", YesSeries)
	if res := e.answer(w); res.Outcome != OutcomeRecorded {
		t.Fatal(res)
	}
	if res := e.answer(w); res.Outcome != OutcomeReplayed || len(e.stream("u2")) != 3 {
		t.Fatal("a retry replays", res)
	}
	e.answered("u2", YesSeries)
	if res := e.answer(w); res.Outcome != OutcomeRecorded || res.View.Mine != MineWithdrawn || len(e.stream("u2")) != 6 {
		t.Fatalf("%+v", res)
	}
}

// A refusal or withdrawal is never rate-limited, whether it reduces a
// consent in force or nothing (PR 81 M1, review R2); the identical
// reduction as the latest event is a cheap replay.
func TestBlockingNeverRateLimited(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	e.answered("u2", WithdrawCall) // this call only: the series yes stays in force for the others
	if v := e.view("u2"); v.Mine != MineSeriesExceptCall {
		t.Fatal(v.Mine)
	}
	e.lim.set(room4meetingus.OpConsentAnswer, true)
	before := e.lim.count(room4meetingus.OpConsentAnswer)
	for _, ch := range []Choice{WithdrawSeries, NoSeries, NoSeries, NoCall, WithdrawCall} {
		if res := e.answer(e.answerReq("u2", ch)); res.Outcome != OutcomeRecorded && res.Outcome != OutcomeReplayed {
			t.Fatal(ch, res)
		}
	}
	if e.lim.count(room4meetingus.OpConsentAnswer) != before {
		t.Fatal("a reduction consulted the limiter")
	}
	n := len(e.stream("u2"))
	// the identical reduction again (another body: no basedOnSeq echo) is a
	// replay that reads the summary alone and stores nothing
	_, w0 := e.writes()
	if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawCall}); res.Outcome != OutcomeReplayed || len(e.stream("u2")) != n {
		t.Fatal(res)
	}
	if _, w := e.writes(); w != w0 {
		t.Fatal("a replayed reduction wrote", strings.TrimPrefix(w, w0))
	}
}

// A refusal that cannot be stored says so (ErrBlockingNotPersisted); with
// the database refusing writes it cannot be held either.
func TestBlockingNotPersisted(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	e.db.setFault(func(op, key string) error {
		if op == "write" {
			return errors.New("write failed")
		}
		return nil
	})
	_, err := e.cs.Answer(e.ctx, e.answerReq("u2", WithdrawSeries))
	var np *NotPersistedError
	if !errors.Is(err, consent.ErrBlockingNotPersisted) || !errors.Is(err, room4meetingus.ErrServiceUnavailable) || !errors.As(err, &np) || np.Held {
		t.Fatal(err)
	}
	_, err = e.cs.Answer(e.ctx, e.answerReq("u1", YesSeries))
	if errors.Is(err, consent.ErrBlockingNotPersisted) || !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal("a yes that fails is no blocking failure", err)
	}
	e.db.setFault(nil)
	// a corrupt stream refuses even a no (and blocks recording on its own);
	// the refusal is held
	e2 := asked(t, ScopeSeries)
	e2.put(consentstore4meetingus.HeadKey(streamKey(loc, series, "u2")), &consentstore4meetingus.HeadRecord{Product: string(product), Series: series,
		UserID: "someone", Seq: 1})
	if _, err := e2.cs.Answer(e2.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); !errors.As(err, &np) || !np.Held {
		t.Fatal(err)
	}
	if ok, _, _, err := e2.mayRecord(); ok || err == nil {
		t.Fatal("a corrupt stream must fail the interlock", ok, err)
	}
}

// decideBlocking widens a call refusal without a call to a series refusal
// (the domain's rule) and reports it.
func TestRecordedAsWidening(t *testing.T) {
	st := &state{key: streamKey(loc, series, "u2"), occ: consent.Occurrence{Start: tStart}} // no known call
	req := AnswerRequest{UserID: "u2", Location: room4meetingus.Location{Product: product, SpaceID: space}, Choice: NoCall}
	w := newWriter(consentstore4meetingus.Summary{}, "u2", false)
	d, err := decideBlocking(st, w, req, tStart)
	if err != nil || d.recordedAs != NoSeries || w.out[0].Scope.Kind != consent.ScopeNone || w.annexes[0].RecordedAs != string(NoSeries) {
		t.Fatal(d, w.out, err)
	}
	req.Choice = WithdrawCall
	if d, _ := decideBlocking(st, newWriter(consentstore4meetingus.Summary{}, "u2", false), req, tStart); d.recordedAs != WithdrawSeries {
		t.Fatal(d)
	}
	// an Apply failure of a refusal or a yes is an error
	bad := &writer{user: "u2", base: []consent.Event{{Seq: 1}}}
	if _, err := decideBlocking(st, bad, req, tStart); err == nil {
		t.Fatal("a corrupt base")
	}
	if _, err := decideYes(&state{cur: &current{version: 1, byLocale: map[string]string{"en": "h"}, kind: c.SessionGroup, wordingID: "w"},
		reqs: RequestsRecord{SeriesAsk: &Ask{ID: "q", Scope: ScopeSeries, LapsesAt: tStart.Add(time.Hour)}}, key: st.key, occ: st.occ},
		bad, AnswerRequest{UserID: "u2", Location: loc, RequestID: "q", Choice: YesSeries,
			WordingID: "w", Locale: "en", Version: 1, Hash: "h", Kind: "group"}, tStart); err == nil {
		t.Fatal("a corrupt stream")
	}
}
