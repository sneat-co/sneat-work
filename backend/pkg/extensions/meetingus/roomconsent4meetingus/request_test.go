package roomconsent4meetingus

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func (e *env) requests() RequestsRecord {
	e.t.Helper()
	var r RequestsRecord
	e.get(RequestsKey(loc, series), &r)
	return r
}

func TestAskSeriesAndReplay(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	req := AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries}
	res, err := e.cs.Ask(e.ctx, req)
	if err != nil || res.Outcome != OutcomeRequested || res.View.Request == nil || res.View.Request.Scope != ScopeSeries ||
		res.View.Request.AskedBy != "c-u1" || res.View.Request.OccurrenceID != meetingID || res.View.Request.OccurrenceStart != "2027-01-15T09:00:00.000000Z" ||
		res.View.Request.Disclosure == nil || res.View.Recording != RecordingWaiting {
		t.Fatalf("%+v %v", res, err)
	}
	r := e.requests()
	if r.SeriesAsk == nil || r.SeriesAsk.AskedBy != "u1" || !r.SeriesAsk.LapsesAt.Equal(e.clk.Now().Add(SeriesAskLifetime)) || r.Series != series {
		t.Fatalf("%+v", r)
	}
	before, _ := e.writes()
	again, err := e.cs.Ask(e.ctx, req)
	if err != nil || again.Outcome != OutcomeRequested || again.View.Request.RequestID != res.View.Request.RequestID {
		t.Fatal(again, err)
	}
	if n := e.requests(); n.SeriesAsk.ID != r.SeriesAsk.ID {
		t.Fatal("a replay replaced the ask")
	}
	_ = before
	// u2 sees it
	if v := e.view("u2"); v.Request == nil || v.Mine != MineAnswerNeeded || v.Recording != RecordingWaiting {
		t.Fatalf("%+v", v)
	}
}

// Another user's open ask is not replaceable; the asker's own is, after the cooldown.
func TestAskReplacement(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	first := e.ask("u1", ScopeSeries)
	if res := e.ask("u2", ScopeSeries); res.Outcome != OutcomeRefused || res.Reason != ReasonRequestOpen || res.View.Request.RequestID != first.View.Request.RequestID {
		t.Fatal(res)
	}
	var rl *room4meetingus.RateLimitedError
	_, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-other1", Scope: ScopeSeries})
	if !errors.As(err, &rl) || rl.RetryAfter != RequestCooldown {
		t.Fatal(err)
	}
	e.clk.Add(RequestCooldown)
	if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRequested || res.View.Request.RequestID == first.View.Request.RequestID {
		t.Fatal(res)
	}
	// once the ask lapsed, anyone may ask
	e.clk.Add(SeriesAskLifetime)
	if res := e.ask("u2", ScopeSeries); res.Outcome != OutcomeRequested || res.View.Request.AskedBy != "c-u2" {
		t.Fatal(res)
	}
}

func TestAskCall(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1", "u2"))
	res := e.ask("u1", ScopeCall)
	if res.Outcome != OutcomeRequested || res.View.Request.Scope != ScopeCall {
		t.Fatal(res)
	}
	r := e.requests()
	if a := r.callAsk(meetingID); a == nil || !a.LapsesAt.Equal(tStart.Add(30*time.Minute)) {
		t.Fatalf("%+v", a)
	}
	// the series ask is shown in preference to the call ask
	e.ask("u2", ScopeSeries)
	if v := e.view("u1"); v.Request.Scope != ScopeSeries {
		t.Fatal(v.Request)
	}
	// the call ask lapses at the room's close
	e.clk.t = tStart.Add(30 * time.Minute)
	if res := e.ask("u1", ScopeCall); res.Outcome != OutcomeRefused || res.Reason != ReasonNotAllowed {
		t.Fatal("the call is over", res)
	}
}

