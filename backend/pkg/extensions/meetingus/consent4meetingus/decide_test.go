package consent4meetingus_test

import (
	"fmt"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

func isConsent(r c.Reason) bool { return r == c.ReasonConsentedSeries || r == c.ReasonConsentedCall }

func TestEffective(t *testing.T) {
	late := at(1000)
	moved := c.Occurrence{ID: callA, Start: startA.Add(2 * time.Hour)}
	tests := []struct {
		name   string
		events []c.Event
		occ    c.Occurrence
		cur    c.Disclosure
		want   c.Reason
		seq    int
	}{
		{"no events", nil, occA, disc("h1"), c.ReasonNoAnswer, 0},
		{"series yes", []c.Event{yesSeries(1, "h1", 1)}, occA, disc("h1"), c.ReasonConsentedSeries, 1},
		{"call yes", []c.Event{yesCall(1, callA, "h1", 1)}, occA, disc("h1"), c.ReasonConsentedCall, 1},
		{"call yes other occurrence", []c.Event{yesCall(1, callB, "h1", 1)}, occA, disc("h1"), c.ReasonNoAnswer, 0},
		{"call no", []c.Event{noCall(1, callA, "h1", 1)}, occA, disc("h1"), c.ReasonRefusedCall, 1},
		{"call no other occurrence", []c.Event{noCall(1, callB, "h1", 1)}, occA, disc("h1"), c.ReasonNoAnswer, 0},
		{"series none", []c.Event{noSeries(1, "h1", 1)}, occA, disc("h1"), c.ReasonRefusedSeries, 1},
		{"call no overrides series yes", []c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 2)}, occA, disc("h1"), c.ReasonRefusedCall, 2},
		{"call no leaves other call on series yes", []c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 2)}, occB, disc("h1"), c.ReasonConsentedSeries, 1},
		{"later series yes does not revive call no", []c.Event{noCall(1, callA, "h1", 1), yesSeries(2, "h1", 2)}, occA, disc("h1"), c.ReasonRefusedCall, 1},
		{"later series yes does not revive call withdrawal", []c.Event{yesSeries(1, "h1", 1), wdCall(2, callA, 2), yesSeries(3, "h1", 3)}, occA, disc("h1"), c.ReasonWithdrawn, 2},
		{"series yes applies to other call after call no", []c.Event{noCall(1, callA, "h1", 1), yesSeries(2, "h1", 2)}, occB, disc("h1"), c.ReasonConsentedSeries, 2},
		{"later call yes revives refused call", []c.Event{noCall(1, callA, "h1", 1), yesSeries(2, "h1", 2), yesCall(3, callA, "h1", 3)}, occA, disc("h1"), c.ReasonConsentedCall, 3},
		{"later call yes revives withdrawn call", []c.Event{wdCall(1, callA, 1), yesCall(2, callA, "h1", 2)}, occA, disc("h1"), c.ReasonConsentedCall, 2},
		{"series withdrawal does not mask call refusal", []c.Event{noCall(1, callA, "h1", 1), wdSeries(2, 2)}, occA, disc("h1"), c.ReasonRefusedCall, 1},
		{"call refusal survives disclosure supersede", []c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 2), superseded(3, discV(2, "h2"), 3)}, occA, discV(2, "h2"), c.ReasonRefusedCall, 2},
		{"call yes after series none", []c.Event{noSeries(1, "h1", 1), yesCall(2, callA, "h1", 2)}, occA, disc("h1"), c.ReasonConsentedCall, 2},
		{"series none after call yes", []c.Event{yesCall(1, callA, "h1", 1), noSeries(2, "h1", 2)}, occA, disc("h1"), c.ReasonRefusedSeries, 2},
		{"withdraw series", []c.Event{yesSeries(1, "h1", 1), wdSeries(2, 2)}, occA, disc("h1"), c.ReasonWithdrawn, 2},
		{"withdraw series kills call yes", []c.Event{yesCall(1, callA, "h1", 1), wdSeries(2, 2)}, occA, disc("h1"), c.ReasonWithdrawn, 2},
		{"withdraw call", []c.Event{yesSeries(1, "h1", 1), wdCall(2, callA, 2)}, occA, disc("h1"), c.ReasonWithdrawn, 2},
		{"withdraw call keeps other call", []c.Event{yesSeries(1, "h1", 1), wdCall(2, callA, 2)}, occB, disc("h1"), c.ReasonConsentedSeries, 1},
		{"withdraw without consent", []c.Event{wdSeries(1, 1)}, occA, disc("h1"), c.ReasonWithdrawn, 1},
		{"re-consent after series withdraw", []c.Event{yesSeries(1, "h1", 1), wdSeries(2, 2), yesSeries(3, "h1", 3)}, occA, disc("h1"), c.ReasonConsentedSeries, 3},
		// disclosure: version AND hash AND kind
		{"stale hash", []c.Event{yesSeries(1, "h1", 1)}, occA, disc("h2"), c.ReasonStaleDisclosure, 1},
		{"stale version same hash", []c.Event{yesSeries(1, "h1", 1)}, occA, discV(7, "h1"), c.ReasonStaleDisclosure, 1},
		{"stale call hash", []c.Event{yesCall(1, callA, "h1", 1)}, occA, disc("h2"), c.ReasonStaleDisclosure, 1},
		{"stale kind", []c.Event{yesSeries(1, "h1", 1)}, occA, c.Disclosure{Version: 1, Hash: "h1", Kind: c.KindOneToOne}, c.ReasonStaleDisclosure, 1},
		{"empty current hash", []c.Event{yesSeries(1, "", 1)}, occA, c.Disclosure{Version: 1, Kind: c.KindGroup}, c.ReasonInvalidStream, 0},
		{"zero current version", []c.Event{yesSeries(1, "h1", 1)}, occA, c.Disclosure{Hash: "h1", Kind: c.KindGroup}, c.ReasonStaleDisclosure, 1},
		{"A to B to A without superseded never revives", []c.Event{yesSeries(1, "hA", 1)}, occA, discV(3, "hA"), c.ReasonStaleDisclosure, 1},
		{"superseded does not revive on revert", []c.Event{yesSeries(1, "hA", 1), superseded(2, discV(2, "hB"), 2)}, occA, discV(1, "hA"), c.ReasonStaleDisclosure, 1},
		{"any later supersede lapses a yes (round 2: fail closed)", []c.Event{yesSeries(1, "h1", 1), superseded(2, disc("h1"), 2)}, occA, disc("h1"), c.ReasonStaleDisclosure, 1},
		{"re-ask under new version", []c.Event{yesSeries(1, "h1", 1), superseded(2, discV(2, "h2"), 2), ev(3, c.EventAnswered, c.Scope{Kind: c.ScopeSeries}, c.AnswerYes, discV(2, "h2"), 3)}, occA, discV(2, "h2"), c.ReasonConsentedSeries, 3},
		{"refusal survives disclosure change", []c.Event{noCall(1, callA, "h1", 1)}, occA, discV(9, "h9"), c.ReasonRefusedCall, 1},
		{"refusal stands until answer", []c.Event{noSeries(1, "h1", 1), superseded(2, discV(2, "h2"), 2)}, occA, discV(2, "h2"), c.ReasonRefusedSeries, 1},
		{"superseded with no consent", []c.Event{superseded(1, disc("h2"), 1)}, occA, disc("h2"), c.ReasonNoAnswer, 0},
		{"asked only", []c.Event{askSeriesEv(1, callA, "h1", 1)}, occA, disc("h1"), c.ReasonNoAnswer, 0},
		// reschedule
		{"call yes lapses on reschedule", []c.Event{yesCall(1, callA, "h1", 1)}, moved, disc("h1"), c.ReasonStaleDisclosure, 1},
		{"call refusal persists across reschedule", []c.Event{noCall(1, callA, "h1", 1)}, moved, disc("h1"), c.ReasonRefusedCall, 1},
		{"call withdrawal persists across reschedule", []c.Event{wdCall(1, callA, 1)}, moved, disc("h1"), c.ReasonWithdrawn, 1},
		{"series yes survives reschedule", []c.Event{yesSeries(1, "h1", 1)}, moved, disc("h1"), c.ReasonConsentedSeries, 1},
		{"lapsed call yes does not unblock a refusal", []c.Event{noCall(1, callA, "h1", 1), yesCall(2, callA, "h1", 2)}, moved, disc("h1"), c.ReasonStaleDisclosure, 2},
		{"a lapsed call yes does not uncover a series yes (round 2 M2)", []c.Event{yesSeries(1, "h1", 1), yesCall(2, callA, "h1", 2)}, moved, disc("h1"),
			c.ReasonStaleDisclosure, 2},
		{"a later series yes decides over an older call yes", []c.Event{yesCall(1, callA, "h1", 1), yesSeries(2, "h1", 2)}, moved, disc("h1"),
			c.ReasonConsentedSeries, 2},
		// invalid requests
		{"empty occurrence id", []c.Event{yesSeries(1, "h1", 1)}, c.Occurrence{Start: startA}, disc("h1"), c.ReasonInvalidRequest, 0},
		{"zero occurrence start", []c.Event{yesSeries(1, "h1", 1)}, c.Occurrence{ID: callA}, disc("h1"), c.ReasonInvalidRequest, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := c.Effective(tt.events, tt.occ, tt.cur, late)
			if got.Reason != tt.want || got.Consented != isConsent(tt.want) || got.Seq != tt.seq {
				t.Fatalf("got %+v want %s seq %d", got, tt.want, tt.seq)
			}
		})
	}
}

