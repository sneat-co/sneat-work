package roomconsent4meetingus

// The round-2 adversarial review's reproductions of PR 81 (X1-X5; X6 is
// consent4meetingus's TestSummaryDifferential), kept as tests of the fixes.

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"

	consent "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consentstore4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// multiSched answers a schedule per meeting of one series.
type multiSched struct {
	mu   sync.Mutex
	by   map[string]c.Schedule
	down map[string]bool
}

func (m *multiSched) Schedule(_ context.Context, _ c.ReadTx, s c.Subject) (c.Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down[s.MeetingID] {
		return c.Schedule{}, errors.New("schedule down")
	}
	sc, ok := m.by[s.MeetingID]
	if !ok {
		return c.Schedule{}, errors.New("unknown meeting")
	}
	return sc, nil
}

func (m *multiSched) setDown(meeting string, down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.down[meeting] = down
}

var locB = room4meetingus.Location{Product: product, SpaceID: space, MeetingID: "sess2"}

// twoMeetings: meetings sess1 and sess2 of one series, both rooms open with
// u1..u3 in them, and everyone said yes_series.
func twoMeetings(t *testing.T) (*env, *multiSched) {
	ms := &multiSched{by: map[string]c.Schedule{}, down: map[string]bool{}}
	a := baseSchedule()
	b := baseSchedule()
	b.MeetingID, b.OccurrenceRevision, b.StartsAt, b.EndsAt = "sess2", "rev-b1", tStart.Add(7*24*time.Hour), tStart.Add(7*24*time.Hour+20*time.Minute)
	ms.by[a.MeetingID], ms.by[b.MeetingID] = a, b
	e := newEnv(t, func(pb *room4meetingus.ProductBinding) { pb.Schedule = ms })
	e.inRoom(gateWith("u1", "u2", "u3"))
	g := gateWith("u1", "u2", "u3")
	g.MeetingID = "sess2"
	e.put(room4meetingus.RoomKey(locB), &room4meetingus.RoomRecord{Product: string(product), SpaceID: string(space), MeetingID: "sess2", CurrentEpoch: 1})
	e.put(room4meetingus.EpochKey(locB, 1), &g)
	if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	for _, u := range []string{"u1", "u2", "u3"} {
		e.answered(u, YesSeries)
	}
	return e, ms
}

func (e *env) mayRecordAt(l room4meetingus.Location) (bool, int, error) {
	var ok bool
	var n int
	err := e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		ok, n, _, err = e.cs.MayRecordNow(ctx, tx, l, 1)
		return err
	})
	return ok, n, err
}

// reqAt is uid's answer in l as their current view of l would send it.
func (e *env) reqAt(l room4meetingus.Location, uid string, ch Choice) AnswerRequest {
	e.t.Helper()
	v, err := e.cs.Consent(e.ctx, Request{UserID: uid, Location: l})
	if err != nil {
		e.t.Fatal(err)
	}
	r := AnswerRequest{UserID: uid, Location: l, Choice: ch, BasedOnSeq: v.BasedOnSeq}
	d := v.Disclosure
	if v.Request != nil {
		r.RequestID = v.Request.RequestID
		if v.Request.Disclosure != nil {
			d = v.Request.Disclosure
		}
	}
	if d != nil {
		r.WordingID, r.Locale, r.Version, r.Hash, r.Kind = d.WordingID, d.Locale, d.Version, d.Hash, d.Kind
	}
	if v.Occurrence != nil {
		r.OccurrenceID, r.OccurrenceRevision, r.OccurrenceStart = v.Occurrence.ID, v.Occurrence.Revision, v.Occurrence.Start
	}
	return r
}

func (e *env) mineAt(l room4meetingus.Location, uid string) Mine {
	e.t.Helper()
	v, err := e.cs.Consent(e.ctx, Request{UserID: uid, Location: l})
	if err != nil {
		e.t.Fatal(err)
	}
	return v.Mine
}

