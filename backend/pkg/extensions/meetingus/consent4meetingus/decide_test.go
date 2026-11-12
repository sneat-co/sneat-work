package consent4meetingus_test

import (
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
)

func TestEffective(t *testing.T) {
	late := at(1000)
	tests := []struct {
		name   string
		events []c.Event
		occ    c.OccurrenceID
		cur    c.Disclosure
		want   c.Reason
		seq    int
	}{
		{"no events", nil, callA, disc("h1"), c.ReasonNoAnswer, 0},
		{"series yes", []c.Event{yesSeries(1, "h1", 1)}, callA, disc("h1"), c.ReasonConsentedSeries, 1},
		{"call yes", []c.Event{yesCall(1, callA, "h1", 1)}, callA, disc("h1"), c.ReasonConsentedCall, 1},
		{"call yes other occurrence", []c.Event{yesCall(1, callB, "h1", 1)}, callA, disc("h1"), c.ReasonNoAnswer, 0},
		{"call no", []c.Event{noCall(1, callA, "h1", 1)}, callA, disc("h1"), c.ReasonRefusedCall, 1},
		{"call no other occurrence", []c.Event{noCall(1, callB, "h1", 1)}, callA, disc("h1"), c.ReasonNoAnswer, 0},
		{"series none", []c.Event{noSeries(1, "h1", 1)}, callA, disc("h1"), c.ReasonRefusedSeries, 1},
		{"series answer no event", []c.Event{ev(1, c.EventAnswered, c.Scope{Kind: c.ScopeSeries}, c.AnswerNo, disc("h1"), 1)}, callA, disc("h1"), c.ReasonRefusedSeries, 1},
		{"call no overrides series yes", []c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 2)}, callA, disc("h1"), c.ReasonRefusedCall, 2},
		{"call no leaves other call on series yes", []c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 2)}, callB, disc("h1"), c.ReasonConsentedSeries, 1},
		{"later series yes does not revive call no", []c.Event{noCall(1, callA, "h1", 1), yesSeries(2, "h1", 2)}, callA, disc("h1"), c.ReasonRefusedCall, 1},
		{"later series yes does not revive call withdrawal", []c.Event{yesSeries(1, "h1", 1), wdCall(2, callA, 2), yesSeries(3, "h1", 3)}, callA, disc("h1"), c.ReasonWithdrawn, 2},
		{"series yes still applies to other call after call no", []c.Event{noCall(1, callA, "h1", 1), yesSeries(2, "h1", 2)}, callB, disc("h1"), c.ReasonConsentedSeries, 2},
		{"later call yes revives refused call", []c.Event{noCall(1, callA, "h1", 1), yesSeries(2, "h1", 2), yesCall(3, callA, "h1", 3)}, callA, disc("h1"), c.ReasonConsentedCall, 3},
		{"later call yes revives withdrawn call", []c.Event{wdCall(1, callA, 1), yesCall(2, callA, "h1", 2)}, callA, disc("h1"), c.ReasonConsentedCall, 2},
		{"series withdrawal does not mask call refusal", []c.Event{noCall(1, callA, "h1", 1), wdSeries(2, 2)}, callA, disc("h1"), c.ReasonRefusedCall, 1},
		{"call refusal survives disclosure supersede", []c.Event{yesSeries(1, "h1", 1), noCall(2, callA, "h1", 2), superseded(3, "h2", 3)}, callA, disc("h2"), c.ReasonRefusedCall, 2},
		{"call yes after series none", []c.Event{noSeries(1, "h1", 1), yesCall(2, callA, "h1", 2)}, callA, disc("h1"), c.ReasonConsentedCall, 2},
		{"series none after call yes", []c.Event{yesCall(1, callA, "h1", 1), noSeries(2, "h1", 2)}, callA, disc("h1"), c.ReasonRefusedSeries, 2},
		{"withdraw series", []c.Event{yesSeries(1, "h1", 1), wdSeries(2, 2)}, callA, disc("h1"), c.ReasonWithdrawn, 2},
		{"withdraw series kills call yes", []c.Event{yesCall(1, callA, "h1", 1), wdSeries(2, 2)}, callA, disc("h1"), c.ReasonWithdrawn, 2},
		{"withdraw call", []c.Event{yesSeries(1, "h1", 1), wdCall(2, callA, 2)}, callA, disc("h1"), c.ReasonWithdrawn, 2},
		{"withdraw call keeps other call", []c.Event{yesSeries(1, "h1", 1), wdCall(2, callA, 2)}, callB, disc("h1"), c.ReasonConsentedSeries, 1},
		{"withdraw without consent", []c.Event{wdSeries(1, 1)}, callA, disc("h1"), c.ReasonWithdrawn, 1},
		{"re-consent after withdraw", []c.Event{yesSeries(1, "h1", 1), wdSeries(2, 2), yesSeries(3, "h1", 3)}, callA, disc("h1"), c.ReasonConsentedSeries, 3},
		{"stale hash", []c.Event{yesSeries(1, "h1", 1)}, callA, disc("h2"), c.ReasonStaleDisclosure, 1},
		{"stale call hash", []c.Event{yesCall(1, callA, "h1", 1)}, callA, disc("h2"), c.ReasonStaleDisclosure, 1},
		{"stale kind", []c.Event{yesSeries(1, "h1", 1)}, callA, c.Disclosure{Version: 1, Hash: "h1", Kind: c.KindOneToOne}, c.ReasonStaleDisclosure, 1},
		{"empty current hash", []c.Event{yesSeries(1, "", 1)}, callA, c.Disclosure{Kind: c.KindGroup}, c.ReasonStaleDisclosure, 1},
		{"revert to old hash does not revive", []c.Event{yesSeries(1, "h1", 1), superseded(2, "h2", 2)}, callA, disc("h1"), c.ReasonStaleDisclosure, 1},
		{"superseded same hash keeps consent", []c.Event{yesSeries(1, "h1", 1), superseded(2, "h1", 2)}, callA, disc("h1"), c.ReasonConsentedSeries, 1},
		{"superseded other kind stales", []c.Event{yesSeries(1, "h1", 1), func() c.Event {
			e := superseded(2, "h1", 2)
			e.Disclosure.Kind = c.KindOneToOne
			return e
		}()}, callA, disc("h1"), c.ReasonStaleDisclosure, 1},
		{"re-ask under new hash", []c.Event{yesSeries(1, "h1", 1), superseded(2, "h2", 2), yesSeries(3, "h2", 3)}, callA, disc("h2"), c.ReasonConsentedSeries, 3},
		{"refusal survives disclosure change", []c.Event{noCall(1, callA, "h1", 1)}, callA, disc("h9"), c.ReasonRefusedCall, 1},
		{"superseded with no consent", []c.Event{superseded(1, "h2", 1)}, callA, disc("h2"), c.ReasonNoAnswer, 0},
		{"asked only", []c.Event{ev(1, c.EventAsked, c.Scope{Kind: c.ScopeSeries, Occurrence: callA}, "", disc("h1"), 1)}, callA, disc("h1"), c.ReasonNoAnswer, 0},
		{"unknown scope ignored", []c.Event{ev(1, c.EventAnswered, c.Scope{Kind: "weird"}, c.AnswerYes, disc("h1"), 1)}, callA, disc("h1"), c.ReasonNoAnswer, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := c.Effective(tt.events, tt.occ, tt.cur, late)
			wantOK := tt.want == c.ReasonConsentedSeries || tt.want == c.ReasonConsentedCall
			if got.Reason != tt.want || got.Consented != wantOK || got.Seq != tt.seq {
				t.Fatalf("got %+v want %s seq %d", got, tt.want, tt.seq)
			}
		})
	}
}

