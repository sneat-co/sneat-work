package consent4meetingus

import (
	"slices"
	"time"
)

type fold struct {
	reason Reason
	hash   string
	kind   Kind
	seq    int
	stale  bool
}

func (f fold) consented() bool {
	return f.reason == ReasonConsentedSeries || f.reason == ReasonConsentedCall
}

// Effective derives one user's consent for one occurrence from their events
// (ordered by Seq) as of instant at; events after at are ignored. The most
// recent event applicable to the occurrence wins: a series answer or
// withdrawal applies to every occurrence, a call answer or withdrawal only
// to the call it names. A "yes" only counts under the current disclosure
// (same hash and kind) and only if no superseded event has invalidated it.
func Effective(events []Event, occurrence OccurrenceID, current Disclosure, at time.Time) Decision {
	cur := fold{reason: ReasonNoAnswer}
	for _, e := range events {
		if e.At.After(at) {
			continue
		}
		switch e.Type {
		case EventAnswered:
			cur = answered(cur, e, occurrence)
		case EventWithdrawn:
			if e.Scope.Kind == ScopeSeries || e.Scope.Occurrence == occurrence {
				cur = fold{reason: ReasonWithdrawn, seq: e.Seq}
			}
		case EventSuperseded:
			if cur.consented() && (cur.hash != e.Disclosure.Hash || cur.kind != e.Disclosure.Kind) {
				cur.stale = true
			}
		}
	}
	if cur.consented() && (cur.stale || current.Hash == "" || cur.hash != current.Hash || cur.kind != current.Kind) {
		return Decision{Reason: ReasonStaleDisclosure, Seq: cur.seq}
	}
	return Decision{Consented: cur.consented(), Reason: cur.reason, Seq: cur.seq}
}

func answered(cur fold, e Event, occurrence OccurrenceID) fold {
	yes := e.Answer == AnswerYes
	switch e.Scope.Kind {
	case ScopeSeries:
		if yes {
			return fold{reason: ReasonConsentedSeries, hash: e.Disclosure.Hash, kind: e.Disclosure.Kind, seq: e.Seq}
		}
		return fold{reason: ReasonRefusedSeries, seq: e.Seq}
	case ScopeNone:
		return fold{reason: ReasonRefusedSeries, seq: e.Seq}
	case ScopeCall:
		if e.Scope.Occurrence != occurrence {
			return cur
		}
		if yes {
			return fold{reason: ReasonConsentedCall, hash: e.Disclosure.Hash, kind: e.Disclosure.Kind, seq: e.Seq}
		}
		return fold{reason: ReasonRefusedCall, seq: e.Seq}
	}
	return cur
}

// MayRecord reports whether recording is allowed: every user of population
// (the room's safety set, supplied by the caller) must have effective
// consent for the occurrence. Duplicates in population are counted once.
// An empty population is never allowed (ok=false, no blocking entries).
// Blocking is sorted by user and meant for the server only; never show it
// to other participants.
func MayRecord(population []UserID, perUser map[UserID][]Event, occurrence OccurrenceID, current Disclosure, at time.Time) (ok bool, blocking []Blocking) {
	if len(population) == 0 {
		return false, nil
	}
	users := slices.Clone(population)
	slices.Sort(users)
	users = slices.Compact(users)
	for _, u := range users {
		d := Decision{Reason: ReasonNoAnswer}
		if u != "" {
			d = Effective(perUser[u], occurrence, current, at)
		}
		if !d.Consented {
			blocking = append(blocking, Blocking{User: u, Reason: d.Reason})
		}
	}
	return len(blocking) == 0, blocking
}