// X1 (R2-M1): a held series withdrawal in meeting A stops meeting B of the
// same series too, whatever made it held, and B's view shows it.
func TestR2HeldSeriesWithdrawalOtherMeeting(t *testing.T) {
	authority := func(down bool) func(q c.EntryQuery) (c.EntryDecision, error) {
		return func(q c.EntryQuery) (c.EntryDecision, error) {
			if down && q.UserID == "u2" {
				return c.EntryDecision{}, errors.New("authority down")
			}
			return c.EntryDecision{Allowed: true, DecisionID: "dec-" + q.UserID, ValidUntil: q.At.Add(10 * time.Minute), SpaceID: space,
				ContactID: "c-" + q.UserID, Kind: c.KindMember, MaxDevices: 2}, nil
		}
	}
	for _, mode := range []string{"authority", "schedule", "store"} {
		e, ms := twoMeetings(t)
		switch mode {
		case "authority":
			e.auth.Decide(authority(true))
		case "schedule":
			ms.setDown(meetingID, true)
		case "store":
			e.db.setFault(func(op, key string) error {
				if op == "write" && strings.Contains(key, "recordingConsents/") {
					return errors.New("store write failed")
				}
				return nil
			})
		}
		_, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries})
		var np *NotPersistedError
		if !errors.As(err, &np) || !np.Held || !StopsRecording(err) {
			t.Fatalf("%s: precondition: held: %v", mode, err)
		}
		ms.setDown(meetingID, false)
		e.db.setFault(nil)
		e.auth.Decide(authority(false))
		var h HoldRecord
		e.get(HoldKey(loc, "u2"), &h)
		// the authority is read first: without it the series is unknown too
		if mode != "store" && h.Entries[0].Scope != HoldUnknown || mode == "store" && (h.Entries[0].Scope != HoldSeries || h.Entries[0].Series != series) {
			t.Fatalf("%s: %+v", mode, h.Entries)
		}
		if mode == "store" && (!h.Entries[0].At.Equal(e.clk.Now()) || h.Entries[0].BasedOnSeq != 2) {
			t.Fatalf("the stream state it was based on: %+v", h.Entries[0])
		}
		for _, l := range []room4meetingus.Location{loc, locB} {
			if ok, n, err := e.mayRecordAt(l); ok || n != 1 || err != nil {
				t.Errorf("%s: %s is recordable with u2's series withdrawal held: %v %d %v", mode, l.MeetingID, ok, n, err)
			}
			if m := e.mineAt(l, "u2"); m != MineWithdrawn {
				t.Errorf("%s: %s view: %s", mode, l.MeetingID, m)
			}
		}
	}
}

// X2 (R2-m1, round 3 m1): a held series withdrawal stored before a later
// yes leaves the yes in force. One of unknown scope (A's schedule was down)
// is resolved to its series by u2's next read in B once A's schedule is
// readable again (follow-up A3), so it too is stored by B's yes first.
func TestR2HeldWithdrawalRevokesLaterYes(t *testing.T) {
	for _, mode := range []string{"schedule", "store"} {
		e, ms := twoMeetings(t)
		if mode == "schedule" {
			ms.setDown(meetingID, true)
		} else {
			e.db.setFault(func(op, key string) error {
				if op == "write" && strings.Contains(key, "recordingConsents/") {
					return errors.New("store write failed")
				}
				return nil
			})
		}
		if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries}); err == nil {
			t.Fatal("precondition")
		}
		ms.setDown(meetingID, false)
		e.db.setFault(nil)
		if m := e.mineAt(locB, "u2"); m != MineWithdrawn {
			t.Fatal(mode, "B's view shows the held withdrawal", m)
		}
		e.clk.Add(time.Minute)
		// u2 agrees again in B (a deliberate new yes after the withdrawal)
		if res := e.answer(e.reqAt(locB, "u2", YesSeries)); res.Outcome != OutcomeRecorded {
			t.Fatal(mode, res)
		}
		if okB1, _, _ := e.mayRecordAt(locB); !okB1 {
			t.Fatal(mode, "the series hold was stored by B's answer before the yes: B is recordable")
		}
		// later, u2 refuses only call A: A stores what it holds
		e.answered("u2", NoCall)
		okB2, _, err := e.mayRecordAt(locB)
		switch {
		case err != nil:
			t.Fatal(err)
		case !okB2 || e.mineAt(locB, "u2") != MineYesSeries || e.mineAt(loc, "u2") != MineSeriesExceptCall:
			t.Fatal(mode, okB2, e.mineAt(locB, "u2"), e.mineAt(loc, "u2"))
		}
		if e.get(HoldAuditKey(loc, "u2", holdID(AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries})), &HoldAuditRecord{}) {
			t.Fatal(mode, "nothing audited")
		}
		if e.get(HoldKey(loc, "u2"), &HoldRecord{}) {
			t.Fatal(mode, "the hold is gone")
		}
	}
}

