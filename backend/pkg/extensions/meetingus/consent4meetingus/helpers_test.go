package consent4meetingus_test

import (
	"fmt"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

var base = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

func at(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }

// Opaque occurrence ids (never dates) with their current scheduled starts.
const (
	callA c.OccurrenceID = "occ-A"
	callB c.OccurrenceID = "occ-B"
)

var (
	startA = time.Date(2026, 11, 13, 19, 0, 0, 0, time.UTC)
	startB = time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC)
	occA   = c.Occurrence{ID: callA, Start: startA}
	occB   = c.Occurrence{ID: callB, Start: startB}
)

func startOf(o c.OccurrenceID) time.Time {
	if o == callB {
		return startB
	}
	return startA
}

func disc(h string) c.Disclosure { return discV(1, h) }

func discV(v int, h string) c.Disclosure {
	return c.Disclosure{Version: v, Hash: h, Kind: c.KindGroup}
}

func userCause(u c.UserID) c.Cause { return c.Cause{Kind: c.CauseUser, By: u} }

// ev builds a well-formed event for user "u" with the cause its type needs.
func ev(seq int, t c.EventType, s c.Scope, a c.Answer, d c.Disclosure, min int) c.Event {
	e := c.Event{
		Seq: seq, CommandID: fmt.Sprintf("cmd-%d", seq), Purpose: c.PurposeRecording, Type: t, User: "u",
		Scope: s, Answer: a, Disclosure: d, At: at(min), ClaimedAt: at(min), Cause: userCause("u"),
	}
	switch t {
	case c.EventAsked:
		e.Cause = c.Cause{Kind: c.CauseSystem}
		e.OccurrenceStart = startOf(s.Occurrence)
	case c.EventSuperseded:
		e.Cause = c.Cause{Kind: c.CauseDisclosureChange}
	}
	if s.Kind == c.ScopeCall && t == c.EventAnswered {
		e.OccurrenceStart = startOf(s.Occurrence)
	}
	return e
}

func askSeriesEv(seq int, o c.OccurrenceID, h string, min int) c.Event {
	return ev(seq, c.EventAsked, c.Scope{Kind: c.ScopeSeries, Occurrence: o}, "", disc(h), min)
}
func yesSeries(seq int, h string, min int) c.Event {
	return ev(seq, c.EventAnswered, c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, disc(h), min)
}
func yesCall(seq int, o c.OccurrenceID, h string, min int) c.Event {
	return ev(seq, c.EventAnswered, c.Scope{Kind: c.ScopeCall, Occurrence: o}, c.AnswerYes, disc(h), min)
}
func noCall(seq int, o c.OccurrenceID, h string, min int) c.Event {
	return ev(seq, c.EventAnswered, c.Scope{Kind: c.ScopeCall, Occurrence: o}, c.AnswerNo, disc(h), min)
}
func noSeries(seq int, h string, min int) c.Event {
	return ev(seq, c.EventAnswered, c.Scope{Kind: c.ScopeNone}, c.AnswerNo, disc(h), min)
}
func wdSeries(seq, min int) c.Event {
	return ev(seq, c.EventWithdrawn, c.Scope{Kind: c.ScopeSeries}, "", c.Disclosure{}, min)
}
func wdCall(seq int, o c.OccurrenceID, min int) c.Event {
	return ev(seq, c.EventWithdrawn, c.Scope{Kind: c.ScopeCall, Occurrence: o}, "", c.Disclosure{}, min)
}
func superseded(seq int, d c.Disclosure, min int) c.Event {
	return ev(seq, c.EventSuperseded, c.Scope{}, "", d, min)
}

// Commands.
func askCmd(id string, kind c.ScopeKind, o c.OccurrenceID, h string, min int) c.Command {
	return c.Command{ID: id, Type: c.CmdAsk, User: "u", Scope: c.Scope{Kind: kind, Occurrence: o}, Disclosure: disc(h),
		OccurrenceStart: startOf(o), At: at(min), Cause: c.Cause{Kind: c.CauseSystem}}
}

func ansCmd(id string, s c.Scope, a c.Answer, h string, min int) c.Command {
	cmd := c.Command{ID: id, Type: c.CmdAnswer, User: "u", Scope: s, Answer: a, Disclosure: disc(h), At: at(min), Cause: userCause("u")}
	if s.Kind == c.ScopeCall {
		cmd.OccurrenceStart = startOf(s.Occurrence)
	}
	return cmd
}

func wdCmd(id string, s c.Scope, min int) c.Command {
	return c.Command{ID: id, Type: c.CmdWithdraw, User: "u", Scope: s, At: at(min), Cause: userCause("u")}
}

// mustApply applies and appends, failing the test on error.
func mustApply(t interface {
	Helper()
	Fatalf(string, ...any)
}, evs []c.Event, cmd c.Command) []c.Event {
	t.Helper()
	out, err := c.Apply(evs, cmd)
	if err != nil || len(out) != 1 || out[0].Seq != len(evs)+1 {
		t.Fatalf("apply %s: %v %v", cmd.ID, out, err)
	}
	return append(append([]c.Event(nil), evs...), out...)
}

// forUser re-labels events as belonging to user u.
func forUser(u c.UserID, evs ...c.Event) []c.Event {
	out := make([]c.Event, len(evs))
	for i, e := range evs {
		e.User = u
		if e.Cause.Kind == c.CauseUser {
			e.Cause.By = u
		}
		out[i] = e
	}
	return out
}
