package roomconsent4meetingus

// Tests of the PR 81 minors and the hold, hash and log changes.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// m2: MayRecordNow checks the room's current epoch, and a cancelled
// meeting is never recorded.
func TestMayRecordNowEpochAndCancel(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	at := func(epoch int) (bool, error) {
		var ok bool
		err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			var err error
			ok, _, _, err = e.cs.MayRecordNow(ctx, tx, loc, epoch)
			return err
		})
		return ok, err
	}
	if ok, err := at(1); !ok || err != nil {
		t.Fatal(ok, err)
	}
	g := gateWith("u1", "u2", "u3")
	e.put(room4meetingus.EpochKey(loc, 2), &g)
	if ok, err := at(2); ok || !errors.Is(err, ErrEpochNotCurrent) {
		t.Fatal("an epoch that is not the current one", ok, err)
	}
	e.put(room4meetingus.RoomKey(loc), &room4meetingus.RoomRecord{Product: string(product), SpaceID: string(space), MeetingID: meetingID, CurrentEpoch: 3})
	if ok, err := at(3); ok || err == nil || errors.Is(err, ErrEpochNotCurrent) {
		t.Fatal("the current epoch without a gate", ok, err)
	}
	e.inRoom(gateWith("u1", "u2", "u3"))
	s := baseSchedule()
	s.Cancelled = true
	e.sched.Set(s, nil)
	if ok, err := at(1); ok || err != nil {
		t.Fatal("a cancelled meeting", ok, err)
	}
	// no room at all
	e2 := newEnv(t)
	if ok, err := func() (bool, error) { e = e2; return at(1) }(); ok || !errors.Is(err, ErrEpochNotCurrent) {
		t.Fatal(ok, err)
	}
}

// m3: a reduction that cannot be stored is logged by command digest, never
// with the person; the invalid-disclosure log is rate-limited per room.
func TestLogsNameNoPerson(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.answered("u2", YesSeries)
	e.sched.Set(baseSchedule(), errors.New("down"))
	logs.mu.Lock()
	from := len(logs.entries)
	logs.mu.Unlock()
	_, _ = e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries})
	logs.mu.Lock()
	got := strings.Join(logs.entries[from:], "\n")
	logs.mu.Unlock()
	if !strings.Contains(got, "could not be stored") || strings.Contains(got, "u2") || strings.Contains(got, string(NoSeries)) {
		t.Fatal(got)
	}
	// a store error names the stream key, the user included: redacted
	e.sched.Set(baseSchedule(), nil)
	e.put(consentstore4meetingus.HeadKey(streamKey(loc, series, "u3")), &consentstore4meetingus.HeadRecord{Product: string(product), Series: series,
		UserID: "u3", Seq: 1})
	logs.mu.Lock()
	from = len(logs.entries)
	logs.mu.Unlock()
	_, _ = e.cs.Answer(e.ctx, AnswerRequest{UserID: "u3", Location: loc, Choice: NoSeries})
	logs.mu.Lock()
	got = strings.Join(logs.entries[from:], "\n")
	logs.mu.Unlock()
	if !strings.Contains(got, "corrupt stream") || !strings.Contains(got, "<user>") || strings.Contains(got, "u3") {
		t.Fatal(got)
	}
	// an invalid disclosure: logged once per LogInterval per room
	e2 := newEnv(t)
	e2.inRoom(gateWith("u1"))
	bad := baseDisclosure()
	bad.Version = 0
	e2.disc.Set(bad, nil)
	count := func() int {
		logs.mu.Lock()
		defer logs.mu.Unlock()
		n := 0
		for _, l := range logs.entries {
			if strings.Contains(l, "no valid disclosure") {
				n++
			}
		}
		return n
	}
	n0 := count()
	for range 5 {
		e2.view("u1")
	}
	if count() != n0+1 {
		t.Fatal("logged", count()-n0)
	}
	e2.clk.Add(LogInterval)
	e2.view("u1")
	if count() != n0+2 {
		t.Fatal("after the interval", count()-n0)
	}
	logs.mu.Lock()
	last := logs.entries[len(logs.entries)-1]
	logs.mu.Unlock()
	if !strings.Contains(last, "(4 held back)") {
		t.Fatal(last)
	}
}

func TestLogLimiterBound(t *testing.T) {
	l := newLogLimiter()
	for i := range maxLogRooms {
		l.allow(room4meetingus.Location{Product: product, SpaceID: space, MeetingID: fmt.Sprintf("m%d", i)}, tStart)
	}
	other := room4meetingus.Location{Product: product, SpaceID: space, MeetingID: "other"}
	if ok, _ := l.allow(other, tStart.Add(LogInterval)); !ok || len(l.rooms) != 1 {
		t.Fatal("old rooms are evicted at the bound", len(l.rooms))
	}
	if ok, _ := l.allow(other, tStart.Add(LogInterval+time.Second)); ok {
		t.Fatal("within the interval")
	}
}