// X3 (R2-M3a): refusals are never rate limited, and ones that change
// nothing in force append nothing.
func TestR2RefusalsUnlimitedAndAmplification(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.lim.set(room4meetingus.OpConsentAnswer, true)
	e.lim.set(room4meetingus.OpConsent, true)
	before := len(e.stream("u2"))
	for i := range 200 {
		ch := []Choice{NoSeries, WithdrawSeries}[i%2]
		if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: ch, BasedOnSeq: i}); err != nil {
			t.Fatal(i, err)
		}
	}
	if n := len(e.stream("u2")) - before; n != 1 {
		t.Fatalf("200 alternating refusals appended %d events", n)
	}
	n := len(e.stream("u2"))
	for i := range 50 {
		_, _ = e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: []Choice{WithdrawSeries, WithdrawCall, NoCall}[i%3], BasedOnSeq: 5000 + i})
	}
	if got := len(e.stream("u2")) - n; got != 1 {
		t.Fatalf("50 refusals with varying bodies appended %d (one call refusal)", got)
	}
}

// X4 (R2-m2): no hold without a room that knows the person; ids that the
// space key refuses never reach a key builder.
func TestR2HoldWrittenWithoutAuthority(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) { return c.EntryDecision{}, errors.New("authority down") })
	var np *NotPersistedError
	for i := range 20 {
		other := room4meetingus.Location{Product: product, SpaceID: "victimspace", MeetingID: fmt.Sprintf("m%04d", i)}
		_, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: other, Choice: NoSeries})
		if !errors.As(err, &np) || np.Held || !StopsRecording(err) || e.get(HoldKey(other, "u2"), &HoldRecord{}) {
			t.Fatal(i, err)
		}
	}
	// a room that exists, but whose gate does not know the person
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u9", Location: loc, Choice: NoSeries}); !errors.As(err, &np) || np.Held ||
		e.get(HoldKey(loc, "u9"), &HoldRecord{}) {
		t.Fatal(err)
	}
	// one it knows
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: NoSeries}); !errors.As(err, &np) || !np.Held {
		t.Fatal(err)
	}
	for _, sp := range []coreSpace{"victim-space", "spot~", "a b", "spot~a-b"} {
		l := room4meetingus.Location{Product: product, SpaceID: sp.id(), MeetingID: meetingID}
		if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: l, Choice: NoSeries}); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal(sp, err)
		}
	}
}