func TestEffective_IgnoresEventsAfterAt(t *testing.T) {
	evs := []c.Event{yesSeries(1, "h1", 10), wdSeries(2, 20)}
	if d := c.Effective(evs, callA, disc("h1"), at(9)); d.Reason != c.ReasonNoAnswer {
		t.Errorf("before consent: %+v", d)
	}
	if d := c.Effective(evs, callA, disc("h1"), at(10)); !d.Consented {
		t.Errorf("at consent instant: %+v", d)
	}
	if d := c.Effective(evs, callA, disc("h1"), at(19)); !d.Consented {
		t.Errorf("before withdrawal: %+v", d)
	}
	if d := c.Effective(evs, callA, disc("h1"), at(20)); d.Reason != c.ReasonWithdrawn {
		t.Errorf("at withdrawal: %+v", d)
	}
}

func TestMayRecord(t *testing.T) {
	d := disc("h1")
	per := map[c.UserID][]c.Event{
		"a": {yesSeries(1, "h1", 1)},
		"b": {yesCall(1, callA, "h1", 1)},
		"c": {noCall(1, callA, "h1", 1)},
		"d": {yesSeries(1, "h0", 1)},
		"e": {wdSeries(1, 1)},
		"f": {noSeries(1, "h1", 1)},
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
		{"unknown user", []c.UserID{"a", "zz"}, false, []c.Blocking{{"zz", c.ReasonNoAnswer}}},
		{"empty id", []c.UserID{"a", ""}, false, []c.Blocking{{"", c.ReasonNoAnswer}}},
		{"all reasons sorted", []c.UserID{"f", "e", "d", "c", "a", "c"}, false, []c.Blocking{
			{"c", c.ReasonRefusedCall}, {"d", c.ReasonStaleDisclosure}, {"e", c.ReasonWithdrawn}, {"f", c.ReasonRefusedSeries}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, block := c.MayRecord(tt.pop, per, callA, d, at(5))
			if ok != tt.ok || len(block) != len(tt.block) {
				t.Fatalf("got %v %v", ok, block)
			}
			for i := range block {
				if block[i] != tt.block[i] {
					t.Fatalf("got %v want %v", block, tt.block)
				}
			}
		})
	}
	// Input population is not reordered.
	pop := []c.UserID{"b", "a"}
	c.MayRecord(pop, per, callA, d, at(5))
	if pop[0] != "b" {
		t.Error("population mutated")
	}
}
