package consent4meetingus_test

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// PR 76 review r2 minors, closed with F24.

// minor 2: EffectiveFor never takes the user from the stream.
func TestEffectiveForChecksTheUser(t *testing.T) {
	evs := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2)}
	if d := c.EffectiveFor(evs, "u", occA, disc("h1"), at(3)); !d.Consented {
		t.Fatal(d)
	}
	if d := c.EffectiveFor(evs, "other", occA, disc("h1"), at(3)); d.Consented || d.Reason != c.ReasonInvalidStream {
		t.Fatal("another user's stream must not count", d)
	}
	if d := c.EffectiveFor(evs, "", occA, disc("h1"), at(3)); d.Consented || d.Reason != c.ReasonNoAnswer {
		t.Fatal("the empty user never consents", d)
	}
}

// minor 1: a current disclosure whose version went down fails closed.
func TestVersionGoingDownFailsClosed(t *testing.T) {
	d2 := discV(2, "h2")
	evs := []c.Event{ev(1, c.EventAsked, c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, "", d2, 1),
		ev(2, c.EventAnswered, c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, d2, 2)}
	if d := c.EffectiveFor(evs, "u", occA, d2, at(3)); !d.Consented {
		t.Fatal(d)
	}
	// the same hash under a lower version: stale
	if d := c.EffectiveFor(evs, "u", occA, discV(1, "h2"), at(3)); d.Consented || d.Reason != c.ReasonStaleDisclosure {
		t.Fatal(d)
	}
	// a superseded event recorded a version 3: a current version 2 is stale even for a later yes to it
	evs = append(evs, superseded(3, discV(3, "h3"), 4), ev(4, c.EventAnswered, c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, d2, 5))
	if d := c.EffectiveFor(evs, "u", occA, d2, at(6)); d.Consented || d.Reason != c.ReasonStaleDisclosure {
		t.Fatal(d)
	}
}

// One wording in several locales: a yes counts under the locale it was given to.
func TestEffectiveAnyAndMayRecordAny(t *testing.T) {
	en, de := disc("h-en"), disc("h-de")
	u := []c.Event{askSeriesEv(1, callA, "h-en", 1), yesSeries(2, "h-en", 2)}
	v := forUser("v", askSeriesEv(1, callA, "h-de", 1), yesSeries(2, "h-de", 2))
	w := forUser("w", askSeriesEv(1, callA, "h-xx", 1), yesSeries(2, "h-xx", 2))
	if d := c.EffectiveAny(v, "v", occA, []c.Disclosure{en, de}, at(3)); !d.Consented {
		t.Fatal(d)
	}
	if d := c.EffectiveAny(u, "u", occA, []c.Disclosure{en, de}, at(3)); !d.Consented {
		t.Fatal(d)
	}
	if d := c.EffectiveAny(w, "w", occA, []c.Disclosure{en, de}, at(3)); d.Consented || d.Reason != c.ReasonStaleDisclosure {
		t.Fatal(d)
	}
	if d := c.EffectiveAny(u, "u", occA, nil, at(3)); d.Consented {
		t.Fatal("no current disclosure: never consented", d)
	}
	per := map[c.UserID][]c.Event{"u": u, "v": v, "w": w}
	if ok, n := c.MayRecordAny([]c.UserID{"u", "v"}, per, occA, []c.Disclosure{en, de}, at(3)); !ok || n != 0 {
		t.Fatal(ok, n)
	}
	if ok, n := c.MayRecordAny([]c.UserID{"u", "v", "w"}, per, occA, []c.Disclosure{en, de}, at(3)); ok || n != 1 {
		t.Fatal(ok, n)
	}
	if ok, _ := c.MayRecord([]c.UserID{"u", "v"}, per, occA, en, at(3)); ok {
		t.Fatal("MayRecord is one disclosure")
	}
	if b := c.BlockingDetailAny([]c.UserID{"u", "v", "w"}, per, occA, []c.Disclosure{en, de}, at(3)); len(b) != 1 || b[0].User != "w" {
		t.Fatal(b)
	}
	if c.BlockingDetailAny(nil, per, occA, []c.Disclosure{en}, at(3)) != nil {
		t.Fatal("empty population")
	}
}

// minor 3: instants are microseconds in UTC; a nanosecond retry is a replay.
func TestNormalize(t *testing.T) {
	if !c.Normalize(time.Time{}).IsZero() {
		t.Fatal("zero stays zero")
	}
	in := time.Date(2026, 11, 13, 10, 0, 0, 123456789, time.FixedZone("x", 3600))
	if n := c.Normalize(in); n.Location() != time.UTC || n.Nanosecond() != 123456000 || !n.Equal(in.Truncate(time.Microsecond)) {
		t.Fatal(n)
	}
	cmd := ansCmd("ans", c.Scope{Kind: c.ScopeCall, Occurrence: callA}, c.AnswerNo, "h1", 2)
	cmd.At = cmd.At.Add(789)
	cmd.OccurrenceStart = cmd.OccurrenceStart.Add(999)
	evs := mustApply(t, nil, cmd)
	if evs[0].At.Nanosecond() != 0 || evs[0].OccurrenceStart != startA {
		t.Fatal(evs[0])
	}
	cmd.OccurrenceStart = cmd.OccurrenceStart.Add(-1)
	out, err := c.Apply(evs, cmd)
	if err != nil || !c.Replayed(evs, out) {
		t.Fatal("a nanosecond retry must replay", out, err)
	}
	// Effective normalises the occurrence start it is given
	y := []c.Event{askSeriesEv(1, callA, "h1", 1), yesCall(2, callA, "h1", 2)}
	if d := c.EffectiveFor(y, "u", c.Occurrence{ID: callA, Start: startA.Add(500)}, disc("h1"), at(3)); !d.Consented {
		t.Fatal(d)
	}
}
