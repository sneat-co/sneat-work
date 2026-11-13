package consent4meetingus

import (
	"time"
)

// CommandType is the kind of a command.
type CommandType string

// Command types.
const (
	CmdAsk       CommandType = "ask"
	CmdAnswer    CommandType = "answer"
	CmdWithdraw  CommandType = "withdraw"
	CmdSupersede CommandType = "supersede"
)

// Command asks Apply to append one event to a user's stream. ID is the
// idempotency key (a bounded opaque token). Scope and Answer are used by
// ask/answer/withdraw; for an ask, Scope.Occurrence is the call the prompt is
// about. OccurrenceStart is that call's scheduled start as shown to the
// person (ask, call-level answer). Disclosure is the disclosure shown (ask,
// answer) or the new one (supersede). At is the claimed instant.
type Command struct {
	ID              string
	Type            CommandType
	User            UserID
	Scope           Scope
	Answer          Answer
	Disclosure      Disclosure
	OccurrenceStart time.Time
	At              time.Time
	Cause           Cause
}

// Blocking reports whether the command can only reduce consent: a withdrawal
// or a "no". Blocking commands are never refused for technical reasons.
func (c Command) Blocking() bool {
	return c.Type == CmdWithdraw || c.Type == CmdAnswer && c.Answer == AnswerNo
}

// Apply validates cmd against the user's existing events and returns the
// single event to append. It never panics.
//
// The stream is validated first (sorted by Seq; gaps, foreign users and
// malformed events are errors; such a stream blocks recording on its own, see
// Effective). A withdrawal or a "no" is never refused for a technical reason:
// its time is clamped to max(previous, claimed) (claimed kept in ClaimedAt),
// it needs no pending ask, and a malformed or mismatching scope is widened
// (a call "no" without an occurrence becomes a series "no"; a withdrawal
// without a valid call scope becomes a series withdrawal). Only a "yes" is
// strict: pending ask, exact disclosure (version, hash, kind), the asked
// occurrence and start, and the person themself as cause. All events'
// times are clamped the same way.
//
// Replaying a command whose ID is already in events returns the original
// event (its Seq is <= len(events); see Replayed) when the meaning (user,
// type, scope, answer, disclosure, occurrence start) is the same, whatever
// the timestamps; the same ID with different meaning is ErrCommandIDReused.
func Apply(events []Event, cmd Command) ([]Event, error) {
	if err := checkCommand(cmd); err != nil {
		return nil, err
	}
	sorted, err := canonical(events, cmd.User)
	if err != nil {
		return nil, err
	}
	ev := build(sorted, cmd)
	for _, p := range sorted {
		if p.CommandID == cmd.ID {
			cand := ev
			cand.Seq = p.Seq
			if sameMeaning(p, cand) {
				return []Event{p}, nil
			}
			return nil, ErrCommandIDReused
		}
	}
	switch cmd.Type {
	case CmdAsk:
		err = checkAsk(cmd)
	case CmdAnswer:
		if cmd.Answer == AnswerNo {
			break
		}
		err = checkYes(sorted, cmd)
	}
	if err != nil {
		return nil, err
	}
	return []Event{ev}, nil
}

