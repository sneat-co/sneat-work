package consent4meetingus

import (
	"slices"
	"time"
)

type fold struct {
	reason  Reason
	version int
	hash    string
	kind    Kind
	seq     int
	stale   bool
}

func (f fold) consented() bool {
	return f.reason == ReasonConsentedSeries || f.reason == ReasonConsentedCall
}

func consentFold(r Reason, e Event) fold {
	return fold{reason: r, version: e.Disclosure.Version, hash: e.Disclosure.Hash, kind: e.Disclosure.Kind, seq: e.Seq}
}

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
// A series answer or withdrawal applies to every occurrence, a call answer or
// withdrawal only to the call it names. A refusal or withdrawal for this call
// ALWAYS overrides series consent for it, whatever the order; only a later
// explicit "yes" for the same call revives it. A call-level "yes" counts only
// while the occurrence's start equals the start recorded with the answer (a
// rescheduled call needs a new yes); a call-level refusal or withdrawal
// persists across reschedules. A "yes" counts only if its disclosure Version,
// Hash and Kind equal current's.
//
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
	cur := fold{reason: ReasonNoAnswer}
	var blocked *fold // call-level refusal/withdrawal for this occurrence
	highest := 0      // the highest disclosure version the server issued to this stream
	for _, e := range sorted {
		if e.Type == EventAsked || e.Type == EventSuperseded || e.Type == EventAnswered && e.Answer == AnswerYes {
			highest = max(highest, e.Disclosure.Version)
		}
		switch e.Type {
		case EventAnswered:
			cur, blocked = answered(cur, blocked, e, occ, at)
		case EventWithdrawn:
			f := fold{reason: ReasonWithdrawn, seq: e.Seq}
			if e.Scope.Kind == ScopeSeries {
				cur = f
			} else if e.Scope.Occurrence == occ.ID {
				cur, blocked = f, &f
			}
		case EventSuperseded:
			// Informational defence in depth: the Version comparison below
			// already makes consent lapse without this event.
			if cur.consented() && (cur.version != e.Disclosure.Version || cur.hash != e.Disclosure.Hash || cur.kind != e.Disclosure.Kind) {
				cur.stale = true
			}
		}
	}
	if blocked != nil {
		return Decision{Reason: blocked.reason, Seq: blocked.seq}
	}
	// A current Version below one the stream has already seen is a
	// disclosure that went DOWN: fail closed (review minor 1).
	if cur.consented() && (cur.stale || current.Hash == "" || current.Version <= 0 || current.Version < highest ||
		cur.version != current.Version || cur.hash != current.Hash || cur.kind != current.Kind) {
		return Decision{Reason: ReasonStaleDisclosure, Seq: cur.seq}
	}
	return Decision{Consented: cur.consented(), Reason: cur.reason, Seq: cur.seq}
}

func answered(cur fold, blocked *fold, e Event, occ Occurrence, at time.Time) (fold, *fold) {
	switch e.Scope.Kind {
	case ScopeSeries:
		if e.At.After(at) {
			return cur, blocked
		}
		return consentFold(ReasonConsentedSeries, e), blocked
	case ScopeNone:
		return fold{reason: ReasonRefusedSeries, seq: e.Seq}, blocked
	default: // ScopeCall
		if e.Scope.Occurrence != occ.ID {
			return cur, blocked
		}
		if e.Answer == AnswerNo {
			f := fold{reason: ReasonRefusedCall, seq: e.Seq}
			return f, &f
		}
		if e.At.After(at) || !e.OccurrenceStart.Equal(occ.Start) {
			return cur, blocked // not counted yet, or lapsed by a reschedule
		}
		return consentFold(ReasonConsentedCall, e), nil
	}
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
