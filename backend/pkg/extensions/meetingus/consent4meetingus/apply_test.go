package consent4meetingus_test

import (
	"errors"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

func askCmd(id string, kind c.ScopeKind, o c.OccurrenceID, h string, min int) c.Command {
	return c.Command{ID: id, Type: c.CmdAsk, User: "u", Scope: c.Scope{Kind: kind, Occurrence: o}, Disclosure: disc(h), At: at(min), Cause: c.Cause{Kind: c.CauseSystem}}
}

func ansCmd(id string, s c.Scope, a c.Answer, h string, min int) c.Command {
	return c.Command{ID: id, Type: c.CmdAnswer, User: "u", Scope: s, Answer: a, Disclosure: disc(h), At: at(min), Cause: userCause("u")}
}

// mustApply applies and appends, failing the test on error.
func mustApply(t *testing.T, evs []c.Event, cmd c.Command) []c.Event {
	t.Helper()
	out, err := c.Apply(evs, cmd)
	if err != nil || len(out) != 1 || out[0].Seq != len(evs)+1 {
		t.Fatalf("apply %s: %v %v", cmd.ID, out, err)
	}
	return append(append([]c.Event(nil), evs...), out...)
}

func TestApply_HappyPaths(t *testing.T) {
	series := c.Scope{Kind: c.ScopeSeries}
	call := c.Scope{Kind: c.ScopeCall, Occurrence: callA}
	none := c.Scope{Kind: c.ScopeNone}
	tests := []struct {
		name   string
		prompt c.ScopeKind
		ans    c.Scope
		answer c.Answer
		reason c.Reason
	}{
		{"series prompt: all calls", c.ScopeSeries, series, c.AnswerYes, c.ReasonConsentedSeries},
		{"series prompt: only this call", c.ScopeSeries, call, c.AnswerYes, c.ReasonConsentedCall},
		{"series prompt: no", c.ScopeSeries, none, c.AnswerNo, c.ReasonRefusedSeries},
		{"call prompt: yes", c.ScopeCall, call, c.AnswerYes, c.ReasonConsentedCall},
		{"call prompt: no", c.ScopeCall, call, c.AnswerNo, c.ReasonRefusedCall},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var evs []c.Event
			evs = mustApply(t, evs, askCmd("ask1", tt.prompt, callA, "h1", 1))
			if evs[0].Type != c.EventAsked || evs[0].Seq != 1 {
				t.Fatalf("%+v", evs[0])
			}
			evs = mustApply(t, evs, ansCmd("ans1", tt.ans, tt.answer, "h1", 2))
			if evs[1].Type != c.EventAnswered {
				t.Fatalf("%+v", evs[1])
			}
			if d := c.Effective(evs, callA, disc("h1"), at(3)); d.Reason != tt.reason {
				t.Fatalf("got %+v want %s", d, tt.reason)
			}
		})
	}
}

func TestApply_WithdrawAlwaysAllowed(t *testing.T) {
	// No prior events, no pending ask.
	wd := c.Command{ID: "w1", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeCall, Occurrence: callA}, At: at(1), Cause: userCause("u")}
	evs := mustApply(t, nil, wd)
	if evs[0].Type != c.EventWithdrawn {
		t.Fatal(evs[0])
	}
	// Series withdrawal by the system (e.g. membership ended) is allowed too.
	wd2 := c.Command{ID: "w2", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeSeries}, At: at(2), Cause: c.Cause{Kind: c.CauseSystem}}
	evs = mustApply(t, evs, wd2)
	if d := c.Effective(evs, callB, disc("h1"), at(3)); d.Reason != c.ReasonWithdrawn {
		t.Fatal(d)
	}
}

func TestApply_Supersede(t *testing.T) {
	evs := mustApply(t, nil, askCmd("ask1", c.ScopeSeries, callA, "h1", 1))
	sup := c.Command{ID: "s1", Type: c.CmdSupersede, User: "u", Disclosure: disc("h2"), At: at(2), Cause: c.Cause{Kind: c.CauseDisclosureChange}}
	evs = mustApply(t, evs, sup)
	if evs[1].Type != c.EventSuperseded {
		t.Fatal(evs[1])
	}
	// The pending ask was cancelled: the person must be asked again.
	_, err := c.Apply(evs, ansCmd("ans1", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 3))
	if !errors.Is(err, c.ErrNoPendingAsk) {
		t.Fatalf("got %v", err)
	}
}