func TestEffective_AtLimitsOnlyYes(t *testing.T) {
	yes := []c.Event{yesSeries(1, "h1", 10), wdSeries(2, 20)}
	if d := c.Effective(yes[:1], occA, disc("h1"), at(9)); d.Reason != c.ReasonNoAnswer {
		t.Errorf("series yes after at must not count: %+v", d)
	}
	if d := c.Effective(yes, occA, disc("h1"), at(10)); d.Reason != c.ReasonWithdrawn {
		t.Errorf("stored withdrawal (dated after at) must count: %+v", d)
	}
	if d := c.Effective(yes[:1], occA, disc("h1"), at(10)); !d.Consented {
		t.Errorf("yes at the instant counts: %+v", d)
	}
	call := []c.Event{yesCall(1, callA, "h1", 10)}
	if d := c.Effective(call, occA, disc("h1"), at(9)); d.Consented {
		t.Errorf("call yes after at must not count: %+v", d)
	}
	// A yes dated after at must not clear an earlier call refusal.
	both := []c.Event{noCall(1, callA, "h1", 1), yesCall(2, callA, "h1", 30)}
	if d := c.Effective(both, occA, disc("h1"), at(20)); d.Consented || d.Reason != c.ReasonNoAnswer {
		t.Errorf("%+v", d)
	}
	// A refusal and a supersede dated after at still count.
	if d := c.Effective([]c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 50)}, occA, disc("h1"), at(10)); d.Reason != c.ReasonRefusedCall {
		t.Errorf("%+v", d)
	}
	if d := c.Effective([]c.Event{yesSeries(1, "h1", 1), superseded(2, discV(2, "h2"), 50)}, occA, disc("h1"), at(10)); d.Reason != c.ReasonStaleDisclosure {
		t.Errorf("%+v", d)
	}
}

