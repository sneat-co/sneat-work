package consent4meetingus_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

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
			evs := mustApply(t, nil, askCmd("ask1", tt.prompt, callA, "h1", 1))
			if evs[0].Type != c.EventAsked || evs[0].Seq != 1 || evs[0].Purpose != c.PurposeRecording || !evs[0].OccurrenceStart.Equal(startA) {
				t.Fatalf("%+v", evs[0])
			}
			evs = mustApply(t, evs, ansCmd("ans1", tt.ans, tt.answer, "h1", 2))
			if evs[1].Type != c.EventAnswered {
				t.Fatalf("%+v", evs[1])
			}
			if d := c.Effective(evs, occA, disc("h1"), at(3)); d.Reason != tt.reason {
				t.Fatalf("got %+v want %s", d, tt.reason)
			}
		})
	}
}

func TestApply_WithdrawAlwaysAllowed(t *testing.T) {
	evs := mustApply(t, nil, wdCmd("w1", c.Scope{Kind: c.ScopeCall, Occurrence: callA}, 1))
	if evs[0].Type != c.EventWithdrawn || evs[0].Disclosure != (c.Disclosure{}) {
		t.Fatal(evs[0])
	}
	// The system may withdraw on membership end, with the fixed code only.
	wd2 := c.Command{ID: "w2", Type: c.CmdWithdraw, User: "u", Scope: c.Scope{Kind: c.ScopeSeries}, At: at(2),
		Cause: c.Cause{Kind: c.CauseSystem, Code: c.CodeMembershipEnded}}
	evs = mustApply(t, evs, wd2)
	if d := c.Effective(evs, occB, disc("h1"), at(3)); d.Reason != c.ReasonWithdrawn {
		t.Fatal(d)
	}
}

func TestApply_BlockingNeverRefusedForTechnicalReasons(t *testing.T) {
	series := c.Scope{Kind: c.ScopeSeries}
	// stream: ask X(series prompt), series yes, ask X(call), ask Y(call), all with clocks ahead.
	base := mustApply(t, nil, askCmd("a1", c.ScopeSeries, callA, "h1", 1))
	base = mustApply(t, base, ansCmd("y1", series, c.AnswerYes, "h1", 2))
	base = mustApply(t, base, askCmd("ax", c.ScopeCall, callA, "h1", 20)) // instance clock +10min
	base = mustApply(t, base, askCmd("ay", c.ScopeCall, callB, "h1", 21))

	// P3: clock skew. Withdrawal claimed at 10 < previous 21.
	out, err := c.Apply(base, wdCmd("w1", series, 10))
	if err != nil || !out[0].At.Equal(at(21)) || !out[0].ClaimedAt.Equal(at(10)) {
		t.Fatalf("clamp: %+v %v", out, err)
	}
	// P10: "no" for X while Y is the pending ask, with older clock.
	no := ansCmd("nx", c.Scope{Kind: c.ScopeCall, Occurrence: callA}, c.AnswerNo, "h1", 5)
	withNo := mustApply(t, base, no)
	if d := c.Effective(withNo, occA, disc("h1"), at(100)); d.Consented || d.Reason != c.ReasonRefusedCall {
		t.Fatalf("lost no: %+v", d)
	}
	if !withNo[len(withNo)-1].At.Equal(at(21)) {
		t.Fatalf("no not clamped: %+v", withNo[len(withNo)-1])
	}
	// "No" with no ask at all, with another disclosure, and with another occurrence than asked.
	for name, cmd := range map[string]c.Command{
		"no ask":           ansCmd("n1", c.Scope{Kind: c.ScopeCall, Occurrence: callA}, c.AnswerNo, "h1", 5),
		"other disclosure": ansCmd("n2", c.Scope{Kind: c.ScopeCall, Occurrence: callA}, c.AnswerNo, "zzz", 5),
		"no disclosure": func() c.Command {
			m := ansCmd("n3", c.Scope{Kind: c.ScopeCall, Occurrence: callA}, c.AnswerNo, "", 5)
			m.Disclosure = c.Disclosure{}
			return m
		}(),
	} {
		var stream []c.Event
		if name != "no ask" {
			stream = base
		}
		got := mustApply(t, stream, cmd)
		if d := c.Effective(got, occA, disc("h1"), at(100)); d.Consented {
			t.Fatalf("%s: %+v", name, d)
		}
	}
	// A series prompt "no" is recordable; series+no and call+no without occurrence widen to scope none.
	for _, s := range []c.Scope{{Kind: c.ScopeNone}, {Kind: c.ScopeSeries}, {Kind: c.ScopeCall}, {Kind: "weird"}, {}} {
		got := mustApply(t, base, ansCmd("n5", s, c.AnswerNo, "h1", 5))
		last := got[len(got)-1]
		if last.Scope != (c.Scope{Kind: c.ScopeNone}) {
			t.Fatalf("scope %v widened to %v", s, last.Scope)
		}
		if d := c.Effective(got, occB, disc("h1"), at(100)); d.Consented {
			t.Fatalf("scope %v: %+v", s, d)
		}
	}
	// Malformed withdrawal scopes widen to a series withdrawal.
	for _, s := range []c.Scope{{Kind: c.ScopeNone}, {Kind: c.ScopeCall}, {Kind: "weird"}, {}, {Kind: c.ScopeSeries, Occurrence: callA}} {
		got := mustApply(t, base, wdCmd("w9", s, 5))
		if last := got[len(got)-1]; last.Scope != (c.Scope{Kind: c.ScopeSeries}) {
			t.Fatalf("scope %v widened to %v", s, last.Scope)
		}
	}
}

