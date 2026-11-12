package consent4meetingus

import "time"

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
// idempotency key. Scope and Answer are used by ask/answer/withdraw; for an
// ask, Scope.Occurrence is the call the prompt is about. Disclosure is the
// disclosure shown (ask, answer) or the new one (supersede).
type Command struct {
	ID         string
	Type       CommandType
	User       UserID
	Scope      Scope
	Answer     Answer
	Disclosure Disclosure
	At         time.Time
	Cause      Cause
}

// Apply validates cmd against the user's existing events and returns the
// events to append (always exactly one). It never panics.
//
// Replaying a command whose ID is already in events returns that original
// event unchanged (its Seq is <= len(events); see Replayed) and no error;
// the same ID with different content is ErrCommandIDReused.
func Apply(events []Event, cmd Command) ([]Event, error) {
	if err := checkStream(events, cmd.User); err != nil {
		return nil, err
	}
	if err := checkCommand(cmd); err != nil {
		return nil, err
	}
	ev := Event{
		Seq: len(events) + 1, CommandID: cmd.ID, User: cmd.User, Scope: cmd.Scope,
		Answer: cmd.Answer, Disclosure: cmd.Disclosure, At: cmd.At, Cause: cmd.Cause,
	}
	switch cmd.Type {
	case CmdAsk:
		ev.Type = EventAsked
	case CmdAnswer:
		ev.Type = EventAnswered
	case CmdWithdraw:
		ev.Type = EventWithdrawn
	default:
		ev.Type = EventSuperseded
	}
	for _, p := range events {
		if p.CommandID == cmd.ID {
			cand := ev
			cand.Seq = p.Seq
			if sameEvent(p, cand) {
				return []Event{p}, nil
			}
			return nil, ErrCommandIDReused
		}
	}
	if len(events) > 0 && cmd.At.Before(events[len(events)-1].At) {
		return nil, ErrTimeRegression
	}
	var err error
	switch cmd.Type {
	case CmdAsk:
		err = checkAsk(cmd)
	case CmdAnswer:
		err = checkAnswer(events, cmd)
	case CmdWithdraw:
		err = checkWithdraw(cmd)
	default:
		err = checkSupersede(cmd)
	}
	if err != nil {
		return nil, err
	}
	return []Event{ev}, nil
}

// Replayed reports whether the events returned by Apply are a replay of
// events already in the stream (nothing to append).
func Replayed(existing, applied []Event) bool {
	return len(applied) > 0 && applied[0].Seq <= len(existing)
}

func sameEvent(a, b Event) bool {
	at := a.At.Equal(b.At)
	a.At, b.At = time.Time{}, time.Time{}
	return at && a == b
}

func checkStream(events []Event, user UserID) error {
	for i, e := range events {
		if e.Seq != i+1 {
			return ErrSequenceGap
		}
		if e.User != user {
			return ErrUserMismatch
		}
	}
	return nil
}

func checkCommand(cmd Command) error {
	if cmd.ID == "" || cmd.User == "" || cmd.At.IsZero() {
		return ErrInvalidCommand
	}
	switch cmd.Type {
	case CmdAsk, CmdAnswer, CmdWithdraw, CmdSupersede:
	default:
		return ErrInvalidCommand
	}
	switch cmd.Cause.Kind {
	case CauseUser:
		if cmd.Cause.By == "" {
			return ErrCauseInvalid
		}
	case CauseSystem, CauseDisclosureChange:
	default:
		return ErrCauseInvalid
	}
	switch cmd.Type {
	case CmdAnswer:
		// Only the person can answer for themselves.
		if cmd.Cause.Kind != CauseUser || cmd.Cause.By != cmd.User {
			return ErrCauseInvalid
		}
	case CmdSupersede:
		if cmd.Cause.Kind != CauseDisclosureChange {
			return ErrCauseInvalid
		}
	}
	return nil
}

func validDisclosure(d Disclosure) bool {
	return d.Hash != "" && d.Version > 0 && (d.Kind == KindGroup || d.Kind == KindOneToOne)
}

func checkAsk(cmd Command) error {
	if (cmd.Scope.Kind != ScopeSeries && cmd.Scope.Kind != ScopeCall) || cmd.Scope.Occurrence == "" {
		return ErrInvalidScope
	}
	if !validDisclosure(cmd.Disclosure) {
		return ErrInvalidDisclosure
	}
	return nil
}

func checkWithdraw(cmd Command) error {
	switch {
	case cmd.Scope.Kind == ScopeSeries && cmd.Scope.Occurrence == "":
	case cmd.Scope.Kind == ScopeCall && cmd.Scope.Occurrence != "":
	default:
		return ErrInvalidScope
	}
	return nil
}

func checkSupersede(cmd Command) error {
	if !validDisclosure(cmd.Disclosure) {
		return ErrInvalidDisclosure
	}
	return nil
}

func checkAnswer(events []Event, cmd Command) error {
	pending := Derive(events).PendingAsk
	if pending == nil {
		return ErrNoPendingAsk
	}
	if cmd.Disclosure != pending.Disclosure {
		return ErrDisclosureMismatch
	}
	s := cmd.Scope
	// Shape: series=yes, none=no, call=yes|no, with the right occurrence field.
	switch s.Kind {
	case ScopeSeries, ScopeNone:
		want := AnswerYes
		if s.Kind == ScopeNone {
			want = AnswerNo
		}
		if s.Occurrence != "" {
			return ErrInvalidScope
		}
		if cmd.Answer != want {
			return ErrInvalidAnswer
		}
	case ScopeCall:
		if s.Occurrence == "" {
			return ErrInvalidScope
		}
		if cmd.Answer != AnswerYes && cmd.Answer != AnswerNo {
			return ErrInvalidAnswer
		}
	default:
		return ErrInvalidScope
	}
	if s.Kind == ScopeCall && s.Occurrence != pending.Scope.Occurrence {
		return ErrOccurrenceMismatch
	}
	// A single-call prompt offers only yes/no for its own call.
	if pending.Scope.Kind == ScopeCall && s.Kind != ScopeCall {
		return ErrScopeNotOffered
	}
	// A series prompt offers all calls / that one call (yes) / no consent.
	if pending.Scope.Kind == ScopeSeries && s.Kind == ScopeCall && cmd.Answer != AnswerYes {
		return ErrScopeNotOffered
	}
	return nil
}