// m4: one member holds at most MaxCallAsksPerAsker open call requests.
func TestAskPerAskerLimit(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	r := RequestsRecord{Product: string(product), Series: series}
	for i := range MaxCallAsksPerAsker {
		r.CallAsks = append(r.CallAsks, Ask{ID: fmt.Sprintf("q%d", i), Scope: ScopeCall, MeetingID: fmt.Sprintf("m%d", i), AskedBy: "u1",
			ClientRequestID: fmt.Sprintf("client-request-%04d", i), LapsesAt: tStart.Add(time.Hour)})
	}
	e.put(RequestsKey(loc, series), &r)
	if res := e.ask("u1", ScopeCall); res.Outcome != OutcomeRefused || res.Reason != ReasonRequestLimit {
		t.Fatal(res)
	}
	if res := e.ask("u2", ScopeCall); res.Outcome != OutcomeRequested {
		t.Fatal("another member can still ask", res)
	}
	if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRequested {
		t.Fatal("the series ask is one per series", res)
	}
}

// m6: a request id names one request: the same id for another scope is
// request_conflict, not a second request.
func TestAskRequestIDBoundToScope(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	req := AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries}
	if res, err := e.cs.Ask(e.ctx, req); err != nil || res.Outcome != OutcomeRequested {
		t.Fatal(res, err)
	}
	req.Scope = ScopeCall
	e.clk.Add(RequestCooldown)
	if res, err := e.cs.Ask(e.ctx, req); err != nil || res.Outcome != OutcomeRefused || res.Reason != ReasonRequestConflict {
		t.Fatal(res, err)
	}
	if r := e.requests(); len(r.CallAsks) != 0 {
		t.Fatal(r)
	}
	// another person's id is theirs
	if res, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u2", Location: loc, RequestID: "ask-request-000001", Scope: ScopeCall}); err != nil ||
		res.Outcome != OutcomeRequested {
		t.Fatal(res, err)
	}
}

// A call request's prompt hash covers the call; the series one does not.
func TestCallPromptHash(t *testing.T) {
	e := asked(t, ScopeCall)
	v := e.view("u2")
	if v.Request == nil || v.Request.Disclosure.Hash == v.Disclosure.Hash {
		t.Fatal("a call prompt has its own hash", v.Request)
	}
	canon, _, err := CanonicalOf(CanonicalInput{WordingID: wordingV1, Locale: "en", Version: 1, Kind: c.SessionGroup, Facts: facts(),
		Occurrence: &Occurrence{ID: meetingID, Revision: "rev1", Start: tStart}})
	if err != nil || Hash(canon) != v.Request.Disclosure.Hash || !strings.Contains(canon, `"occurrence":{"id":"sess1","revision":"rev1","start":"2027-01-15T09:00:00.000000Z"}`) {
		t.Fatal(canon, err)
	}
	// the series hash given to a call request is stale
	req := e.answerReq("u2", YesCall)
	req.Hash = v.Disclosure.Hash
	if res := e.answer(req); res.Reason != ReasonStaleDisclosure {
		t.Fatal(res)
	}
	// a lapsed request: either current hash is "no request", not stale
	req = e.answerReq("u2", YesCall)
	req.RequestID = "no-such-request-01"
	if res := e.answer(req); res.Reason != ReasonNoRequest {
		t.Fatal(res)
	}
}

