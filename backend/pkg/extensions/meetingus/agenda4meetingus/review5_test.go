package agenda4meetingus

import (
	"math/rand"
	"slices"
	"testing"
)

// Regressions for the PR 79 review (rulings 2026-11-13).

// trialErr appends kind by "by" at Now and computes again: the reference Check must agree with.
func trialErr(t *testing.T, in Input, kind AdjustmentKind, by string, order []string) Error {
	t.Helper()
	seq := 1
	for _, a := range in.Adjustments {
		seq = max(seq, a.Seq+1)
	}
	in.Adjustments = append(slices.Clone(in.Adjustments), Adjustment{Seq: seq, Kind: kind, At: in.Now, By: by, Order: order})
	res, err := Compute(in)
	if err != nil {
		t.Fatalf("trial compute: %v", err)
	}
	for _, r := range res.Rejected {
		if r.Seq == seq {
			return r.Err
		}
	}
	return ""
}

// m5: the per-viewer allowed flags come from one Compute; Check must equal the trial for every
// kind, participant and state the adversarial generator reaches.
func TestCheckAgreesWithTrial(t *testing.T) {
	r := rand.New(rand.NewSource(5150))
	kinds := []AdjustmentKind{AdjMasterSet, AdjMasterRelease, AdjPause, AdjResume, AdjSkip, AdjExtend, AdjReorder,
		AdjEndEarlyRequest, AdjEndEarlyApprove, AdjEndEarlyDecline, AdjDone, "bogus"}
	ids := []string{"A", "B", "C", "D", "E", "F", "Z"}
	seen := map[Error]bool{}
	for n := 0; n < 1500; n++ {
		in := advInput(r)
		in.Adjustments = append(in.Adjustments, Adjustment{Seq: len(in.Adjustments) + 1, Kind: AdjDone, At: at(float64(r.Intn(40) * 30)), By: ids[r.Intn(4)]},
			Adjustment{Seq: len(in.Adjustments) + 2, Kind: AdjEndEarlyDecline, At: at(float64(r.Intn(40) * 30)), By: ids[r.Intn(6)]})
		if r.Intn(3) == 0 { // a paused master: reaches already_paused and the paused projections
			p := float64(60 + r.Intn(30)*30)
			in.Adjustments = append(in.Adjustments, Adjustment{Seq: len(in.Adjustments) + 1, Kind: AdjMasterSet, At: at(-30), By: "A"},
				Adjustment{Seq: len(in.Adjustments) + 2, Kind: AdjPause, At: at(p), By: "A"})
			in.Connections["A"] = append(in.Connections["A"], Interval{Start: at(-60)})
		}
		in.Now = at(float64(r.Intn(1400)) - 120 + 0.5*float64(r.Intn(2)))
		switch r.Intn(3) {
		case 0:
			in.Voters, in.MasterEligible = []string{"A", "B", "C"}, []string{"A", "F"}
		case 1:
			in.Voters, in.MasterEligible = []string{}, []string{}
		}
		res, err := Compute(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range kinds {
			for _, by := range ids {
				orders := [][]string{nil}
				if k == AdjReorder {
					q := res.QueuedTurns()
					rev := slices.Clone(q)
					slices.Reverse(rev)
					orders = [][]string{q, rev, append(slices.Clone(q), "A"), {"Z"}, append(slices.Clone(q[:len(q)/2]), q[:len(q)/2]...)}
				}
				for _, o := range orders {
					got, want := res.Check(k, by, o), trialErr(t, in, k, by, o)
					seen[want] = true
					if got != want {
						t.Fatalf("Check(%s, %s, %v) = %q, trial %q at %v\n%s", k, by, o, got, want, in.Now.Sub(in.Start), dumpInput(in))
					}
				}
			}
		}
	}
	for _, e := range []Error{"", ErrUnknownAdjustment, ErrAdjustmentBeforeStart, ErrAdjustmentAfterEnd, ErrUnknownParticipant,
		ErrNotEligible, ErrNotVoter, ErrNotConnected, ErrStructuredEnded, ErrMasterAlreadySet, ErrNotMaster, ErrAlreadyPaused,
		ErrNotPaused, ErrNoCurrentSlot, ErrNotATurn, ErrAlreadyExtended, ErrReorderMismatch, ErrEndEarlyInProgress,
		ErrEndEarlyTooLate, ErrEndEarlyLapsed, ErrNoEndEarlyRequest, ErrAlreadyApproved, ErrNotSpeaker} {
		if !seen[e] {
			t.Errorf("the generator never reached %q", e)
		}
	}
}

// m3 probe (last seconds): a proposal needs Grace + 5 s before the scheduled end; one that would take
// effect at or after it is moot, never lapsed and never an early end.
func TestEarlyEndNearScheduledEnd(t *testing.T) {
	three := func(adj ...Adjustment) Input {
		in := Input{Start: at(0), End: at(1200), Grace: dur(30), Plan: Plan{Slots: []PlanSlot{{ID: "o", Kind: KindOpening, Duration: dur(60)},
			{ID: "tA", Kind: KindTurn, Duration: dur(400), OwnerID: "A"}, {ID: "tB", Kind: KindTurn, Duration: dur(400), OwnerID: "B"},
			{ID: "tC", Kind: KindTurn, Duration: dur(400), OwnerID: "C"}, {ID: "c", Kind: KindClosing, Duration: dur(120)}}},
			Connections: map[string][]Interval{"A": {{Start: at(-60)}}, "B": {{Start: at(-60)}}, "C": {{Start: at(-60)}}}, Adjustments: adj}
		return in
	}
	vote := func(off float64, gap float64) []Adjustment {
		p := 1200 - off
		return []Adjustment{{Seq: 1, Kind: AdjEndEarlyRequest, At: at(p), By: "A"},
			{Seq: 2, Kind: AdjEndEarlyApprove, At: at(p + gap), By: "B"}, {Seq: 3, Kind: AdjEndEarlyApprove, At: at(p + gap + 1), By: "C"}}
	}
	for _, tc := range []struct {
		name     string
		adj      []Adjustment
		outcome  EarlyEndOutcome
		rejected Error
		endedBy  string
	}{
		{"3m before: approved", vote(180, 1), EarlyEndApproved, "", "early_end"},
		{"40s before: approved before the end", vote(40, 1), EarlyEndApproved, "", "early_end"},
		{"36s before, approved late: moot", vote(36, 6), EarlyEndMoot, "", "scheduled_end"},
		{"effective exactly at the end: moot", vote(35, 4), EarlyEndMoot, "", "scheduled_end"},
		{"pending at the plan end: moot", vote(50, 100)[:1], EarlyEndMoot, "", "scheduled_end"},
		{"20s before: too late", vote(20, 1)[:1], "", ErrEndEarlyTooLate, "scheduled_end"},
		{"5s before: too late", vote(5, 1)[:1], "", ErrEndEarlyTooLate, "scheduled_end"},
		{"exactly Grace+5s before: allowed", vote(35, 100)[:1], EarlyEndMoot, "", "scheduled_end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, now := range []float64{1201, 1300, 1900} {
				in := three(tc.adj...)
				in.Extension, in.Now = dur(600), at(now)
				res, err := Compute(in)
				if err != nil {
					t.Fatal(err)
				}
				if tc.rejected != "" {
					if len(res.EarlyEnds) != 0 || len(res.Rejected) != 1 || res.Rejected[0].Err != tc.rejected {
						t.Fatalf("%+v %+v", res.EarlyEnds, res.Rejected)
					}
				} else if len(res.EarlyEnds) != 1 || res.EarlyEnds[0].Outcome != tc.outcome {
					t.Fatalf("now %v: %+v", now, res.EarlyEnds)
				}
				if res.StructuredEndedBy != tc.endedBy {
					t.Fatalf("ended by %q", res.StructuredEndedBy)
				}
			}
		})
	}
}