// X5: a call moved and moved back is a new call: its ask has lapsed and its
// old yes does not count (the person is asked again); sub-microsecond noise
// in the start is the same call.
func TestR2CallMovedBack(t *testing.T) {
	e := asked(t, ScopeCall)
	for _, u := range []string{"u1", "u2", "u3"} {
		e.answered(u, YesCall)
	}
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal("precondition", ok, err)
	}
	ns := baseSchedule()
	ns.StartsAt = tStart.Add(999 * time.Nanosecond)
	e.sched.Set(ns, nil)
	if ok, _, _, _ := e.mayRecord(); !ok {
		t.Fatal("start +999ns is the same call")
	}
	s := baseSchedule()
	s.StartsAt, s.OccurrenceRevision = tStart.Add(time.Hour), "rev2"
	e.sched.Set(s, nil)
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("a moved call is recordable")
	}
	back := baseSchedule()
	back.OccurrenceRevision = "rev3"
	e.sched.Set(back, nil)
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("a call moved back is recordable on its old yeses")
	}
	if v := e.view("u2"); v.Request != nil || v.Mine == MineYesCall || v.Occurrence.Revision != "rev3" {
		t.Fatalf("moved back: asked again %+v", v)
	}
	// a new ask in the moved-back call, answered, counts again
	if res := e.ask("u1", ScopeCall); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	for _, u := range []string{"u1", "u2", "u3"} {
		e.answered(u, YesCall)
	}
	if ok, _, _, err := e.mayRecord(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// a yes_call echoing the old revision is state_changed
	req := e.answerReq("u2", YesCall)
	req.OccurrenceRevision = "rev1"
	if res := e.answer(req); res.Reason != ReasonStateChanged {
		t.Fatal(res)
	}
}

// MayRecordNow reads the safety set's holds in every path past the gate
// (round 2 M1): a cancelled meeting and a disclosure outage included.
func TestMayRecordReadsHoldsInEveryPath(t *testing.T) {
	for name, set := range map[string]func(e *env){
		"cancelled":  func(e *env) { s := baseSchedule(); s.Cancelled = true; e.sched.Set(s, nil) },
		"schedule":   func(e *env) { e.sched.Set(baseSchedule(), errors.New("down")) },
		"disclosure": func(e *env) { e.disc.Set(c.ConsentDisclosure{}, errors.New("down")) },
		"normal":     func(*env) {},
	} {
		e := allYes(t)
		set(e)
		var mu sync.Mutex
		holds := 0
		e.db.setFault(func(op, key string) error {
			if op == "read" && strings.Contains(key, holdsCollection) {
				mu.Lock()
				holds++
				mu.Unlock()
			}
			return nil
		})
		ok, _, _, _ := e.mayRecord()
		e.db.setFault(nil)
		if holds == 0 || ok && name != "normal" {
			t.Error(name, holds, ok)
		}
	}
}

// Ids the room's patterns accept but a space key refuses, and random ids,
// never panic and never build a key (round 2 m2).
func TestIDsNeverPanic(t *testing.T) {
	e := allYes(t)
	r := rand.New(rand.NewSource(81))
	alphabet := []rune("abcXYZ019_-~./ éü\x00")
	randID := func() string {
		n := r.Intn(40)
		b := make([]rune, n)
		for i := range b {
			b[i] = alphabet[r.Intn(len(alphabet))]
		}
		return string(b)
	}
	pick := func(good string) string {
		if r.Intn(3) == 0 {
			return good
		}
		return randID()
	}
	for range 2000 {
		l := room4meetingus.Location{Product: product, SpaceID: coreSpace(pick(string(space))).id(), MeetingID: pick(meetingID)}
		u := pick("u2")
		_, _ = e.cs.Answer(e.ctx, AnswerRequest{UserID: u, Location: l, Choice: []Choice{NoSeries, YesSeries, WithdrawCall}[r.Intn(3)],
			RequestID: pick("r-0123456789abcdef")})
		_, _ = e.cs.Consent(e.ctx, Request{UserID: u, Location: l})
		_, _ = e.cs.Ask(e.ctx, AskRequest{UserID: u, Location: l, RequestID: pick("r-0123456789abcdef"), Scope: ScopeSeries})
		_ = e.cs.Withdraw(e.ctx, c.ConsentWithdrawal{Product: product, SpaceID: l.SpaceID, SeriesID: pick(series), UserID: u,
			RequestID: pick("membership-end-0001")})
		_ = e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			_, _, _, err := e.cs.MayRecordNow(ctx, tx, l, 1)
			return err
		})
	}
}