func TestApply_Errors(t *testing.T) {
	series := c.Scope{Kind: c.ScopeSeries}
	callAS := c.Scope{Kind: c.ScopeCall, Occurrence: callA}
	callBS := c.Scope{Kind: c.ScopeCall, Occurrence: callB}
	askSeries := []c.Event{ev(1, c.EventAsked, c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, "", disc("h1"), 1)}
	askCall := []c.Event{ev(1, c.EventAsked, callAS, "", disc("h1"), 1)}
	answered := []c.Event{askSeries[0], yesSeries(2, "h1", 2)}
	tests := []struct {
		name string
		evs  []c.Event
		cmd  c.Command
		want error
	}{
		{"sequence gap", []c.Event{askSeries[0], yesSeries(3, "h1", 2)}, ansCmd("x", series, c.AnswerYes, "h1", 3), c.ErrSequenceGap},
		{"sequence starts at 2", []c.Event{yesSeries(2, "h1", 2)}, ansCmd("x", series, c.AnswerYes, "h1", 3), c.ErrSequenceGap},
		{"foreign user event", []c.Event{func() c.Event { e := askSeries[0]; e.User = "other"; return e }()}, ansCmd("x", series, c.AnswerYes, "h1", 3), c.ErrUserMismatch},
		{"no command id", nil, c.Command{Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: userCause("u")}, c.ErrInvalidCommand},
		{"no user", nil, c.Command{ID: "x", Type: c.CmdWithdraw, Scope: series, At: at(1), Cause: c.Cause{Kind: c.CauseSystem}}, c.ErrInvalidCommand},
		{"zero time", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, Cause: userCause("u")}, c.ErrInvalidCommand},
		{"unknown type", nil, c.Command{ID: "x", Type: "zap", User: "u", At: at(1), Cause: userCause("u")}, c.ErrInvalidCommand},
		{"unknown cause", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: c.Cause{Kind: "?"}}, c.ErrCauseInvalid},
		{"user cause without by", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: c.Cause{Kind: c.CauseUser}}, c.ErrCauseInvalid},
		{"answer by someone else", askSeries, func() c.Command {
			m := ansCmd("x", series, c.AnswerYes, "h1", 2)
			m.Cause = userCause("boss")
			return m
		}(), c.ErrCauseInvalid},
		{"answer by system", askSeries, func() c.Command {
			m := ansCmd("x", series, c.AnswerYes, "h1", 2)
			m.Cause = c.Cause{Kind: c.CauseSystem}
			return m
		}(), c.ErrCauseInvalid},
		{"supersede wrong cause", nil, c.Command{ID: "x", Type: c.CmdSupersede, User: "u", Disclosure: disc("h2"), At: at(1), Cause: c.Cause{Kind: c.CauseSystem}}, c.ErrCauseInvalid},
		{"supersede bad disclosure", nil, c.Command{ID: "x", Type: c.CmdSupersede, User: "u", At: at(1), Cause: c.Cause{Kind: c.CauseDisclosureChange}}, c.ErrInvalidDisclosure},
		{"time regression", askSeries, ansCmd("x", series, c.AnswerYes, "h1", 0), c.ErrTimeRegression},
		{"ask none scope", nil, askCmd("x", c.ScopeNone, callA, "h1", 1), c.ErrInvalidScope},
		{"ask without occurrence", nil, askCmd("x", c.ScopeSeries, "", "h1", 1), c.ErrInvalidScope},
		{"ask bad disclosure hash", nil, askCmd("x", c.ScopeSeries, callA, "", 1), c.ErrInvalidDisclosure},
		{"ask bad disclosure version", nil, func() c.Command { m := askCmd("x", c.ScopeSeries, callA, "h", 1); m.Disclosure.Version = 0; return m }(), c.ErrInvalidDisclosure},
		{"ask bad disclosure kind", nil, func() c.Command { m := askCmd("x", c.ScopeSeries, callA, "h", 1); m.Disclosure.Kind = ""; return m }(), c.ErrInvalidDisclosure},
		{"withdraw none", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeNone}, At: at(1), Cause: userCause("u")}, c.ErrInvalidScope},
		{"withdraw call without occurrence", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeCall}, At: at(1), Cause: userCause("u")}, c.ErrInvalidScope},
		{"withdraw series with occurrence", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, At: at(1), Cause: userCause("u")}, c.ErrInvalidScope},
		{"answer without ask", nil, ansCmd("x", series, c.AnswerYes, "h1", 1), c.ErrNoPendingAsk},
		{"answer after answered", answered, ansCmd("x", series, c.AnswerYes, "h1", 3), c.ErrNoPendingAsk},
		{"answer other disclosure", askSeries, ansCmd("x", series, c.AnswerYes, "h2", 2), c.ErrDisclosureMismatch},
		{"series with occurrence", askSeries, ansCmd("x", c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, c.AnswerYes, "h1", 2), c.ErrInvalidScope},
		{"none with occurrence", askSeries, ansCmd("x", c.Scope{Kind: c.ScopeNone, Occurrence: callA}, c.AnswerNo, "h1", 2), c.ErrInvalidScope},
		{"call without occurrence", askCall, ansCmd("x", c.Scope{Kind: c.ScopeCall}, c.AnswerYes, "h1", 2), c.ErrInvalidScope},
		{"unknown scope", askCall, ansCmd("x", c.Scope{Kind: "q"}, c.AnswerYes, "h1", 2), c.ErrInvalidScope},
		{"series with no", askSeries, ansCmd("x", series, c.AnswerNo, "h1", 2), c.ErrInvalidAnswer},
		{"none with yes", askSeries, ansCmd("x", c.Scope{Kind: c.ScopeNone}, c.AnswerYes, "h1", 2), c.ErrInvalidAnswer},
		{"call with maybe", askCall, ansCmd("x", callAS, "maybe", "h1", 2), c.ErrInvalidAnswer},
		{"other occurrence than asked (call prompt)", askCall, ansCmd("x", callBS, c.AnswerYes, "h1", 2), c.ErrOccurrenceMismatch},
		{"other occurrence than asked (series prompt)", askSeries, ansCmd("x", callBS, c.AnswerYes, "h1", 2), c.ErrOccurrenceMismatch},
		{"series answer to call prompt", askCall, ansCmd("x", series, c.AnswerYes, "h1", 2), c.ErrScopeNotOffered},
		{"none answer to call prompt", askCall, ansCmd("x", c.Scope{Kind: c.ScopeNone}, c.AnswerNo, "h1", 2), c.ErrScopeNotOffered},
		{"call no to series prompt", askSeries, ansCmd("x", callAS, c.AnswerNo, "h1", 2), c.ErrScopeNotOffered},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := c.Apply(tt.evs, tt.cmd)
			if !errors.Is(err, tt.want) || out != nil {
				t.Fatalf("got %v %v want %v", out, err, tt.want)
			}
		})
	}
}