func TestAskCallBound(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1"))
	r := RequestsRecord{Product: string(product), Series: series}
	for i := range MaxCallAsks {
		r.CallAsks = append(r.CallAsks, Ask{ID: fmt.Sprintf("q%d", i), Scope: ScopeCall, MeetingID: fmt.Sprintf("m%d", i), AskedBy: "u9",
			LapsesAt: tStart.Add(time.Hour)})
	}
	r.CallAsks = append(r.CallAsks, Ask{ID: "old", Scope: ScopeCall, MeetingID: "old", LapsesAt: tStart.Add(-time.Hour)})
	e.put(RequestsKey(loc, series), &r)
	if res := e.ask("u1", ScopeCall); res.Reason != string(c.ReasonRoomBusy) {
		t.Fatal(res)
	}
	r.CallAsks = r.CallAsks[1:]
	e.put(RequestsKey(loc, series), &r)
	if res := e.ask("u1", ScopeCall); res.Outcome != OutcomeRequested {
		t.Fatal(res)
	}
	if got := e.requests(); len(got.CallAsks) != MaxCallAsks || got.callAsk("old") != nil {
		t.Fatalf("lapsed asks are dropped: %d", len(got.CallAsks))
	}
	// a lapsed series ask is dropped on the next write
	r = e.requests()
	r.SeriesAsk = &Ask{ID: "s-old", Scope: ScopeSeries, LapsesAt: tStart.Add(-time.Hour)}
	e.put(RequestsKey(loc, series), &r)
	e.clk.Add(RequestCooldown)
	e.ask("u1", ScopeCall)
	if e.requests().SeriesAsk != nil {
		t.Fatal("lapsed series ask kept")
	}
}

func TestAskRefusals(t *testing.T) {
	e := newEnv(t)
	if res := e.ask("u1", ScopeSeries); res.Outcome != OutcomeRefused || res.Reason != ReasonNotAllowed {
		t.Fatal("not connected", res)
	}
	e.inRoom(gateWith("u1"))
	if res := e.ask("stranger1", ScopeSeries); res.Reason != string(c.ReasonNotFound) || mustJSON(t, res.View) != `{"reason":"not_found"}` {
		t.Fatal(res)
	}
	res, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u1", Location: room4meetingus.Location{Product: noConsent, SpaceID: space, MeetingID: meetingID},
		RequestID: "ask-request-000009", Scope: ScopeSeries})
	if err != nil || res.Reason != string(c.ReasonNotFound) {
		t.Fatal(res, err)
	}
	cancelled := baseSchedule()
	cancelled.Cancelled = true
	e.sched.Set(cancelled, nil)
	if res := e.ask("u1", ScopeSeries); res.Reason != ReasonNotAllowed {
		t.Fatal(res)
	}
	e.sched.Set(baseSchedule(), nil)
	e.disc.Set(c.ConsentDisclosure{}, errors.New("down"))
	if res := e.ask("u1", ScopeSeries); res.Reason != ReasonConsentUnavailable || res.View.Reason != ReasonConsentUnavailable {
		t.Fatal(res)
	}
	for _, req := range []AskRequest{
		{UserID: "u1", Location: loc, RequestID: "short", Scope: ScopeSeries},
		{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: "all"},
		{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries, Locale: strings.Repeat("a", 36)},
		{UserID: "", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries},
	} {
		if _, err := e.cs.Ask(e.ctx, req); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal(req, err)
		}
	}
	e.lim.set(room4meetingus.OpConsentRequest, true)
	var rl *room4meetingus.RateLimitedError
	if _, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries}); !errors.As(err, &rl) {
		t.Fatal(err)
	}
}

func TestAskStorageFailures(t *testing.T) {
	e := newEnv(t)
	e.inRoom(gateWith("u1"))
	e.db.setFault(func(op, key string) error {
		if op == "write" {
			return errors.New("write failed")
		}
		return nil
	})
	if _, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	e.auth.Set(c.EntryDecision{}, errors.New("down"))
	if _, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	// the write commits but the fresh view cannot be read
	e = newEnv(t)
	e.inRoom(gateWith("u1"))
	calls := 0
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		if calls++; calls > 1 {
			return c.EntryDecision{}, errors.New("down")
		}
		return c.EntryDecision{Allowed: true, DecisionID: "d", ValidUntil: q.At.Add(time.Hour), SpaceID: space, ContactID: "c-u1", Kind: c.KindMember, MaxDevices: 2}, nil
	})
	if _, err := e.cs.Ask(e.ctx, AskRequest{UserID: "u1", Location: loc, RequestID: "ask-request-000001", Scope: ScopeSeries}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	if e.requests().SeriesAsk == nil {
		t.Fatal("not written")
	}
}
