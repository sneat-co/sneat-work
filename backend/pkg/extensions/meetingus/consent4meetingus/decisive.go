package consent4meetingus

import (
	"slices"
)

// A decisive summary is the part of a stream Effective needs for one
// occurrence, so a reader (the recording gate, a participant's view) does
// not load a whole stream (PR 81 m5). It has two halves, each a subset of
// the stream's events with their original Seq:
//
//   - SeriesDecisive: the last series-level event (S), the event with the
//     highest disclosure version the server issued (an ask, a supersede or
//     a "yes"; the latest of equals) and the last supersede;
//   - CallDecisive(occ): the last call-level event for occ (C).
//
// Decisive merges the halves into a stream Effective accepts (Seq 1..k, in
// the original order). Effective decides from exactly these (S, C, the
// highest version, whether a supersede follows the deciding event), so
// Effective of Decisive(...) EQUALS Effective of the whole stream (the same
// Consented and Reason) for every occurrence start, current disclosure and
// instant (PR 81 round 2, M2; the differential property test). Both halves
// are closed under appending: the summary of a summary followed by new
// events is the summary of the whole stream, so a store keeps them from the
// previous summary alone. The functions do not validate: a store records
// whether the whole stream is valid (ValidStream, ValidEvent) and a reader
// treats an invalid one as not consented.

// seriesLevel: an event that sets S.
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
	last, top, sup := -1, -1, -1
	for i, e := range s {
		if seriesLevel(e) {
			last = i
		}
		if versioned(e) && (top < 0 || e.Disclosure.Version >= s[top].Disclosure.Version) {
			top = i
		}
		if e.Type == EventSuperseded {
			sup = i
		}
	}
	var out []Event
	for i, e := range s {
		if i == last || i == top || i == sup {
			out = append(out, e)
		}
	}
	return out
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
	for i := len(s) - 1; i >= 0; i-- {
		if callLevel(s[i], occ) {
			return []Event{s[i]}
		}
	}
	return nil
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

// ValidEvent reports whether one event is well-formed for user (a store
// keeps a stream's validity from its events one append at a time).
func ValidEvent(e Event, user UserID) bool { return validEvent(e, user) }

// SeriesLevel reports whether e sets the series-level decision (S).
func SeriesLevel(e Event) bool { return seriesLevel(e) }

// CallLevel reports whether e sets the call-level decision (C) of occ.
func CallLevel(e Event, occ OccurrenceID) bool { return callLevel(e, occ) }

// Reduction reports whether e is a refusal or a withdrawal.
func Reduction(e Event) bool { return reduction(e) }
