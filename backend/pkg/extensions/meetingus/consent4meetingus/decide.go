package consent4meetingus

import (
	"slices"
	"time"
)

// Effective derives one user's consent for one occurrence from their events.
//
// The gate FAILS CLOSED. The input is validated here, not trusted: events are
// sorted by Seq, Seq must run 1..n, every event must belong to the stream's
// user (the user of Seq 1), be of the recording purpose, a known type and
// well-formed; otherwise the answer is not consented with reason
// invalid_stream. An empty occurrence id or a zero start is not consented
// (invalid_request).
//
// at limits only which "yes" events count (a yes recorded after at does not).
// Every stored refusal, withdrawal and supersede counts whatever its
// timestamp says: Seq is the order of record, wall-clock time is not.
//
// The decision is made from two events and two stream-wide facts
// (PR 81 round 2, M2: a bounded summary must decide exactly as the whole
// stream does, so the rule names only what a summary can keep):
//
//   - S, the stream's last series-level event (a series "yes", a series
//     "no", a series withdrawal);
//   - C, the stream's last call-level event for this occurrence (a call
//     "yes", "no" or withdrawal naming it);
//   - the highest disclosure version the server issued to the stream;
//   - whether a supersede was recorded after the deciding event.
//
// A call "no" or withdrawal as C ALWAYS blocks this call, whatever S says;
// only a later call "yes" replaces it. Otherwise the later of S and C
// decides. A deciding "yes" counts only if it was recorded at or before at,
// its disclosure Version, Hash and Kind equal current's, no supersede was
// recorded after it (whatever it names), current is not below the highest
// version, and
// (a call "yes") the occurrence's start equals the start recorded with it.
// A deciding "yes" that does not count is NOT consent, and nothing older
// is consulted instead: the person is asked again (fail closed; a stale
// call "yes" never uncovers an older series "yes", a "yes" recorded after
// at never uncovers an older state).
// Effective takes the stream's user from its own lowest-Seq event, so it
// cannot tell whose stream it was given: callers that know the user (every
// production caller) use EffectiveFor, EffectiveAny or MayRecord.
func Effective(events []Event, occ Occurrence, current Disclosure, at time.Time) Decision {
	if len(events) == 0 {
		return effective(nil, "", occ, current, at)
	}
	first := events[0]
	for _, e := range events {
		if e.Seq < first.Seq {
			first = e
		}
	}
	return effective(events, first.User, occ, current, at)
}

// EffectiveFor is Effective for the stream of user: every event must belong
// to user (review minor 2: the stream's own first event is not trusted).
func EffectiveFor(events []Event, user UserID, occ Occurrence, current Disclosure, at time.Time) Decision {
	if user == "" {
		events = nil // an empty user reference can never have consented
	}
	return effective(events, user, occ, current, at)
}

// EffectiveAny is EffectiveFor against several current disclosures (one per
// locale of the same wording and version): the user consents if a "yes"
// counts under ANY of them, that is if their deciding "yes" was given to the
// current disclosure in its own locale. With none consenting the decision
// for currents[0] is returned (stale_disclosure when currents is empty).
func EffectiveAny(events []Event, user UserID, occ Occurrence, currents []Disclosure, at time.Time) Decision {
	if len(currents) == 0 {
		return EffectiveFor(events, user, occ, Disclosure{}, at)
	}
	first := EffectiveFor(events, user, occ, currents[0], at)
	if first.Consented {
		return first
	}
	for _, cur := range currents[1:] {
		if d := EffectiveFor(events, user, occ, cur, at); d.Consented {
			return d
		}
	}
	return first
}

