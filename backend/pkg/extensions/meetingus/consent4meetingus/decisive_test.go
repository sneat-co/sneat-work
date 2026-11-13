package consent4meetingus_test

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// exactFor: every stored call "yes" for occ was given for its current start
// (the case where the summary is exact, not only fail-closed).
func exactFor(evs []c.Event, occ c.Occurrence) bool {
	for _, e := range evs {
		if e.Type == c.EventAnswered && e.Answer == c.AnswerYes && e.Scope.Kind == c.ScopeCall && e.Scope.Occurrence == occ.ID &&
			!e.OccurrenceStart.Equal(occ.Start) {
			return false
		}
	}
	return true
}

func lastAt(evs []c.Event) time.Time {
	t := base
	for _, e := range evs {
		if e.At.After(t) {
			t = e.At
		}
	}
	return t
}

// The summary never consents where the whole stream does not, and is exact
// in the documented case (PR 81 m5).
func TestDecisiveSummaryAgainstWholeStream(t *testing.T) {
	r := rand.New(rand.NewSource(81))
	exact, consented := 0, 0
	for i := 0; i < 20000; i++ {
		w := newWorld(r)
		evs := w.genStream("u")
		if !c.ValidStream(evs, "u") {
			t.Fatal("the generator builds valid streams")
		}
		series := c.SeriesDecisive(evs)
		for _, o := range w.occs {
			occ := c.Occurrence{ID: o, Start: w.starts[o]}
			sum := c.Decisive(series, c.CallDecisive(evs, o))
			if !c.ValidStream(sum, "u") {
				t.Fatalf("a summary of a valid stream is valid: %+v", sum)
			}
			for _, now := range []time.Time{lastAt(evs), at(r.Intn(30) - 5)} {
				for _, cur := range []c.Disclosure{w.cur, discV(1, "hA"), discV(w.cur.Version, "hB")} {
					full := c.EffectiveFor(evs, "u", occ, cur, now)
					part := c.EffectiveFor(sum, "u", occ, cur, now)
					if part.Consented && !full.Consented {
						t.Fatalf("the summary consents where the stream does not:\nstream %+v\nsummary %+v\nocc %+v cur %+v at %v", evs, sum, occ, cur, now)
					}
					if !now.Before(lastAt(evs)) && exactFor(evs, occ) {
						exact++
						if part.Consented != full.Consented || part.Reason != full.Reason {
							t.Fatalf("not exact: %+v vs %+v\nstream %+v\nsummary %+v\nocc %+v cur %+v", part, full, evs, sum, occ, cur)
						}
						if full.Consented {
							consented++
						}
					}
				}
			}
		}
	}
	if exact < 10000 || consented < 1000 {
		t.Fatal("too few exact or consenting cases", exact, consented)
	}
}

// Both halves are closed under appending: a store keeps them from the
// previous summary and the new events alone.
func TestDecisiveSummaryIsIncremental(t *testing.T) {
	r := rand.New(rand.NewSource(76))
	for i := 0; i < 5000; i++ {
		w := newWorld(r)
		evs := w.genStream("u")
		cut := r.Intn(len(evs) + 1)
		head, tail := evs[:cut], evs[cut:]
		if got, want := c.SeriesDecisive(append(c.SeriesDecisive(head), tail...)), c.SeriesDecisive(evs); !slices.Equal(got, want) {
			t.Fatalf("series: %+v vs %+v", got, want)
		}
		for _, o := range w.occs {
			if got, want := c.CallDecisive(append(c.CallDecisive(head, o), tail...), o), c.CallDecisive(evs, o); !slices.Equal(got, want) {
				t.Fatalf("call %s: %+v vs %+v", o, got, want)
			}
		}
	}
}

func TestDecisiveShapes(t *testing.T) {
	// a call "yes" after a call "no" keeps the "no" (a rescheduled call's
	// stale "yes" must not uncover a series "yes")
	evs := forUser("u", askSeriesEv(1, callA, "h", 0), yesSeries(2, "h", 1), noCall(3, callA, "h", 2), yesCall(4, callA, "h", 3), wdCall(5, callB, 4))
	call := c.CallDecisive(evs, callA)
	if len(call) != 2 || call[0].Seq != 3 || call[1].Seq != 4 {
		t.Fatalf("%+v", call)
	}
	if got := c.CallDecisive(evs, callB); len(got) != 1 || got[0].Seq != 5 {
		t.Fatalf("%+v", got)
	}
	series := c.SeriesDecisive(evs)
	if len(series) != 2 || series[0].Seq != 2 || series[1].Seq != 4 {
		t.Fatalf("the series yes and the highest version (the latest of equals: the call yes): %+v", series)
	}
	sum := c.Decisive(series, call)
	if len(sum) != 3 || sum[2].Seq != 3 || !c.ValidStream(sum, "u") {
		t.Fatalf("%+v", sum)
	}
	// a series yes after a series no keeps the no
	evs = forUser("u", noSeries(1, "h", 0), yesSeries(2, "h", 1), yesSeries(3, "h", 2))
	if got := c.SeriesDecisive(evs); len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 3 {
		t.Fatalf("%+v", got)
	}
	// a supersede after the last series event is kept, one before it is not
	evs = forUser("u", superseded(1, discV(2, "h2"), 0), yesSeries(2, "h2", 1), superseded(3, discV(3, "h3"), 2))
	if got := c.SeriesDecisive(evs); len(got) != 2 || got[0].Seq != 2 || got[1].Seq != 3 {
		t.Fatalf("%+v", got)
	}
	if c.ValidStream(forUser("u", yesSeries(2, "h", 0)), "u") || len(c.SeriesDecisive(nil)) != 0 || len(c.CallDecisive(nil, callA)) != 0 {
		t.Fatal("a gapped stream is invalid; nothing summarises to nothing")
	}
}
