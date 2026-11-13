package consent4meetingus_test

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

// The summary decides exactly as the whole stream does (PR 81 round 2 M2).
func TestDecisiveSummaryAgainstWholeStream(t *testing.T) {
	r := rand.New(rand.NewSource(81))
	consented := 0
	for i := 0; i < 20000; i++ {
		w := newWorld(r)
		evs := w.genStream("u")
		if !c.ValidStream(evs, "u") {
			t.Fatal("the generator builds valid streams")
		}
		series := c.SeriesDecisive(evs)
		for _, o := range w.occs {
			sum := c.Decisive(series, c.CallDecisive(evs, o))
			if !c.ValidStream(sum, "u") {
				t.Fatalf("a summary of a valid stream is valid: %+v", sum)
			}
			for _, start := range []time.Time{w.starts[o], startA, startB} {
				occ := c.Occurrence{ID: o, Start: start}
				for _, now := range []time.Time{at(30), at(r.Intn(30) - 5)} {
					for _, cur := range []c.Disclosure{w.cur, discV(1, "hA"), discV(w.cur.Version, "hB")} {
						full := c.EffectiveFor(evs, "u", occ, cur, now)
						part := c.EffectiveFor(sum, "u", occ, cur, now)
						if part.Consented != full.Consented || part.Reason != full.Reason {
							t.Fatalf("not exact: %+v vs %+v\nstream %+v\nsummary %+v\nocc %+v cur %+v at %v", part, full, evs, sum, occ, cur, now)
						}
						if full.Consented {
							consented++
						}
					}
				}
			}
		}
	}
	if consented < 1000 {
		t.Fatal("too few consenting cases", consented)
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
	// the last call-level event alone
	evs := forUser("u", askSeriesEv(1, callA, "h", 0), yesSeries(2, "h", 1), noCall(3, callA, "h", 2), yesCall(4, callA, "h", 3), wdCall(5, callB, 4))
	if call := c.CallDecisive(evs, callA); len(call) != 1 || call[0].Seq != 4 {
		t.Fatalf("%+v", call)
	}
	if got := c.CallDecisive(evs, callB); len(got) != 1 || got[0].Seq != 5 {
		t.Fatalf("%+v", got)
	}
	series := c.SeriesDecisive(evs)
	if len(series) != 2 || series[0].Seq != 2 || series[1].Seq != 4 {
		t.Fatalf("the series yes and the highest version (the latest of equals: the call yes): %+v", series)
	}
	if sum := c.Decisive(series, c.CallDecisive(evs, callA)); len(sum) != 2 || !c.ValidStream(sum, "u") {
		t.Fatalf("%+v", sum)
	}
	// the last supersede is kept, earlier ones are not
	evs = forUser("u", superseded(1, discV(2, "h2"), 0), yesSeries(2, "h2", 1), superseded(3, discV(2, "h2"), 2), superseded(4, discV(1, "h1"), 3))
	if got := c.SeriesDecisive(evs); len(got) != 3 || got[0].Seq != 2 || got[1].Seq != 3 || got[2].Seq != 4 {
		t.Fatalf("%+v", got)
	}
	if c.ValidStream(forUser("u", yesSeries(2, "h", 0)), "u") || len(c.SeriesDecisive(nil)) != 0 || len(c.CallDecisive(nil, callA)) != 0 {
		t.Fatal("a gapped stream is invalid; nothing summarises to nothing")
	}
	if !c.SeriesLevel(evs[1]) || c.CallLevel(evs[1], callA) || c.Reduction(evs[1]) || !c.ValidEvent(evs[1], "u") || c.ValidEvent(evs[1], "x") {
		t.Fatal("exported predicates")
	}
}