// StopsRecording is true for every not-persisted reduction, held or not.
func TestStopsRecording(t *testing.T) {
	if !StopsRecording(&NotPersistedError{Held: false, Err: errors.New("x")}) || !StopsRecording(&NotPersistedError{Held: true}) ||
		!StopsRecording(fmt.Errorf("w: %w", consent.ErrBlockingNotPersisted)) || StopsRecording(errors.New("other")) || StopsRecording(nil) {
		t.Fatal("StopsRecording")
	}
}

type coreSpace string

func (s coreSpace) id() coretypes.SpaceID { return coretypes.SpaceID(s) }

// A hold with entries of several scopes: an answer stores the ones of its
// series and meeting and keeps the rest; an entry of a call of unknown
// series counts as a series withdrawal in every view; an entry already in
// force adds nothing.
func TestHoldScopesAcrossMeetings(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	now := e.clk.Now()
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		{Scope: HoldSeries, Series: "series9", MeetingID: "elsewhere", CommandID: "h:other-series", Choice: WithdrawSeries, At: now, BasedOnSeq: -1},
		{Scope: HoldCall, Series: series, MeetingID: meetingID, CommandID: "h:call", Choice: NoCall, At: now, BasedOnSeq: -1},
		{Scope: HoldUnknown, MeetingID: "sess7", CommandID: "h:unknown-call", Choice: NoCall, At: now, BasedOnSeq: -1},
	}})
	// no_call, not series_except_call: the unknown call counts as a series
	// withdrawal, so the series yes is not in force in the view
	if m := e.mineAt(loc, "u2"); m != MineNoCall {
		t.Fatal("an unknown call counts as a series withdrawal in the view", m)
	}
	if ok, n, _, err := e.mayRecord(); ok || n != 1 || err != nil {
		t.Fatal(ok, n, err)
	}
	if v := e.view("u2"); !v.MineHeld {
		t.Fatal("the unresolved entry of sess7 is surfaced")
	}
	n := len(e.stream("u2"))
	if res := e.answer(e.answerReq("u2", NoCall)); res.Outcome != OutcomeReplayed || res.View.MineHeld {
		t.Fatal("the held call refusal is stored first: the answer is in force", res)
	}
	// sess7's schedule names another meeting: the entry stays unknown, is
	// stored here as a series withdrawal and kept for every other series
	var h HoldRecord
	if st := e.stream("u2"); len(st) != n+2 || st[n].Event.CommandID != "h:call" || st[n+1].Event.CommandID != "h:unknown-call" ||
		st[n+1].Event.Type != consent.EventWithdrawn || st[n+1].Event.Scope.Kind != consent.ScopeSeries {
		t.Fatalf("%+v", st[n:])
	}
	if !e.get(HoldKey(loc, "u2"), &h) || len(h.Entries) != 2 || h.Entries[0].CommandID != "h:other-series" || h.Entries[1].CommandID != "h:unknown-call" ||
		len(h.Entries[1].AppliedIn) != 1 || h.Entries[1].AppliedIn[0] != series {
		t.Fatalf("%+v", h.Entries)
	}
	if !h.blocks("series9", "m9") || h.blocks(series, "m9") {
		t.Fatal("it blocks every other series, not the one it was stored in")
	}
	// an entry already in force adds nothing
	if res := e.answer(e.answerReq("u2", WithdrawSeries)); res.Outcome != OutcomeReplayed {
		t.Fatal(res)
	}
	n = len(e.stream("u2"))
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		{Scope: HoldSeries, Series: series, MeetingID: meetingID, CommandID: "h:again", Choice: NoSeries, At: e.clk.Now(), BasedOnSeq: -1}}})
	if res := e.answer(e.answerReq("u2", NoSeries)); res.Outcome != OutcomeReplayed || len(e.stream("u2")) != n || e.get(HoldKey(loc, "u2"), &h) {
		t.Fatal(res, len(e.stream("u2")), n)
	}
}

