package consent4meetingus

import (
	"slices"
)

// A decisive summary is the part of a stream Effective needs for one
// occurrence, so a reader (the recording gate, a participant's view) does
// not load a whole stream (PR 81 m5). It has two halves, each a subset of
// the stream's events with their original Seq:
//
//   - SeriesDecisive: the last series-level event (a series "yes", a series
//     "no", a series withdrawal) and, when it is a "yes", the last
//     series-level refusal or withdrawal before it (a "yes" later than the
//     instant asked about does not count, and must not uncover an older
//     one); the event with the highest disclosure version the server issued
//     (an ask, a supersede or a "yes"; the latest of equals); and every
//     supersede after the last series-level event;
//   - CallDecisive(occ): the last call-level event for occ and, when it is a
//     "yes", the last call-level refusal or withdrawal for occ before it.
//
// Decisive merges the halves into a stream Effective accepts (Seq 1..k, in
// the original order). Both halves are closed under appending: the summary
// of a summary followed by new events is the summary of the whole stream,
// so a store keeps them up to date from the previous summary alone.
//
// The summary FAILS CLOSED: Effective of Decisive(...) never consents where
// Effective of the whole stream does not. It is exact (the same Consented
// and Reason) when every stored call "yes" for occ was given for occ's
// current start and no "yes" is later than the instant asked about. The
// functions do not validate: a store records whether the whole stream is
// valid (ValidStream) and a reader treats an invalid one as not consented.

// seriesLevel: an event that sets the series-level fold.
func seriesLevel(e Event) bool {
	switch e.Type {
	case EventAnswered:
		return e.Scope.Kind == ScopeSeries || e.Scope.Kind == ScopeNone
	case EventWithdrawn:
		return e.Scope.Kind == ScopeSeries
	}
	return false
}

// versioned: an event whose disclosure version Effective counts as issued.
func versioned(e Event) bool {
	return e.Type == EventAsked || e.Type == EventSuperseded || e.Type == EventAnswered && e.Answer == AnswerYes
}

func bySeq(events []Event) []Event {
	s := slices.Clone(events)
	slices.SortStableFunc(s, func(a, b Event) int { return a.Seq - b.Seq })
	return s
}

// SeriesDecisive is the series half of the summary of events (any order).
func SeriesDecisive(events []Event) []Event {
	s := bySeq(events)
	last, before, top := -1, -1, -1
	for i, e := range s {
		if seriesLevel(e) {
			before = keepBefore(s, last, before, e)
			last = i
		}
		if versioned(e) && (top < 0 || e.Disclosure.Version >= s[top].Disclosure.Version) {
			top = i
		}
	}
	var out []Event
	for i, e := range s {
		if i == last || i == before || i == top || e.Type == EventSuperseded && i > last {
			out = append(out, e)
		}
	}
	return out
}

// keepBefore is the reduction to keep before e when e becomes the last of
// its level: the previous last when it is a reduction and e is a "yes",
// the one kept so far after a "yes", none after a reduction.
func keepBefore(s []Event, last, before int, e Event) int {
	switch {
	case reduction(e):
		return -1
	case last >= 0 && reduction(s[last]):
		return last
	}
	return before
}

// callLevel: a call-level event for occ.
func callLevel(e Event, occ OccurrenceID) bool {
	return (e.Type == EventAnswered || e.Type == EventWithdrawn) && e.Scope.Kind == ScopeCall && e.Scope.Occurrence == occ
}

func reduction(e Event) bool {
	return e.Type == EventWithdrawn || e.Type == EventAnswered && e.Answer == AnswerNo
}

// CallDecisive is the call half of the summary of events (any order) for occ.
func CallDecisive(events []Event, occ OccurrenceID) []Event {
	s := bySeq(events)
	last, before := -1, -1
	for i, e := range s {
		if !callLevel(e, occ) {
			continue
		}
		before = keepBefore(s, last, before, e)
		last = i
	}
	var out []Event
	for _, i := range []int{before, last} {
		if i >= 0 {
			out = append(out, s[i])
		}
	}
	return out
}

// Decisive merges a series half and a call half into one stream for
// Effective: deduplicated by Seq, in Seq order, renumbered 1..k.
func Decisive(series, call []Event) []Event {
	all := bySeq(append(slices.Clone(series), call...))
	all = slices.CompactFunc(all, func(a, b Event) bool { return a.Seq == b.Seq })
	for i := range all {
		all[i].Seq = i + 1
	}
	return all
}

// ValidStream reports whether events are a valid stream of user (what
// Effective checks before deciding: Seq 1..n, one user, well-formed).
func ValidStream(events []Event, user UserID) bool {
	_, err := canonical(events, user)
	return err == nil
}