// M1: the master seat belongs to the structured part: no master change once it ended.
func TestMasterKindsRefusedAfterStructuredEnd(t *testing.T) {
	in := baseInput()
	in.End, in.Extension, in.Now = at(300), dur(60), at(250)
	in.Plan.Slots[1].Duration = dur(100)
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjMasterSet, At: at(5), By: "A"},
		{Seq: 2, Kind: AdjEndEarlyRequest, At: at(20), By: "A"}, {Seq: 3, Kind: AdjEndEarlyApprove, At: at(21), By: "B"},
		{Seq: 4, Kind: AdjMasterRelease, At: at(200), By: "A"}, {Seq: 5, Kind: AdjMasterSet, At: at(201), By: "B"}}
	res, _ := Compute(in)
	if res.StructuredEndedBy != "early_end" || len(res.Rejected) != 2 || res.Rejected[0].Err != ErrStructuredEnded ||
		res.Rejected[1].Err != ErrStructuredEnded || res.Master != "A" {
		t.Fatalf("%+v %+v master=%s", res.Rejected, res.EarlyEnds, res.Master)
	}
	if res.Check(AdjMasterSet, "B", nil) != ErrStructuredEnded {
		t.Fatal("check after the end")
	}
}

// M2: one client vocabulary for the rejected list.
func TestWireKind(t *testing.T) {
	for k, want := range map[AdjustmentKind][2]string{AdjExtend: {"extend_60", ""}, AdjEndEarlyRequest: {"early_end_propose", ""},
		AdjEndEarlyApprove: {"early_end_vote", "approve"}, AdjEndEarlyDecline: {"early_end_vote", "decline"}, AdjSkip: {"skip", ""}} {
		if k2, v := WireKind(k); k2 != want[0] || v != want[1] {
			t.Errorf("%s: %s %s", k, k2, v)
		}
	}
	in := baseInput()
	in.Now = at(30)
	in.Adjustments = []Adjustment{{Seq: 1, Kind: AdjEndEarlyApprove, At: at(20), By: "A"}}
	tl := mustCompute(t, in).Timeline()
	if len(tl.Rejected) != 1 || tl.Rejected[0].Kind != "early_end_vote" || tl.Rejected[0].Vote != "approve" {
		t.Fatalf("%+v", tl.Rejected)
	}
	if tl.ScheduledEnd != *wire(in.End) {
		t.Fatalf("scheduledEnd %s", tl.ScheduledEnd)
	}
	if tl.Next != nil {
		t.Fatalf("next %+v", tl.Next)
	}
}

func mustCompute(t *testing.T, in Input) Result {
	t.Helper()
	res, err := Compute(in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}