// Failures around holds fail closed: a held entry the domain refuses, a
// hold that cannot be rewritten, a gate that cannot be read for a hold,
// and others' holds that cannot be read for a view.
func TestHoldFailures(t *testing.T) {
	e := allYes(t)
	e.inRoom(gateWith("u1", "u2", "u3"))
	e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		{Scope: HoldSeries, Series: series, MeetingID: meetingID, CommandID: "bad id with spaces", Choice: NoSeries, At: e.clk.Now(), BasedOnSeq: -1}}})
	var np *NotPersistedError
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawCall}); !errors.As(err, &np) || !np.Held {
		t.Fatal("a held entry the domain refuses fails the answer (and holds it)", err)
	}
	if ok, _, _, _ := e.mayRecord(); ok {
		t.Fatal("blocked")
	}
	e2 := allYes(t)
	e2.inRoom(gateWith("u1", "u2", "u3"))
	e2.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{
		{Scope: HoldCall, Series: series, MeetingID: meetingID, CommandID: "h:call", Choice: NoCall, At: e2.clk.Now(), BasedOnSeq: -1},
		{Scope: HoldUnknown, MeetingID: "sess7", CommandID: "h:unknown", Choice: NoSeries, At: e2.clk.Now(), BasedOnSeq: -1}}})
	e2.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, holdsCollection) || op == "read" && strings.Contains(key, "/epochs/") && strings.Contains(key, "sess1") {
			return errors.New("down")
		}
		return nil
	})
	if _, err := e2.cs.Answer(e2.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawCall}); !errors.As(err, &np) || np.Held {
		t.Fatal(err)
	}
	e2.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, holdsCollection) {
			return errors.New("down")
		}
		return nil
	})
	if _, err := e2.cs.Answer(e2.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawCall}); !errors.As(err, &np) || np.Held {
		t.Fatal("the hold cannot be rewritten: nothing is stored", err)
	}
	e2.db.setFault(nil)
	// others' holds unreadable: the view (with an open request) fails
	u1 := HoldKey(loc, "u1").String()
	e2.db.setFault(func(op, key string) error {
		if op == "read" && key == u1 {
			return errors.New("down")
		}
		return nil
	})
	if _, err := e2.cs.Consent(e2.ctx, Request{UserID: "u2", Location: loc}); err == nil {
		t.Fatal("a view whose safety set's holds cannot be read")
	}
	e2.db.setFault(nil)
}

// The writer's bookkeeping: an id appended in the transaction is seen, and
// a command whose id the base has is a replay that adds nothing.
func TestWriterSeenAndReplay(t *testing.T) {
	w := newWriter(consentstore4meetingus.Summary{}, "u2", false)
	cmd := reductionCommand("n:1", NoSeries, "u2", consent.Occurrence{ID: meetingID, Start: tStart}, tStart, consent.Disclosure{})
	if _, replayed, err := w.apply(cmd, consentstore4meetingus.Annex{}); err != nil || replayed {
		t.Fatal(err)
	}
	if seq, ok := w.seen("n:1"); !ok || seq != 1 {
		t.Fatal(seq, ok)
	}
	if e, replayed, err := w.apply(cmd, consentstore4meetingus.Annex{}); err != nil || !replayed || e.CommandID != "n:1" || len(w.out) != 1 {
		t.Fatal(e, replayed, err)
	}
}

// A yes retried after its commit replays even when its id was suffixed
// (the generation is past the recent-id window).
func TestYesRetryPastRecentWindow(t *testing.T) {
	e := asked(t, ScopeSeries)
	e.fillStream("u2", consentstore4meetingus.RecentIDs+3)
	yes := e.answerReq("u2", YesSeries)
	if res := e.answer(yes); res.Outcome != OutcomeRecorded {
		t.Fatal(res)
	}
	n := len(e.stream("u2"))
	if st := e.stream("u2"); !strings.Contains(st[n-1].Event.CommandID, ":") {
		t.Fatal("suffixed", st[n-1].Event.CommandID)
	}
	if res := e.answer(yes); res.Outcome != OutcomeReplayed || len(e.stream("u2")) != n {
		t.Fatal(res)
	}
}