// P8: a retried withdrawal gets a new server stamp and must be a replay.
func TestApply_ReplayComparesMeaningNotTime(t *testing.T) {
	series := c.Scope{Kind: c.ScopeSeries}
	evs := mustApply(t, nil, askCmd("ask1", c.ScopeSeries, callA, "h1", 1))
	ans := ansCmd("ans1", series, c.AnswerYes, "h1", 2)
	evs = mustApply(t, evs, ans)
	evs = mustApply(t, evs, wdCmd("w1", series, 3))
	for _, cmd := range []c.Command{wdCmd("w1", series, 4), wdCmd("w1", series, 0+1)} {
		again, err := c.Apply(evs, cmd)
		if err != nil || again[0].Seq != 3 || !c.Replayed(evs, again) {
			t.Fatalf("retry with new At: %v %v", again, err)
		}
	}
	// Other zone, later instant, for the yes: still a replay returning seq 2.
	ans.At = at(50).In(time.FixedZone("x", 3600))
	again, err := c.Apply(evs, ans)
	if err != nil || again[0].Seq != 2 || !c.Replayed(evs, again) {
		t.Fatalf("yes replay: %v %v", again, err)
	}
	if _, err := c.Apply(evs, askCmd("ask1", c.ScopeSeries, callA, "h1", 9)); err != nil {
		t.Fatalf("first replay: %v", err)
	}
	// Same id, different meaning.
	bad := ans
	bad.Scope, bad.Answer = c.Scope{Kind: c.ScopeNone}, c.AnswerNo
	if _, err := c.Apply(evs, bad); !errors.Is(err, c.ErrCommandIDReused) {
		t.Fatalf("got %v", err)
	}
	fresh, _ := c.Apply(evs, wdCmd("w2", series, 5))
	if c.Replayed(evs, fresh) || c.Replayed(evs, nil) {
		t.Fatal("not a replay")
	}
}