// Product-owner item 1: a text digest per locale is hashed with it.
func TestTextDigests(t *testing.T) {
	dg := strings.Repeat("ab", 32)
	d := baseDisclosure()
	d.TextDigests = map[string]string{"en": dg, "de": dg, "RU": dg}
	cur, err := validate(d, c.SessionGroup, testOcc)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := validate(baseDisclosure(), c.SessionGroup, testOcc)
	if cur.byLocale["en"] == plain.byLocale["en"] || cur.call["en"] == plain.call["en"] {
		t.Fatal("a text digest changes the hash")
	}
	for name, digests := range map[string]map[string]string{
		"a locale without one": {"en": dg, "de": dg},
		"an unknown locale":    {"en": dg, "de": dg, "ru": dg, "fr": dg},
		"not hex":              {"en": "xyz", "de": dg, "ru": dg},
		"upper case":           {"en": strings.ToUpper(dg), "de": dg, "ru": dg},
	} {
		d.TextDigests = digests
		if _, err := validate(d, c.SessionGroup, testOcc); !errors.Is(err, ErrInvalidDisclosure) {
			t.Fatal(name, err)
		}
	}
	for name, o := range map[string]*Occurrence{"bad id": {ID: "a/b", Revision: "r", Start: tStart}, "no start": {ID: meetingID, Revision: "r"},
		"no revision": {ID: meetingID, Start: tStart}, "long revision": {ID: meetingID, Revision: strings.Repeat("r", 129), Start: tStart}} {
		if _, _, err := CanonicalOf(CanonicalInput{WordingID: wordingV1, Locale: "en", Version: 1, Kind: c.SessionGroup, Occurrence: o}); !errors.Is(err, ErrInvalidDisclosure) {
			t.Fatal(name, err)
		}
	}
	if _, _, err := CanonicalOf(CanonicalInput{WordingID: wordingV1, Locale: "en", Version: 1, Kind: c.SessionGroup, Facts: map[string]any{"oneToOne": true},
		Occurrence: &testOcc}); !errors.Is(err, ErrInvalidDisclosure) {
		t.Fatal(err)
	}
}

// A hold's edge cases: corrupt holds block and fail closed; the newest
// entry wins within its key; a hold that cannot be read fails the read.
func TestHoldEdges(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "someone-else"})
	if _, err := e.cs.Consent(e.ctx, Request{UserID: "u2", Location: loc}); err == nil {
		t.Fatal("a hold of someone else")
	}
	if ok, blocking, _, err := e.mayRecord(); ok || blocking != 1 || err != nil {
		t.Fatal("a corrupt hold blocks", ok, blocking, err)
	}
	// the holder writes over a corrupt hold: refused, not held
	e.sched.Set(baseSchedule(), errors.New("down"))
	var np *NotPersistedError
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); !errors.As(err, &np) || np.Held {
		t.Fatal(err)
	}
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2"})
	for i, ch := range []Choice{NoSeries, WithdrawSeries, NoCall, NoSeries} {
		if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: ch, BasedOnSeq: i}); !errors.As(err, &np) || !np.Held {
			t.Fatal(err)
		}
	}
	var h HoldRecord
	if e.get(HoldKey(loc, "u2"), &h); len(h.Entries) != 2 || h.Entries[0].Choice != NoCall || h.Entries[1].Choice != NoSeries ||
		h.Entries[1].Scope != HoldUnknown || h.Entries[1].BasedOnSeq != -1 {
		t.Fatalf("the newest wins within a key (the schedule is down: unknown scope): %+v", h.Entries)
	}
	if !strings.Contains(np.Error(), "held: true") {
		t.Fatal(np.Error())
	}
	// the database refuses the hold's read
	e.db.setFault(func(op, key string) error {
		if strings.Contains(key, holdsCollection) {
			return errors.New("hold down")
		}
		return nil
	})
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries, BasedOnSeq: 99}); !errors.As(err, &np) || np.Held {
		t.Fatal(err)
	}
	e.sched.Set(baseSchedule(), nil)
	if ok, _, _, err := e.mayRecord(); ok || err == nil {
		t.Fatal(ok, err)
	}
	e.db.setFault(nil)
	// stored by the next answer, then the hold is gone (the withdrawal of
	// the call is then in force already: replayed)
	n := len(e.stream("u2"))
	if res := e.answer(e.answerReq("u2", WithdrawCall)); res.Outcome != OutcomeReplayed {
		t.Fatal(res)
	}
	if st := e.stream("u2"); len(st) != n+2 || !st[n].Annex.Held || st[n].Event.Scope.Kind != consent.ScopeCall || e.get(HoldKey(loc, "u2"), &h) {
		t.Fatal(st[n:])
	}
}