func effective(events []Event, user UserID, occ Occurrence, current Disclosure, at time.Time) Decision {
	if occ.ID == "" || occ.Start.IsZero() {
		return Decision{Reason: ReasonInvalidRequest}
	}
	occ.Start = Normalize(occ.Start)
	if len(events) == 0 {
		return Decision{Reason: ReasonNoAnswer}
	}
	sorted, err := canonical(events, user)
	if err != nil {
		return Decision{Reason: ReasonInvalidStream}
	}
	var series, call *Event // S and C
	highest := 0            // the highest disclosure version the server issued to this stream
	for i, e := range sorted {
		if versioned(e) {
			highest = max(highest, e.Disclosure.Version)
		}
		switch {
		case seriesLevel(e):
			series = &sorted[i]
		case callLevel(e, occ.ID):
			call = &sorted[i]
		}
	}
	d := series
	if call != nil && (reduction(*call) || series == nil || call.Seq > series.Seq) {
		d = call
	}
	if d == nil {
		return Decision{Reason: ReasonNoAnswer}
	}
	switch {
	case d.Type == EventWithdrawn:
		return Decision{Reason: ReasonWithdrawn, Seq: d.Seq}
	case d.Answer == AnswerNo && d.Scope.Kind == ScopeCall:
		return Decision{Reason: ReasonRefusedCall, Seq: d.Seq}
	case d.Answer == AnswerNo:
		return Decision{Reason: ReasonRefusedSeries, Seq: d.Seq}
	case d.At.After(at):
		return Decision{Reason: ReasonNoAnswer, Seq: d.Seq} // not given yet at at
	case d.Scope.Kind == ScopeCall && !d.OccurrenceStart.Equal(occ.Start):
		return Decision{Reason: ReasonStaleDisclosure, Seq: d.Seq} // the call was moved: ask again
	}
	stale := current.Hash == "" || current.Version <= 0 || current.Version < highest || d.Disclosure != current
	for _, e := range sorted[d.Seq:] {
		stale = stale || e.Type == EventSuperseded // any later supersede: ask again
	}
	if stale {
		return Decision{Reason: ReasonStaleDisclosure, Seq: d.Seq}
	}
	if d.Scope.Kind == ScopeCall {
		return Decision{Consented: true, Reason: ReasonConsentedCall, Seq: d.Seq}
	}
	return Decision{Consented: true, Reason: ReasonConsentedSeries, Seq: d.Seq}
}

func blockers(population []UserID, perUser map[UserID][]Event, occ Occurrence, currents []Disclosure, at time.Time) []Blocking {
	users := slices.Clone(population)
	slices.Sort(users)
	users = slices.Compact(users)
	var out []Blocking
	for _, u := range users {
		if d := EffectiveAny(perUser[u], u, occ, currents, at); !d.Consented {
			out = append(out, Blocking{User: u, Reason: d.Reason})
		}
	}
	return out
}

// MayRecord reports whether recording is allowed: every user of population
// (the room's safety set, supplied by the caller) must have effective consent
// for the occurrence (see Effective). Duplicates count once; each perUser
// stream is validated against its map key. An empty population is never
// allowed. blocking is only the NUMBER of users who block; the default shape
// carries no identity. Never show participants anything but "Waiting for
// everyone to agree".
func MayRecord(population []UserID, perUser map[UserID][]Event, occ Occurrence, current Disclosure, at time.Time) (ok bool, blocking int) {
	return MayRecordAny(population, perUser, occ, []Disclosure{current}, at)
}

// MayRecordAny is MayRecord against several current disclosures (one per
// locale, see EffectiveAny): each user must consent under one of them.
func MayRecordAny(population []UserID, perUser map[UserID][]Event, occ Occurrence, currents []Disclosure, at time.Time) (ok bool, blocking int) {
	if len(population) == 0 {
		return false, 0
	}
	n := len(blockers(population, perUser, occ, currents, at))
	return n == 0, n
}

// BlockingDetail lists who blocks recording and why. SERVER ONLY: its output
// must never reach participants (not who, not refused-vs-unanswered).
func BlockingDetail(population []UserID, perUser map[UserID][]Event, occ Occurrence, current Disclosure, at time.Time) []Blocking {
	return BlockingDetailAny(population, perUser, occ, []Disclosure{current}, at)
}

// BlockingDetailAny is BlockingDetail against several current disclosures.
// SERVER ONLY.
func BlockingDetailAny(population []UserID, perUser map[UserID][]Event, occ Occurrence, currents []Disclosure, at time.Time) []Blocking {
	if len(population) == 0 {
		return nil
	}
	return blockers(population, perUser, occ, currents, at)
}