// build assembles the event, normalising blocking commands.
func build(sorted []Event, cmd Command) Event {
	ev := Event{
		Seq: len(sorted) + 1, CommandID: cmd.ID, Purpose: PurposeRecording, User: cmd.User,
		Scope: cmd.Scope, Answer: cmd.Answer, Disclosure: cmd.Disclosure, OccurrenceStart: Normalize(cmd.OccurrenceStart),
		At: Normalize(cmd.At), ClaimedAt: Normalize(cmd.At), Cause: cmd.Cause,
	}
	if n := len(sorted); n > 0 && sorted[n-1].At.After(ev.At) {
		ev.At = sorted[n-1].At
	}
	switch cmd.Type {
	case CmdAsk:
		ev.Type = EventAsked
	case CmdAnswer:
		ev.Type = EventAnswered
		if cmd.Answer == AnswerNo {
			ev.Scope = Scope{Kind: ScopeNone}
			if cmd.Scope.Kind == ScopeCall && cmd.Scope.Occurrence != "" {
				ev.Scope = cmd.Scope
			}
		} else if cmd.Scope.Kind == ScopeSeries {
			ev.OccurrenceStart = time.Time{}
		}
	case CmdWithdraw:
		ev.Type = EventWithdrawn
		ev.Answer, ev.Disclosure, ev.OccurrenceStart = "", Disclosure{}, time.Time{}
		if cmd.Scope.Kind != ScopeCall || cmd.Scope.Occurrence == "" {
			ev.Scope = Scope{Kind: ScopeSeries}
		}
	default:
		ev.Type = EventSuperseded
		ev.Scope, ev.Answer, ev.OccurrenceStart = Scope{}, "", time.Time{}
	}
	return ev
}

// Replayed reports whether the events returned by Apply are a replay of
// events already in the stream (nothing to append).
func Replayed(existing, applied []Event) bool {
	return len(applied) > 0 && applied[0].Seq <= len(existing)
}

func sameMeaning(a, b Event) bool {
	return a.User == b.User && a.Type == b.Type && a.Scope == b.Scope && a.Answer == b.Answer &&
		a.Disclosure == b.Disclosure && Normalize(a.OccurrenceStart).Equal(Normalize(b.OccurrenceStart))
}

// Normalize is the precision every instant of the package has: UTC,
// truncated to the microsecond (what Firestore stores). Apply normalises
// every instant of the events it builds and Effective the occurrence start
// it is given, so an event read back from storage is identical to the one
// built, and a retry with a nanosecond instant is still a replay (review
// minor 3). The zero time stays zero.
func Normalize(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

func checkCommand(cmd Command) error {
	if !validToken(cmd.ID) || cmd.User == "" || cmd.At.IsZero() {
		return ErrInvalidCommand
	}
	var e Event
	e.User, e.Cause = cmd.User, cmd.Cause
	switch cmd.Type {
	case CmdAsk:
		e.Type = EventAsked
	case CmdAnswer:
		e.Type = EventAnswered
		if cmd.Answer != AnswerYes && cmd.Answer != AnswerNo {
			return ErrInvalidAnswer
		}
	case CmdWithdraw:
		e.Type = EventWithdrawn
	case CmdSupersede:
		e.Type = EventSuperseded
	default:
		return ErrInvalidCommand
	}
	if !causeOK(e) {
		return ErrCauseInvalid
	}
	return nil
}

func checkAsk(cmd Command) error {
	if (cmd.Scope.Kind != ScopeSeries && cmd.Scope.Kind != ScopeCall) || cmd.Scope.Occurrence == "" || cmd.OccurrenceStart.IsZero() {
		return ErrInvalidScope
	}
	if !validDisclosure(cmd.Disclosure) {
		return ErrInvalidDisclosure
	}
	return nil
}

// checkYes holds the strict rules for a "yes".
func checkYes(sorted []Event, cmd Command) error {
	pending := Derive(sorted).PendingAsk
	if pending == nil {
		return ErrNoPendingAsk
	}
	if cmd.Disclosure != pending.Disclosure {
		return ErrDisclosureMismatch
	}
	s := cmd.Scope
	switch s.Kind {
	case ScopeSeries:
		if s.Occurrence != "" {
			return ErrInvalidScope
		}
	case ScopeCall:
		if s.Occurrence == "" {
			return ErrInvalidScope
		}
		if s.Occurrence != pending.Scope.Occurrence || !cmd.OccurrenceStart.Equal(pending.OccurrenceStart) {
			return ErrOccurrenceMismatch
		}
	case ScopeNone:
		return ErrInvalidAnswer // "none" is a "no"
	default:
		return ErrInvalidScope
	}
	// A single-call prompt offers only yes/no for its own call.
	if pending.Scope.Kind == ScopeCall && s.Kind != ScopeCall {
		return ErrScopeNotOffered
	}
	return nil
}