func TestApply_Supersede(t *testing.T) {
	evs := mustApply(t, nil, askCmd("ask1", c.ScopeSeries, callA, "h1", 1))
	sup := c.Command{ID: "s1", Type: c.CmdSupersede, User: "u", Disclosure: discV(2, "h2"), At: at(2), Cause: c.Cause{Kind: c.CauseDisclosureChange},
		Scope: c.Scope{Kind: c.ScopeSeries}, Answer: c.AnswerYes}
	evs = mustApply(t, evs, sup)
	if evs[1].Type != c.EventSuperseded || evs[1].Scope != (c.Scope{}) || evs[1].Answer != "" {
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
	askSeries := []c.Event{askSeriesEv(1, callA, "h1", 1)}
	askCall := []c.Event{ev(1, c.EventAsked, callAS, "", disc("h1"), 1)}
	answered := []c.Event{askSeries[0], yesSeries(2, "h1", 2)}
	sys := c.Cause{Kind: c.CauseSystem}
	tests := []struct {
		name string
		evs  []c.Event
		cmd  c.Command
		want error
	}{
		{"sequence gap", []c.Event{askSeries[0], yesSeries(3, "h1", 2)}, ansCmd("x", series, c.AnswerYes, "h1", 3), c.ErrSequenceGap},
		{"duplicate seq", []c.Event{askSeries[0], askSeries[0]}, wdCmd("x", series, 3), c.ErrSequenceGap},
		{"foreign user event", forUser("other", askSeries[0]), wdCmd("x", series, 3), c.ErrUserMismatch},
		{"malformed event in stream", []c.Event{func() c.Event { e := askSeries[0]; e.Type = "zap"; return e }()}, wdCmd("x", series, 3), c.ErrInvalidStream},
		{"no command id", nil, c.Command{Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: userCause("u")}, c.ErrInvalidCommand},
		{"command id with spaces", nil, wdCmd("free text", series, 1), c.ErrInvalidCommand},
		{"command id too long", nil, wdCmd(strings.Repeat("a", 65), series, 1), c.ErrInvalidCommand},
		{"no user", nil, c.Command{ID: "x", Type: c.CmdWithdraw, Scope: series, At: at(1), Cause: sys}, c.ErrInvalidCommand},
		{"zero time", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, Cause: userCause("u")}, c.ErrInvalidCommand},
		{"unknown type", nil, c.Command{ID: "x", Type: "zap", User: "u", At: at(1), Cause: userCause("u")}, c.ErrInvalidCommand},
		{"answer unknown value", askSeries, ansCmd("x", series, "maybe", "h1", 2), c.ErrInvalidAnswer},
		{"unknown cause", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: c.Cause{Kind: "?"}}, c.ErrCauseInvalid},
		{"user cause without by", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: c.Cause{Kind: c.CauseUser}}, c.ErrCauseInvalid},
		{"withdraw by mallory", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: userCause("mallory")}, c.ErrCauseInvalid},
		{"withdraw by moderator system code", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: c.Cause{Kind: c.CauseSystem, Code: "moderator"}}, c.ErrCauseInvalid},
		{"withdraw by system without code", nil, c.Command{ID: "x", Type: c.CmdWithdraw, User: "u", Scope: series, At: at(1), Cause: sys}, c.ErrCauseInvalid},
		{"no by someone else", askSeries, func() c.Command { m := ansCmd("x", callAS, c.AnswerNo, "h1", 2); m.Cause = userCause("boss"); return m }(), c.ErrCauseInvalid},
		{"yes by someone else", askSeries, func() c.Command {
			m := ansCmd("x", series, c.AnswerYes, "h1", 2)
			m.Cause = userCause("boss")
			return m
		}(), c.ErrCauseInvalid},
		{"yes by system", askSeries, func() c.Command { m := ansCmd("x", series, c.AnswerYes, "h1", 2); m.Cause = sys; return m }(), c.ErrCauseInvalid},
		{"ask by user without by", nil, func() c.Command {
			m := askCmd("x", c.ScopeSeries, callA, "h1", 1)
			m.Cause = c.Cause{Kind: c.CauseUser}
			return m
		}(), c.ErrCauseInvalid},
		{"supersede wrong cause", nil, c.Command{ID: "x", Type: c.CmdSupersede, User: "u", Disclosure: disc("h2"), At: at(1), Cause: sys}, c.ErrCauseInvalid},
		{"ask none scope", nil, askCmd("x", c.ScopeNone, callA, "h1", 1), c.ErrInvalidScope},
		{"ask without occurrence", nil, askCmd("x", c.ScopeSeries, "", "h1", 1), c.ErrInvalidScope},
		{"ask without start", nil, func() c.Command {
			m := askCmd("x", c.ScopeSeries, callA, "h1", 1)
			m.OccurrenceStart = time.Time{}
			return m
		}(), c.ErrInvalidScope},
		{"ask bad disclosure hash", nil, askCmd("x", c.ScopeSeries, callA, "", 1), c.ErrInvalidDisclosure},
		{"ask bad disclosure version", nil, func() c.Command { m := askCmd("x", c.ScopeSeries, callA, "h", 1); m.Disclosure.Version = 0; return m }(), c.ErrInvalidDisclosure},
		{"ask bad disclosure kind", nil, func() c.Command { m := askCmd("x", c.ScopeSeries, callA, "h", 1); m.Disclosure.Kind = ""; return m }(), c.ErrInvalidDisclosure},
		{"yes without ask", nil, ansCmd("x", series, c.AnswerYes, "h1", 1), c.ErrNoPendingAsk},
		{"yes after answered", answered, ansCmd("x", series, c.AnswerYes, "h1", 3), c.ErrNoPendingAsk},
		{"yes other disclosure", askSeries, ansCmd("x", series, c.AnswerYes, "h2", 2), c.ErrDisclosureMismatch},
		{"yes other version", askSeries, func() c.Command { m := ansCmd("x", series, c.AnswerYes, "h1", 2); m.Disclosure.Version = 2; return m }(), c.ErrDisclosureMismatch},
		{"series yes with occurrence", askSeries, ansCmd("x", c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, c.AnswerYes, "h1", 2), c.ErrInvalidScope},
		{"none yes", askSeries, ansCmd("x", c.Scope{Kind: c.ScopeNone}, c.AnswerYes, "h1", 2), c.ErrInvalidAnswer},
		{"call yes without occurrence", askCall, ansCmd("x", c.Scope{Kind: c.ScopeCall}, c.AnswerYes, "h1", 2), c.ErrInvalidScope},
		{"unknown scope yes", askCall, ansCmd("x", c.Scope{Kind: "q"}, c.AnswerYes, "h1", 2), c.ErrInvalidScope},
		{"other occurrence than asked (call prompt)", askCall, ansCmd("x", callBS, c.AnswerYes, "h1", 2), c.ErrOccurrenceMismatch},
		{"other occurrence than asked (series prompt)", askSeries, ansCmd("x", callBS, c.AnswerYes, "h1", 2), c.ErrOccurrenceMismatch},
		{"rescheduled between ask and yes", askSeries, func() c.Command {
			m := ansCmd("x", callAS, c.AnswerYes, "h1", 2)
			m.OccurrenceStart = startA.Add(time.Hour)
			return m
		}(), c.ErrOccurrenceMismatch},
		{"series yes to call prompt", askCall, ansCmd("x", series, c.AnswerYes, "h1", 2), c.ErrScopeNotOffered},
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