func TestApply_IdempotentReplay(t *testing.T) {
	evs := mustApply(t, nil, askCmd("ask1", c.ScopeSeries, callA, "h1", 1))
	ans := ansCmd("ans1", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 2)
	evs = mustApply(t, evs, ans)
	// Same command again, even with an equal instant in another zone.
	ans.At = ans.At.In(time.FixedZone("x", 3600))
	again, err := c.Apply(evs, ans)
	if err != nil || len(again) != 1 || !again[0].At.Equal(evs[1].At) {
		t.Fatalf("replay: %v %v", again, err)
	}
	if again[0].Seq != 2 || !c.Replayed(evs, again) {
		t.Fatalf("replay seq: %+v", again)
	}
	// Replay of the first command also works although later events exist.
	first, err := c.Apply(evs, askCmd("ask1", c.ScopeSeries, callA, "h1", 1))
	if err != nil || first[0].Seq != 1 || !c.Replayed(evs, first) {
		t.Fatalf("first replay: %v %v", first, err)
	}
	// Same ID, different content.
	bad := ans
	bad.Scope = c.Scope{Kind: c.ScopeNone}
	bad.Answer = c.AnswerNo
	if _, err := c.Apply(evs, bad); !errors.Is(err, c.ErrCommandIDReused) {
		t.Fatalf("got %v", err)
	}
	// A fresh command is not a replay.
	fresh, _ := c.Apply(evs, c.Command{ID: "w", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeSeries}, At: at(3), Cause: userCause("u")})
	if c.Replayed(evs, fresh) || c.Replayed(evs, nil) {
		t.Fatal("not a replay")
	}
}

func TestDerive(t *testing.T) {
	if r := c.Derive(nil); r.LastSeq != 0 || r.PendingAsk != nil {
		t.Fatalf("%+v", r)
	}
	evs := []c.Event{
		ev(1, c.EventAsked, c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, "", disc("h1"), 1),
		wdCall(2, callA, 2),
	}
	r := c.Derive(evs)
	if r.User != "u" || r.LastSeq != 2 || r.PendingAsk == nil || r.PendingAsk.Seq != 1 || r.LastWithdraw == nil || r.LastAnswer != nil {
		t.Fatalf("%+v", r)
	}
	evs = append(evs, yesSeries(3, "h1", 3))
	r = c.Derive(evs)
	if r.PendingAsk != nil || r.LastAnswer == nil || r.LastAnswer.Seq != 3 {
		t.Fatalf("%+v", r)
	}
	evs = append(evs[:1], superseded(2, "h2", 2))
	if r = c.Derive(evs); r.PendingAsk != nil {
		t.Fatalf("%+v", r)
	}
}