// corrupt returns bad events to append after [ask, series yes] (probes P1, P4, P5 and more).
func corruptions() map[string]func(e c.Event) c.Event {
	return map[string]func(e c.Event) c.Event{
		"foreign user":           func(e c.Event) c.Event { e.User = "alice"; return e },
		"unknown type":           func(e c.Event) c.Event { e.Type = "revoked"; return e },
		"empty type":             func(e c.Event) c.Event { e.Type = ""; return e },
		"zero At":                func(e c.Event) c.Event { e.At = time.Time{}; return e },
		"zero ClaimedAt":         func(e c.Event) c.Event { e.ClaimedAt = time.Time{}; return e },
		"other purpose":          func(e c.Event) c.Event { e.Purpose = "audience"; return e },
		"empty purpose":          func(e c.Event) c.Event { e.Purpose = ""; return e },
		"bad command id charset": func(e c.Event) c.Event { e.CommandID = "free text here"; return e },
		"empty command id":       func(e c.Event) c.Event { e.CommandID = ""; return e },
		"long command id":        func(e c.Event) c.Event { e.CommandID = string(make([]byte, 65)); return e },
	}
}

func TestEffective_FailsClosedOnInvalidStreams(t *testing.T) {
	good := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2)}
	if !c.Effective(good, occA, disc("h1"), at(100)).Consented {
		t.Fatal("base stream must consent")
	}
	badTail := map[string]c.Event{
		"withdrawn empty scope":     func() c.Event { e := wdSeries(3, 3); e.Scope = c.Scope{}; return e }(),
		"withdrawn scope none":      func() c.Event { e := wdSeries(3, 3); e.Scope = c.Scope{Kind: c.ScopeNone}; return e }(),
		"withdrawn series with occ": func() c.Event { e := wdSeries(3, 3); e.Scope.Occurrence = callA; return e }(),
		"withdrawn call no occ":     func() c.Event { e := wdCall(3, callA, 3); e.Scope.Occurrence = ""; return e }(),
		"withdrawn by mallory":      func() c.Event { e := wdSeries(3, 3); e.Cause = userCause("mallory"); return e }(),
		"withdrawn system other code": func() c.Event {
			e := wdSeries(3, 3)
			e.Cause = c.Cause{Kind: c.CauseSystem, Code: "moderator_request"}
			return e
		}(),
		"answered no empty scope":  func() c.Event { e := noSeries(3, "h1", 3); e.Scope = c.Scope{}; return e }(),
		"answered series no":       func() c.Event { e := noSeries(3, "h1", 3); e.Scope = c.Scope{Kind: c.ScopeSeries}; return e }(),
		"answered none yes":        func() c.Event { e := noSeries(3, "h1", 3); e.Answer = c.AnswerYes; return e }(),
		"answered none with occ":   func() c.Event { e := noSeries(3, "h1", 3); e.Scope.Occurrence = callA; return e }(),
		"answered call no occ":     func() c.Event { e := noCall(3, callA, "h1", 3); e.Scope.Occurrence = ""; return e }(),
		"answered unknown answer":  func() c.Event { e := noCall(3, callA, "h1", 3); e.Answer = "maybe"; return e }(),
		"answered unknown scope":   func() c.Event { e := noCall(3, callA, "h1", 3); e.Scope.Kind = "q"; return e }(),
		"answered by other":        func() c.Event { e := noCall(3, callA, "h1", 3); e.Cause = userCause("boss"); return e }(),
		"series yes no disclosure": func() c.Event { e := yesSeries(3, "h1", 3); e.Disclosure = c.Disclosure{}; return e }(),
		"call yes no start":        func() c.Event { e := yesCall(3, callA, "h1", 3); e.OccurrenceStart = time.Time{}; return e }(),
		"call yes no disclosure":   func() c.Event { e := yesCall(3, callA, "h1", 3); e.Disclosure = c.Disclosure{}; return e }(),
		"asked bad scope":          func() c.Event { e := askSeriesEv(3, callA, "h1", 3); e.Scope.Kind = c.ScopeNone; return e }(),
		"asked no occ":             func() c.Event { e := askSeriesEv(3, callA, "h1", 3); e.Scope.Occurrence = ""; return e }(),
		"asked no start":           func() c.Event { e := askSeriesEv(3, callA, "h1", 3); e.OccurrenceStart = time.Time{}; return e }(),
		"asked no disclosure":      func() c.Event { e := askSeriesEv(3, callA, "h1", 3); e.Disclosure = c.Disclosure{}; return e }(),
		"asked bad cause":          func() c.Event { e := askSeriesEv(3, callA, "h1", 3); e.Cause = c.Cause{Kind: c.CauseUser}; return e }(),
		"asked system with code":   func() c.Event { e := askSeriesEv(3, callA, "h1", 3); e.Cause.Code = "x"; return e }(),
		"superseded no disclosure": func() c.Event { e := superseded(3, c.Disclosure{}, 3); return e }(),
		"superseded bad cause":     func() c.Event { e := superseded(3, disc("h2"), 3); e.Cause = userCause("u"); return e }(),
	}
	for name, bad := range badTail {
		t.Run(name, func(t *testing.T) {
			evs := append(append([]c.Event{}, good...), bad)
			d := c.Effective(evs, occA, disc("h1"), at(100))
			if d.Consented || d.Reason != c.ReasonInvalidStream {
				t.Fatalf("got %+v", d)
			}
			ok, n := c.MayRecord([]c.UserID{"u"}, map[c.UserID][]c.Event{"u": evs}, occA, disc("h1"), at(100))
			if ok || n != 1 {
				t.Fatalf("MayRecord %v %d", ok, n)
			}
		})
	}
	for name, mut := range corruptions() {
		for i := range good {
			t.Run(fmt.Sprintf("%s at %d", name, i), func(t *testing.T) {
				evs := append([]c.Event{}, good...)
				evs[i] = mut(evs[i])
				if d := c.Effective(evs, occA, disc("h1"), at(100)); d.Consented {
					t.Fatalf("got %+v", d)
				}
			})
		}
	}
}