func TestApply_YesClearsSeriesStart(t *testing.T) {
	evs := mustApply(t, nil, askCmd("a", c.ScopeSeries, callA, "h1", 1))
	cmd := ansCmd("y", c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, "h1", 2)
	cmd.OccurrenceStart = startA
	evs = mustApply(t, evs, cmd)
	if !evs[1].OccurrenceStart.IsZero() {
		t.Fatalf("series yes kept a start: %+v", evs[1])
	}
}

func TestCommandBlocking(t *testing.T) {
	if !wdCmd("a", c.Scope{}, 1).Blocking() || !ansCmd("a", c.Scope{}, c.AnswerNo, "h", 1).Blocking() {
		t.Error("withdraw and no are blocking")
	}
	if ansCmd("a", c.Scope{}, c.AnswerYes, "h", 1).Blocking() || askCmd("a", c.ScopeSeries, callA, "h", 1).Blocking() {
		t.Error("yes and ask are not blocking")
	}
}

func TestDerive(t *testing.T) {
	if r := c.Derive(nil); r.LastSeq != 0 || r.PendingAsk != nil {
		t.Fatalf("%+v", r)
	}
	evs := []c.Event{askSeriesEv(1, callA, "h1", 1), wdCall(2, callA, 2)}
	r := c.Derive(evs)
	if r.User != "u" || r.LastSeq != 2 || r.PendingAsk == nil || r.PendingAsk.Seq != 1 || r.LastWithdraw == nil || r.LastAnswer != nil {
		t.Fatalf("%+v", r)
	}
	evs = append(evs, yesSeries(3, "h1", 3))
	r = c.Derive(evs)
	if r.PendingAsk != nil || r.LastAnswer == nil || r.LastAnswer.Seq != 3 {
		t.Fatalf("%+v", r)
	}
	evs = append(evs[:1], superseded(2, disc("h2"), 2))
	if r = c.Derive(evs); r.PendingAsk != nil {
		t.Fatalf("%+v", r)
	}
}
