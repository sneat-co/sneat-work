package agenda4meetingus

import "testing"

// Regression probes from the PR 75 r2 review.

func probePlan() Plan {
	return Plan{LateTurnDuration: dur(100), Slots: []PlanSlot{{ID: "open", Kind: KindOpening, Duration: dur(60)},
		{ID: "tA", Kind: KindTurn, Duration: dur(120), OwnerID: "A"}, {ID: "tC", Kind: KindTurn, Duration: dur(60), OwnerID: "C"},
		{ID: "tB", Kind: KindTurn, Duration: dur(150), OwnerID: "B"}, {ID: "close", Kind: KindClosing, Duration: dur(120)}}}
}

func slotOf(res Result, id string, attempt int) (SlotResult, bool) {
	for _, s := range res.Slots {
		if s.ID == id && s.Attempt == attempt && s.Status != StatusSkipped {
			return s, true
		}
	}
	return SlotResult{}, false
}

// BL1: an evidence wake-up that coincides with a vote wake-up is not lost, so B (connected from 300) speaks.
func TestCoincidingWakesAreAllProcessed(t *testing.T) {
	in := Input{Start: at(0), End: at(1200), Plan: probePlan(), Now: at(700), Connections: map[string][]Interval{
		"A": {{Start: at(-60)}}, "C": {{Start: at(-60)}}, "B": {{Start: at(-60), End: atp(100)}, {Start: at(300)}}},
		Adjustments: []Adjustment{{Seq: 1, Kind: AdjEndEarlyRequest, At: at(280), By: "A"}}}
	res, _ := Compute(in)
	b, ok := slotOf(res, "tB", 2)
	if !ok || !b.Start.Equal(at(300)) || !b.End.Equal(at(450)) || b.Status != StatusDone {
		t.Fatalf("B connected from 300 must speak at 300: %+v", res.Slots)
	}
	if res.EarlyEnds[0].Outcome != EarlyEndLapsed {
		t.Fatalf("%+v", res.EarlyEnds)
	}
	// evidence about an unrelated participant, provider time 400, received only at 650, rewrites nothing.
	in.Connections["X"] = []Interval{{Start: at(400), End: atp(401), StartReceivedAt: atp(650), EndReceivedAt: atp(650)}}
	after, _ := Compute(in)
	for k, s := range keyed(res) {
		l, ok := keyed(after)[k]
		if !ok || !l.Start.Equal(s.Start) || !l.End.Equal(s.End) || l.Status != s.Status {
			t.Fatalf("late evidence about X rewrote %s: %+v -> %+v", k, s, l)
		}
	}
	early := in
	early.Now = at(450)
	r450, _ := Compute(early)
	if r450.Phase != PhaseStructured && r450.Phase != PhaseInformal {
		t.Fatalf("phase %v", r450.Phase)
	}
}

// BL2: during a pause the projected slots are never final and the version never goes down.
func TestPausedProjectionIsNotFinalAndVersionHolds(t *testing.T) {
	in := Input{Start: at(0), End: at(1200), Now: at(600), Plan: Plan{Slots: []PlanSlot{{ID: "open", Kind: KindOpening, Duration: dur(60)},
		{ID: "tA", Kind: KindTurn, Duration: dur(120), OwnerID: "A"}, {ID: "tB", Kind: KindTurn, Duration: dur(120), OwnerID: "B"},
		{ID: "close", Kind: KindClosing, Duration: dur(120)}}, MaxPause: dur(10000)},
		Connections: map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}},
		Adjustments: []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(10), By: "A"}, {Seq: 2, Kind: AdjPause, At: at(100), By: "A"}, {Seq: 3, Kind: AdjResume, At: at(700), By: "A"}}}
	paused, _ := Compute(in)
	for _, s := range paused.Slots {
		if s.Status == StatusPending && (s.Final || s.Provisional) {
			t.Fatalf("projection flagged: %+v", s)
		}
	}
	in.Now = at(800)
	resumed, _ := Compute(in)
	if resumed.Version < paused.Version {
		t.Fatalf("version went backwards: %d then %d", paused.Version, resumed.Version)
	}
	if paused.EffectiveNow != at(100) || resumed.EffectiveNow != at(800) {
		t.Fatalf("effective now %v %v", paused.EffectiveNow, resumed.EffectiveNow)
	}
}

func voteInput(conns map[string][]Interval, adj ...Adjustment) Input {
	return Input{Start: at(0), End: at(1200), Now: at(500), Plan: probePlan(), Connections: conns, Adjustments: adj}
}

// MA1: a newcomer whose join is received within the window must approve; the pass is not final until Grace.
func TestEarlyEndDelayedNewcomerMustApprove(t *testing.T) {
	conns := map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}, "E": {{Start: at(245), StartReceivedAt: atp(262)}}}
	req := Adjustment{Seq: 1, Kind: AdjEndEarlyRequest, At: at(240), By: "A"}
	appr := Adjustment{Seq: 2, Kind: AdjEndEarlyApprove, At: at(250), By: "B"}
	res, _ := Compute(voteInput(conns, req, appr))
	if e := res.EarlyEnds[0]; e.Outcome != EarlyEndLapsed || res.StructuredEndedBy == "early_end" {
		t.Fatalf("E never approved, the request must not pass: %+v", e)
	}
	res, _ = Compute(voteInput(conns, req, appr, Adjustment{Seq: 3, Kind: AdjEndEarlyApprove, At: at(270), By: "E"}))
	e := res.EarlyEnds[0]
	if e.Outcome != EarlyEndApproved || !e.ApprovedAt.Equal(at(250)) || !e.EffectiveAt.Equal(at(280)) || !res.StructuredEnd.Equal(at(280)) || len(e.Voters) != 3 {
		t.Fatalf("%+v end=%v", e, res.StructuredEnd)
	}
}

// MA1: a one-second blip of a silent voter changes nothing (the request does not pass in the blip).
func TestEarlyEndBlipDoesNotPassTheVote(t *testing.T) {
	conns := map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}, "C": {{Start: at(-60), End: atp(270)}, {Start: at(271)}}}
	res, _ := Compute(voteInput(conns, Adjustment{Seq: 1, Kind: AdjEndEarlyRequest, At: at(240), By: "A"},
		Adjustment{Seq: 2, Kind: AdjEndEarlyApprove, At: at(250), By: "B"}))
	if res.EarlyEnds[0].Outcome != EarlyEndLapsed || res.StructuredEndedBy == "early_end" {
		t.Fatalf("%+v", res.EarlyEnds[0])
	}
}