// with: one entry per key, the newest wins; series entries and entries of
// unknown scope are never evicted; call entries past MaxCallHoldEntries
// evict the oldest call entry (round 2 m3).
func TestHoldWith(t *testing.T) {
	h := HoldRecord{Product: string(product), UserID: "u2"}
	h = h.with(HoldEntry{Scope: HoldSeries, Series: "s1", CommandID: "a", Choice: WithdrawSeries})
	h = h.with(HoldEntry{Scope: HoldUnknown, MeetingID: "m0", CommandID: "u", Choice: NoSeries})
	h = h.with(HoldEntry{Scope: HoldUnknown, MeetingID: "m0", CommandID: "v", Choice: NoCall})
	for i := range MaxCallHoldEntries + 3 {
		h = h.with(HoldEntry{Scope: HoldCall, Series: "s1", MeetingID: fmt.Sprintf("m%d", i), CommandID: fmt.Sprint(i), Choice: NoCall})
	}
	h = h.with(HoldEntry{Scope: HoldCall, Series: "s1", MeetingID: "m5", CommandID: "newer", Choice: WithdrawCall})
	calls, kept := 0, map[string]bool{}
	for _, e := range h.Entries {
		kept[e.CommandID] = true
		if e.Scope == HoldCall {
			calls++
		}
	}
	if calls != MaxCallHoldEntries || !kept["a"] || !kept["u"] || !kept["v"] || kept["0"] || kept["5"] || !kept["newer"] || !kept["18"] {
		t.Fatal(calls, kept)
	}
	h = h.with(HoldEntry{Scope: HoldSeries, Series: "s1", CommandID: "b", Choice: NoSeries})
	if kept := h.Entries[len(h.Entries)-1]; kept.CommandID != "b" || len(h.Entries) != MaxCallHoldEntries+3 {
		t.Fatal(h.Entries)
	}
	// relevance: a series entry blocks its series, a call entry its call,
	// an entry of unknown scope everything
	for name, tc := range map[string]struct {
		e      HoldEntry
		blocks bool
	}{
		"series":       {HoldEntry{Scope: HoldSeries, Series: "s1"}, true},
		"other series": {HoldEntry{Scope: HoldSeries, Series: "s2"}, false},
		"call":         {HoldEntry{Scope: HoldCall, Series: "s1", MeetingID: "m1"}, true},
		"other call":   {HoldEntry{Scope: HoldCall, Series: "s1", MeetingID: "m2"}, false},
		"unknown":      {HoldEntry{Scope: HoldUnknown, MeetingID: "elsewhere"}, true},
	} {
		if r := (&HoldRecord{Entries: []HoldEntry{tc.e}}).blocks("s1", "m1"); r != tc.blocks {
			t.Error(name, r)
		}
	}
}

// A held reduction on an invalid generation: the next answer starts a new
// generation with it (nothing earlier in force), and an invalid summary
// fails closed in the view.
func TestHoldOnInvalidStream(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.invalidStream("u2")
	if v := e.view("u2"); v.Mine != MineNone {
		t.Fatal(v.Mine)
	}
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2",
		Entries: []HoldEntry{{Scope: HoldCall, Series: series, MeetingID: meetingID, CommandID: "h:x", Choice: NoCall, At: e.clk.Now()}}})
	if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries}); res.Outcome != OutcomeRecorded {
		t.Fatal(res)
	}
	if st := e.stream("u2"); len(st) != 2 || st[0].Event.CommandID != "h:x" || st[1].Event.Type != consent.EventWithdrawn {
		t.Fatal(st)
	}
	if v := e.view("u2"); v.Mine != MineNoCall {
		t.Fatal(v.Mine)
	}
	st := &state{key: streamKey(loc, series, "u2"), series: series, occ: consent.Occurrence{ID: meetingID, Start: tStart},
		own:  consentstore4meetingus.Summary{Seq: 1, Series: []consent.Event{{Seq: 3}}},
		hold: HoldRecord{Entries: []HoldEntry{{Scope: HoldCall, MeetingID: meetingID, CommandID: "h:x", Choice: NoCall, At: tStart}}}}
	if _, _, ok := own(st, tStart); ok {
		t.Fatal("an invalid summary")
	}
}

// The writer's no-op rule and its unique command ids.
func TestWriterInForceAndUnique(t *testing.T) {
	ev := func(seq int, typ consent.EventType, answer consent.Answer, kind consent.ScopeKind, occ consent.OccurrenceID) consent.Event {
		return consent.Event{Seq: seq, CommandID: fmt.Sprintf("c%d", seq), Type: typ, Answer: answer, Scope: consent.Scope{Kind: kind, Occurrence: occ}}
	}
	no := ev(3, consent.EventAnswered, consent.AnswerNo, consent.ScopeNone, "")
	callYes := ev(4, consent.EventAnswered, consent.AnswerYes, consent.ScopeCall, "m1")
	w := &writer{known: []consent.Event{no}}
	if !w.inForce(true, "m1") || w.inForce(false, "m1") {
		t.Fatal("a series no is in force; no call event")
	}
	w = &writer{known: []consent.Event{no, callYes}, lastYes: &callYes}
	if w.inForce(true, "m1") {
		t.Fatal("a later call yes: a series reduction changes it")
	}
	callNo := ev(5, consent.EventWithdrawn, "", consent.ScopeCall, "m1")
	w = &writer{known: []consent.Event{no, callYes, callNo}, lastYes: &callYes}
	if !w.inForce(false, "m1") || w.inForce(false, "m2") {
		t.Fatal("a call withdrawal is in force for its call only")
	}
	// ids: a known id, or a generation past the recent window, is suffixed
	w = &writer{sum: consentstore4meetingus.Summary{Gen: 2}, first: 5, known: []consent.Event{no}}
	if w.unique("x") != "x" || w.unique("c3") != "c3:2.5" {
		t.Fatal(w.unique("x"), w.unique("c3"))
	}
	w.first = consentstore4meetingus.RecentIDs
	if got := w.unique("x"); got != fmt.Sprintf("x:2.%d", consentstore4meetingus.RecentIDs) {
		t.Fatal(got)
	}
	if f := (&writer{fresh: true, sum: consentstore4meetingus.Summary{Gen: 2}}); f.gen() != 3 || f.full() {
		t.Fatal("a fresh writer appends to the next generation and is never full")
	}
}