func TestEffective_StreamStructure(t *testing.T) {
	good := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2)}
	tests := []struct {
		name string
		evs  []c.Event
		want bool
	}{
		{"reordered stream is sorted", []c.Event{good[1], good[0]}, true},
		{"duplicate seq", []c.Event{good[0], good[1], good[1]}, false},
		{"gap", []c.Event{good[0], yesSeries(3, "h1", 2)}, false},
		{"starts at 2", []c.Event{good[1]}, false},
		{"starts at 0", []c.Event{yesSeries(0, "h1", 2)}, false},
		{"mixed users", []c.Event{good[0], func() c.Event { e := good[1]; e.User = "x"; return e }()}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.Effective(tt.evs, occA, disc("h1"), at(100)).Consented; got != tt.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

// P1: Load in lexicographic doc-id order ("1","10","2",...) must not revive
// withdrawn consent, and a fresh withdrawal must still be recordable.
func TestRegression_P1_LexicographicOrder(t *testing.T) {
	evs := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2)}
	for i := 3; i <= 9; i++ {
		evs = append(evs, askSeriesEv(i, callA, "h1", i))
	}
	evs = append(evs, wdSeries(10, 10))
	lex := []c.Event{evs[0], evs[9]}
	lex = append(lex, evs[1:9]...)
	if ok, _ := c.MayRecord([]c.UserID{"u"}, map[c.UserID][]c.Event{"u": lex}, occA, disc("h1"), at(100)); ok {
		t.Fatal("lexicographic order revived consent")
	}
	out, err := c.Apply(lex, wdCmd("w11", c.Scope{Kind: c.ScopeSeries}, 11))
	if err != nil || out[0].Seq != 11 {
		t.Fatalf("withdrawal on lexicographically loaded stream: %v %v", out, err)
	}
}

