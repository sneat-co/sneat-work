package consent4meetingus

import (
	"slices"
)

const maxTokenLen = 64

// validToken reports whether s is a bounded opaque token: 1..64 characters of
// [A-Za-z0-9._:-]. Command ids are stored, so they must not carry free text.
func validToken(s string) bool {
	if s == "" || len(s) > maxTokenLen {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}

func validDisclosure(d Disclosure) bool {
	return d.Hash != "" && d.Version > 0 && (d.Kind == KindGroup || d.Kind == KindOneToOne)
}

// causeOK checks the cause allowed for each event type. Nobody but the
// person (or the system, on membership end) may withdraw; only the person
// may answer.
func causeOK(e Event) bool {
	c := e.Cause
	switch e.Type {
	case EventAnswered:
		return c.Kind == CauseUser && c.By == e.User
	case EventWithdrawn:
		return c.Kind == CauseUser && c.By == e.User || c.Kind == CauseSystem && c.Code == CodeMembershipEnded
	case EventAsked:
		return c.Kind == CauseSystem && c.Code == "" || c.Kind == CauseUser && c.By != ""
	default: // EventSuperseded
		return c.Kind == CauseDisclosureChange
	}
}

// validEvent reports whether one stored event is well-formed.
func validEvent(e Event, user UserID) bool {
	if e.User != user || e.Purpose != PurposeRecording || !validToken(e.CommandID) ||
		e.At.IsZero() || e.ClaimedAt.IsZero() {
		return false
	}
	switch e.Type {
	case EventAsked:
		return (e.Scope.Kind == ScopeSeries || e.Scope.Kind == ScopeCall) &&
			e.Scope.Occurrence != "" && !e.OccurrenceStart.IsZero() && validDisclosure(e.Disclosure) && causeOK(e)
	case EventAnswered:
		return validAnswered(e) && causeOK(e)
	case EventWithdrawn:
		return (e.Scope.Kind == ScopeSeries && e.Scope.Occurrence == "" ||
			e.Scope.Kind == ScopeCall && e.Scope.Occurrence != "") && causeOK(e)
	case EventSuperseded:
		return validDisclosure(e.Disclosure) && causeOK(e)
	}
	return false
}

func validAnswered(e Event) bool {
	switch e.Scope.Kind {
	case ScopeSeries:
		return e.Scope.Occurrence == "" && e.Answer == AnswerYes && validDisclosure(e.Disclosure)
	case ScopeNone:
		return e.Scope.Occurrence == "" && e.Answer == AnswerNo
	case ScopeCall:
		if e.Scope.Occurrence == "" {
			return false
		}
		return e.Answer == AnswerNo || e.Answer == AnswerYes && validDisclosure(e.Disclosure) && !e.OccurrenceStart.IsZero()
	}
	return false
}

// canonical returns a copy of events sorted by Seq after checking, in this
// order: Seq runs 1..n without gaps or duplicates (ErrSequenceGap), every
// event belongs to user (ErrUserMismatch), every event is well-formed
// (ErrInvalidStream).
func canonical(events []Event, user UserID) ([]Event, error) {
	s := slices.Clone(events)
	slices.SortStableFunc(s, func(a, b Event) int { return a.Seq - b.Seq })
	for i, e := range s {
		if e.Seq != i+1 {
			return nil, ErrSequenceGap
		}
	}
	for _, e := range s {
		if e.User != user {
			return nil, ErrUserMismatch
		}
	}
	for _, e := range s {
		if !validEvent(e, user) {
			return nil, ErrInvalidStream
		}
	}
	return s, nil
}
