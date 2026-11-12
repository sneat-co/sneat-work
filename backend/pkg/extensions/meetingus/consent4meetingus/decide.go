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
// (ordered by Seq) as of instant at; events after at are ignored.
//
// A series answer or withdrawal applies to every occurrence, a call answer or
// withdrawal only to the call it names. A refusal or withdrawal for this very
// call ALWAYS overrides series consent for it, whatever the order: a later
// series "yes" never revives it; only a later explicit "yes" for the same
// call does. Otherwise the most recent applicable event wins. A "yes" only
// counts under the current disclosure (same hash and kind) and only if no
// superseded event has invalidated it.
func Effective(events []Event, occurrence OccurrenceID, current Disclosure, at time.Time) Decision {
	cur := fold{reason: ReasonNoAnswer}
	var blocked *fold // call-level refusal/withdrawal for this occurrence
	for _, e := range events {
		if e.At.After(at) {
			continue
		}
		switch e.Type {
		case EventAnswered:
			cur, blocked = answered(cur, blocked, e, occurrence)
		case EventWithdrawn:
			f := fold{reason: ReasonWithdrawn, seq: e.Seq}
			if e.Scope.Kind == ScopeSeries {
				cur = f
			} else if e.Scope.Occurrence == occurrence {
				cur, blocked = f, &f
			}
		case EventSuperseded:
			if cur.consented() && (cur.hash != e.Disclosure.Hash || cur.kind != e.Disclosure.Kind) {
				cur.stale = true
			}
		}
	}
	if blocked != nil {
		return Decision{Reason: blocked.reason, Seq: blocked.seq}
	}
	if cur.consented() && (cur.stale || current.Hash == "" || cur.hash != current.Hash || cur.kind != current.Kind) {
		return Decision{Reason: ReasonStaleDisclosure, Seq: cur.seq}
	}
	return Decision{Consented: cur.consented(), Reason: cur.reason, Seq: cur.seq}
}

func answered(cur fold, blocked *fold, e Event, occurrence OccurrenceID) (fold, *fold) {
	yes := e.Answer == AnswerYes
	switch e.Scope.Kind {
	case ScopeSeries:
		if yes {
			return fold{reason: ReasonConsentedSeries, hash: e.Disclosure.Hash, kind: e.Disclosure.Kind, seq: e.Seq}, blocked
		}
		return fold{reason: ReasonRefusedSeries, seq: e.Seq}, blocked
	case ScopeNone:
		return fold{reason: ReasonRefusedSeries, seq: e.Seq}, blocked
	case ScopeCall:
		if e.Scope.Occurrence != occurrence {
			return cur, blocked
		}
		if yes {
			return fold{reason: ReasonConsentedCall, hash: e.Disclosure.Hash, kind: e.Disclosure.Kind, seq: e.Seq}, nil
		}
		f := fold{reason: ReasonRefusedCall, seq: e.Seq}
		return f, &f
	}
	return cur, blocked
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