// P2: a stored withdrawal dated after `at` still blocks.
func TestRegression_P2_WithdrawalAfterAt(t *testing.T) {
	evs := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2), wdSeries(3, 12)}
	if ok, _ := c.MayRecord([]c.UserID{"u"}, map[c.UserID][]c.Event{"u": evs}, occA, disc("h1"), at(10)); ok {
		t.Fatal("withdrawal ignored")
	}
}

// P4: someone else's stream under the user's key.
func TestRegression_P4_ForeignStream(t *testing.T) {
	alice := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2)}
	for i := range alice {
		alice[i].User = "alice"
		if alice[i].Type == c.EventAnswered {
			alice[i].Cause = userCause("alice")
		}
	}
	if ok, _ := c.MayRecord([]c.UserID{"bob"}, map[c.UserID][]c.Event{"bob": alice}, occA, disc("h1"), at(100)); ok {
		t.Fatal("foreign stream accepted under another key")
	}
	if ok, _ := c.MayRecord([]c.UserID{"alice"}, map[c.UserID][]c.Event{"alice": alice}, occA, disc("h1"), at(100)); !ok {
		t.Fatal("alice's own stream must work")
	}
}

// P6: an empty or rescheduled occurrence never lets a call-level refusal be ignored.
func TestRegression_P6_EmptyAndRescheduledOccurrence(t *testing.T) {
	evs := []c.Event{askSeriesEv(1, callA, "h1", 1), yesSeries(2, "h1", 2), wdCall(3, callA, 3)}
	per := map[c.UserID][]c.Event{"u": evs}
	pop := []c.UserID{"u"}
	if ok, _ := c.MayRecord(pop, per, occA, disc("h1"), at(100)); ok {
		t.Fatal("refused call recordable")
	}
	if ok, n := c.MayRecord(pop, per, c.Occurrence{Start: startA}, disc("h1"), at(100)); ok || n != 1 {
		t.Fatal("empty occurrence recordable")
	}
	if ok, _ := c.MayRecord(pop, per, c.Occurrence{ID: callA, Start: startA.Add(time.Hour)}, disc("h1"), at(100)); ok {
		t.Fatal("rescheduled refused call recordable")
	}
	// An empty id in the population with an invalid occurrence is blocked too.
	if ok, _ := c.MayRecord([]c.UserID{""}, per, c.Occurrence{}, disc("h1"), at(100)); ok {
		t.Fatal("empty user and occurrence")
	}
}