// Round 3 m1: whether a yes came after a held entry is decided by the
// stream's order, never by clocks. The reviewer's case: the yes is made on
// an instance 60 s ahead, the withdrawal 10 s later on one 50 s behind (so
// its clock says it is older), held on a store outage after reading the
// yes; the client gives up, and an answer in B stores it: it revokes the
// yes.
func TestR3HeldWithdrawalOrderedBySequence(t *testing.T) {
	e, _ := twoMeetings(t)
	e.answered("u2", WithdrawSeries)
	e.clk.Add(60 * time.Second) // the yes's instance runs ahead
	e.answered("u2", YesSeries)
	yesSeq := len(e.stream("u2"))
	e.clk.Add(10*time.Second - 110*time.Second) // 10 s later, on an instance 50 s behind
	e.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, "recordingConsents/") {
			return errors.New("store write failed")
		}
		return nil
	})
	if _, err := e.cs.Answer(e.ctx, AnswerRequest{UserID: "u2", Location: loc, Choice: WithdrawSeries}); !StopsRecording(err) {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	var h HoldRecord
	if !e.get(HoldKey(loc, "u2"), &h) || h.Entries[0].BasedOnSeq != yesSeq || h.Entries[0].Scope != HoldSeries ||
		!h.Entries[0].At.Before(e.stream("u2")[yesSeq-1].Event.ClaimedAt) {
		t.Fatalf("precondition: a series entry based on the yes, its clock earlier: %+v", h.Entries)
	}
	e.clk.Add(2 * time.Minute)
	e.answer(e.reqAt(locB, "u2", NoCall))
	for _, l := range []room4meetingus.Location{loc, locB} {
		if ok, _, err := e.mayRecordAt(l); ok || err != nil {
			t.Fatal(l.MeetingID, "the withdrawal made after the yes revokes it", ok, err)
		}
	}
	if e.get(HoldAuditKey(loc, "u2", h.Entries[0].CommandID), &HoldAuditRecord{}) || e.get(HoldKey(loc, "u2"), &h) {
		t.Fatal("applied, not audited; the hold is gone")
	}
}

// An entry based on a stream state before a yes, made before the yes by the
// server clock, is audited, not applied; one based on the yes, on an unknown
// state, or one the clock says came after the yes is applied (round 4 m1:
// both must say the yes is later).
func TestR3LaterYesBySequence(t *testing.T) {
	for name, tc := range map[string]struct {
		gen, seq int
		at       time.Duration // the entry's At, from the yes
		audited  bool
	}{
		"before the yes":              {0, 0, -time.Minute, true},
		"the yes already read":        {0, 2, -time.Minute, false},
		"unknown":                     {0, -1, -time.Minute, false},
		"an earlier generation":       {-1, 5, -time.Minute, true},
		"a later generation (bad)":    {1, 0, -time.Minute, false},
		"the clock says after":        {0, 0, time.Minute, false},
		"the clock says at the same":  {0, 0, 0, false},
		"earlier generation, clock >": {-1, 5, time.Second, false},
	} {
		e, _ := twoMeetings(t) // u2: ask and yes_series, Seq 1 and 2
		e.put(HoldKey(loc, "u2"), &HoldRecord{Product: string(product), UserID: "u2", Entries: []HoldEntry{{Scope: HoldSeries, Series: series,
			MeetingID: meetingID, CommandID: "h:held", Choice: WithdrawSeries, At: e.clk.Now().Add(tc.at), BasedOnGen: tc.gen, BasedOnSeq: tc.seq}}})
		e.answer(e.reqAt(locB, "u2", NoCall))
		ok, _, _ := e.mayRecordAt(loc)
		var a HoldAuditRecord
		if audited := e.get(HoldAuditKey(loc, "u2", "h:held"), &a); audited != tc.audited || ok != tc.audited || audited && a.LaterYesSeq != 2 {
			t.Error(name, audited, ok, a)
		}
	}
}
