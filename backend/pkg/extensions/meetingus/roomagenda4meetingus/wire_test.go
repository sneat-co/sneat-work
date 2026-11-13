package roomagenda4meetingus

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// golden compares v's JSON with testdata/name (UPDATE_GOLDEN=1 rewrites it).
// The UI (sneat-apps PR 3560) mirrors these files.
func golden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := "testdata/" + name
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s changed (regenerate with UPDATE_GOLDEN=1 after a deliberate wire change):\n%s", name, got)
	}
}

// TestWireGoldens pins the room_agenda and room_agenda_adjust bodies (M2).
func TestWireGoldens(t *testing.T) {
	e := started(t) // u1 is master, the first turn runs, a mentor observes
	v := fresh(e, "u1")
	e.clk.Add(250 * time.Millisecond)
	nm, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc, ETag: v.ETag})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "agenda-view-wire.json", struct {
		View                View `json:"view"`
		NotModified         View `json:"notModified"`
		NotFound            View `json:"notFound"`
		ScheduleUnavailable View `json:"scheduleUnavailable"`
		PlanUnavailable     View `json:"planUnavailable"`
	}{v, nm, reasonView(c.ReasonNotFound), reasonView(c.ReasonScheduleUnavailable), reasonView(ReasonPlanUnavailable)})

	applied := e.adjust("u1", KindExtend60)
	stale := e.adjust("u1", KindSkip, func(r *AdjustRequest) { r.BasedOnSlot.Attempt++ })
	refused := e.adjust("u2", KindPause)
	e.applied("u1", KindMasterRelease)
	e.applied("u1", KindMasterSet) // more than 30 s after the first
	e.applied("u1", KindMasterRelease)
	cooldown := e.adjust("u1", KindMasterSet)
	golden(t, "agenda-adjust-wire.json", struct {
		Applied  AdjustWire `json:"applied"`
		Stale    AdjustWire `json:"stale"`
		Refused  AdjustWire `json:"refused"`
		Cooldown AdjustWire `json:"cooldown"`
		PlanDown AdjustWire `json:"planUnavailable"`
	}{applied.Wire(), stale.Wire(), refused.Wire(), cooldown.Wire(), AdjustResult{Outcome: OutcomeRefused, Reason: string(ReasonPlanUnavailable),
		View: reasonView(ReasonPlanUnavailable)}.Wire()})
	if applied.Outcome != OutcomeApplied || stale.Outcome != OutcomeStale || stale.StaleBecause != StaleSpeakerChanged || refused.Reason != "not_master" ||
		cooldown.Reason != ReasonAdjustmentLimit || cooldown.Wire().RetryAfter == nil {
		t.Fatal(applied, stale, refused, cooldown)
	}
}

// TestVocabulary (M2): request kinds, allowed keys and rejected kinds are
// one set of strings.
func TestVocabulary(t *testing.T) {
	kinds := map[string]bool{}
	for k := range coreKinds {
		kinds[string(k)] = true
	}
	kinds[string(KindEarlyEndVote)] = true
	b, _ := json.Marshal(Allowed{})
	var keys map[string]bool
	_ = json.Unmarshal(b, &keys)
	if len(keys) != len(kinds) || len(kinds) != 10 {
		t.Fatal(keys, kinds)
	}
	for k := range keys {
		if !kinds[k] {
			t.Fatal("allowed key is not a request kind:", k)
		}
	}
	for k, core := range coreKinds {
		if w, _ := agenda.WireKind(core); w != string(k) {
			t.Fatal("rejected kind", core, w, k)
		}
	}
	for _, vote := range []string{VoteApprove, VoteDecline} {
		r := AdjustRequest{Kind: KindEarlyEndVote, Vote: vote}
		if w, v := agenda.WireKind(r.core()); w != string(KindEarlyEndVote) || v != vote {
			t.Fatal(w, v)
		}
	}
}