// P7: A -> B -> A without superseded events never revives consent.
func TestRegression_P7_RevertWithoutSuperseded(t *testing.T) {
	evs := []c.Event{askSeriesEv(1, callA, "hA", 1), yesSeries(2, "hA", 2)}
	per := map[c.UserID][]c.Event{"u": evs}
	pop := []c.UserID{"u"}
	if ok, _ := c.MayRecord(pop, per, occA, discV(2, "hB"), at(100)); ok {
		t.Fatal("B")
	}
	if ok, _ := c.MayRecord(pop, per, occA, discV(3, "hA"), at(200)); ok {
		t.Fatal("revert to A's content revived v1 consent")
	}
	if ok, _ := c.MayRecord(pop, per, occA, discV(7, "hA"), at(200)); ok {
		t.Fatal("same hash, other version")
	}
	if ok, _ := c.MayRecord(pop, per, occA, discV(1, "hA"), at(200)); !ok {
		t.Fatal("unchanged disclosure must consent")
	}
}

func TestMayRecord(t *testing.T) {
	d := disc("h1")
	per := map[c.UserID][]c.Event{
		"a": forUser("a", yesSeries(1, "h1", 1)),
		"b": forUser("b", yesCall(1, callA, "h1", 1)),
		"c": forUser("c", noCall(1, callA, "h1", 1)),
		"d": forUser("d", yesSeries(1, "h0", 1)),
		"e": forUser("e", wdSeries(1, 1)),
		"f": forUser("f", noSeries(1, "h1", 1)),
		"g": forUser("g", yesSeries(2, "h1", 1)), // gap: invalid
	}
	tests := []struct {
		name  string
		pop   []c.UserID
		ok    bool
		block []c.Blocking
	}{
		{"nil population", nil, false, nil},
		{"empty population", []c.UserID{}, false, nil},
		{"all consent", []c.UserID{"a", "b"}, true, nil},
		{"duplicates counted once", []c.UserID{"a", "a", "b", "b"}, true, nil},
		{"unknown user", []c.UserID{"a", "zz"}, false, []c.Blocking{{User: "zz", Reason: c.ReasonNoAnswer}}},
		{"empty id", []c.UserID{"a", ""}, false, []c.Blocking{{User: "", Reason: c.ReasonNoAnswer}}},
		{"invalid stream", []c.UserID{"g"}, false, []c.Blocking{{User: "g", Reason: c.ReasonInvalidStream}}},
		{"all reasons sorted", []c.UserID{"f", "e", "d", "c", "a", "c"}, false, []c.Blocking{
			{User: "c", Reason: c.ReasonRefusedCall}, {User: "d", Reason: c.ReasonStaleDisclosure}, {User: "e", Reason: c.ReasonWithdrawn}, {User: "f", Reason: c.ReasonRefusedSeries}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, n := c.MayRecord(tt.pop, per, occA, d, at(5))
			if ok != tt.ok || n != len(tt.block) {
				t.Fatalf("got %v %d", ok, n)
			}
			detail := c.BlockingDetail(tt.pop, per, occA, d, at(5))
			if len(detail) != len(tt.block) {
				t.Fatalf("detail %v", detail)
			}
			for i := range detail {
				if detail[i] != tt.block[i] {
					t.Fatalf("got %v want %v", detail, tt.block)
				}
			}
		})
	}
	// Empty occurrence: everyone blocks with invalid_request.
	det := c.BlockingDetail([]c.UserID{"a", "b"}, per, c.Occurrence{}, d, at(5))
	if len(det) != 2 || det[0].Reason != c.ReasonInvalidRequest {
		t.Fatalf("%v", det)
	}
	pop := []c.UserID{"b", "a"}
	c.MayRecord(pop, per, occA, d, at(5))
	if pop[0] != "b" {
		t.Error("population mutated")
	}
}
