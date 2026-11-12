package consent4meetingus_test

import (
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

var base = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

func at(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }

func disc(h string) c.Disclosure { return c.Disclosure{Version: 1, Hash: h, Kind: c.KindGroup} }

const (
	callA c.OccurrenceID = "2026-11-13T19:00"
	callB c.OccurrenceID = "2026-11-20T19:00"
)

func userCause(u c.UserID) c.Cause { return c.Cause{Kind: c.CauseUser, By: u} }

// ev builds an event for user "u".
func ev(seq int, t c.EventType, s c.Scope, a c.Answer, d c.Disclosure, min int) c.Event {
	return c.Event{Seq: seq, CommandID: "cmd" + string(rune('a'+seq)), Type: t, User: "u", Scope: s, Answer: a, Disclosure: d, At: at(min), Cause: userCause("u")}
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
func superseded(seq int, h string, min int) c.Event {
	e := ev(seq, c.EventSuperseded, c.Scope{}, "", disc(h), min)
	e.Cause = c.Cause{Kind: c.CauseDisclosureChange}
	return e
}