// A yes on a generation two events would take past its bound starts a new
// one, with the held reductions first (round 2 M3c).
func TestYesNearTheCap(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.fillStream("u2", consentstore4meetingus.MaxEvents-2)
	if res := e.answer(e.answerReq("u2", YesSeries)); res.Outcome != OutcomeRecorded || res.View.Mine != MineYesSeries ||
		len(e.stream("u2")) != consentstore4meetingus.MaxEvents {
		t.Fatal("two events fit, and the yes counts", res)
	}
	e2 := asked(t, ScopeSeries)
	e2.fillStream("u2", consentstore4meetingus.MaxEvents-2)
	e2.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2",
		Entries: []HoldEntry{{Scope: HoldSeries, Series: series, MeetingID: meetingID, CommandID: "h:x", Choice: NoSeries, At: e2.clk.Now()}}})
	if res := e2.answer(e2.answerReq("u2", YesSeries)); res.Outcome != OutcomeRecorded || res.View.Mine != MineYesSeries {
		t.Fatal("with the hold they do not: a new generation", res)
	}
	if st := e2.stream("u2"); len(st) != 3 || st[0].Event.CommandID != "h:x" {
		t.Fatal(st)
	}
}

// A reduction on a full generation with a hold already in force: the hold
// is stored in a new generation and deleted, the reduction adds nothing.
func TestFullStreamDropsHold(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.fillStream("u2", consentstore4meetingus.MaxEvents)
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2",
		Entries: []HoldEntry{{Scope: HoldSeries, Series: series, MeetingID: meetingID, CommandID: "h:x", Choice: WithdrawSeries, At: e.clk.Now()}}})
	if res := e.answer(AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); res.Outcome != OutcomeReplayed {
		t.Fatal(res)
	}
	if e.get(HoldKey(loc, "u2"), &HoldRecord{}) || len(e.stream("u2")) != 1 {
		t.Fatal("the hold is stored in the new generation")
	}
	_ = facade.RunReadwriteTransaction
}

// The same refusal body again, when it is not the latest event, replays
// (it is in force: nothing to add).
func TestReductionReplayByID(t *testing.T) {
	e := asked(t, ScopeSeries)
	no := e.answerReq("u2", NoSeries)
	e.answer(no)
	e.answered("u2", WithdrawCall)
	n := len(e.stream("u2"))
	if res := e.answer(no); res.Outcome != OutcomeReplayed || len(e.stream("u2")) != n {
		t.Fatal(res)
	}
}

// An answer never reads an event document (round 2 M3b): with every event
// read refused, yeses, refusals and withdrawals all work.
func TestAnswerReadsNoEvents(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "/events/") {
			return errors.New("events down")
		}
		return nil
	})
	for _, ch := range []Choice{YesSeries, NoCall, WithdrawSeries, NoSeries} {
		if res := e.answer(e.answerReq("u2", ch)); res.Outcome == OutcomeRefused {
			t.Fatal(ch, res)
		}
	}
	if st := e.stream("u2"); len(st) != 4 {
		t.Fatal(len(st))
	}
	if err := e.cs.Withdraw(e.ctx, c.ConsentWithdrawal{Product: product, SpaceID: space, SeriesID: series, UserID: "u3",
		RequestID: "membership-end-0002"}); err != nil {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	if ok, _, _, err := e.mayRecord(); ok || err != nil {
		t.Fatal(ok, err)
	}
}

// A call the hash cannot name (the room's schedule check refuses one
// without a start before this): the disclosure is invalid.
func TestValidateBadOccurrence(t *testing.T) {
	if _, err := validate(baseDisclosure(), c.SessionGroup, Occurrence{ID: meetingID, Revision: "rev1"}); !errors.Is(err, ErrInvalidDisclosure) {
		t.Fatal(err)
	}
}
