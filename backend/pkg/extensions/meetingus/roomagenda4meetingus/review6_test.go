package roomagenda4meetingus

// Regressions for the PR 79 round 2 review (rulings 2026-11-13).

import (
	"errors"
	"fmt"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

func agendaOf(t *testing.T, e *env, uid string) View {
	t.Helper()
	e.ag.cache.invalidate(loc)
	v, err := e.ag.Agenda(e.ctx, Request{UserID: uid, Location: loc})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func rawAdjust(t *testing.T, e *env, req AdjustRequest) AdjustResult {
	t.Helper()
	req.UserID, req.Location = coalesce(req.UserID, "u1"), loc
	res, err := e.ag.Adjust(e.ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func coalesce(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// R2-M1: a failing plan source before a frozen pin: plan_unavailable, the
// last pin's timeline (if any), no adjustments; a frozen pin needs no live
// plan.
func TestPlanUnavailable(t *testing.T) {
	down := errors.New("plan store down")
	t.Run("before the start, with a pin", func(t *testing.T) {
		e := newEnv(t)
		three(e)
		e.plan.Set(c.AgendaPlan{}, down)
		v := agendaOf(t, e, "u1")
		if !v.PlanUnavailable || v.Timeline == nil || *v.PlanPinned || *v.Allowed != (Allowed{}) || v.Reason != "" {
			t.Fatalf("%+v", v)
		}
		res := rawAdjust(t, e, AdjustRequest{RequestID: "plan-down-request-1", Kind: KindMasterSet})
		if res.Outcome != OutcomeRefused || res.Reason != string(ReasonPlanUnavailable) || !res.View.PlanUnavailable {
			t.Fatal(res)
		}
	})
	t.Run("no pin", func(t *testing.T) {
		e := newEnv(t)
		e.plan.Set(c.AgendaPlan{}, down)
		three(e) // entries are admitted without a pin (room4meetingus R2-M1)
		if e.gate().AgendaPlan != nil {
			t.Fatal("pinned")
		}
		for _, at := range []time.Duration{-time.Minute, 2 * time.Minute} {
			e.at(at)
			if v := agendaOf(t, e, "u1"); v.Reason != ReasonPlanUnavailable || v.Class != c.ClassService || v.Timeline != nil {
				t.Fatalf("%v: %+v", at, v)
			}
			res := rawAdjust(t, e, AdjustRequest{RequestID: fmt.Sprintf("plan-down-req-%04d", at/time.Second+1000), Kind: KindMasterSet})
			if res.Reason != string(ReasonPlanUnavailable) || res.View.Reason != ReasonPlanUnavailable {
				t.Fatal(res)
			}
		}
		e.plan.Set(basePlan(20*time.Minute), nil) // back: the first applied adjustment after the start pins
		e.ag.cache.invalidate(loc)
		e.applied("u1", KindMasterSet)
		if e.gate().AgendaPlan == nil {
			t.Fatal("not pinned")
		}
	})
	t.Run("frozen pin", func(t *testing.T) {
		e := started(t)
		e.plan.Set(c.AgendaPlan{}, down)
		if v := agendaOf(t, e, "u1"); v.PlanUnavailable || !*v.PlanPinned || !v.Allowed.Pause || v.Timeline.NeedsReview {
			t.Fatalf("%+v", v)
		}
		e.applied("u1", KindPause)
	})
	t.Run("non-member", func(t *testing.T) {
		e := newEnv(t)
		e.plan.Set(c.AgendaPlan{}, down)
		three(e)
		e.auth.Set(c.EntryDecision{Reason: c.ReasonNotFound}, nil)
		res := rawAdjust(t, e, AdjustRequest{RequestID: "plan-down-stranger", Kind: KindMasterSet})
		if res.Reason != string(c.ReasonNotFound) {
			t.Fatal("plan_unavailable must not leak to a non-member", res)
		}
	})
}

// R2-M2 probe 1: a proposer and a decliner cannot drain anybody's budget.
func TestProposalSpamIsBounded(t *testing.T) {
	e := started(t)
	for i := range PersonalProposals {
		e.applied("u1", KindEarlyEndPropose)
		e.applied("u2", KindEarlyEndVote, func(r *AdjustRequest) { r.Vote = VoteDecline })
		res := e.adjust("u1", KindEarlyEndPropose)
		refusedWith(t, res, ReasonAdjustmentLimit)
		if i < PersonalProposals-1 && res.RetryAfter != ProposalCooldown {
			t.Fatal("cooldown after a decline", res.RetryAfter)
		}
		if i == PersonalProposals-1 && res.RetryAfter != 0 {
			t.Fatal("the cap is not a wait", res.RetryAfter)
		}
		if v := fresh(e, "u1"); v.Allowed.EarlyEndPropose {
			t.Fatal("offered during the cooldown")
		}
		e.clk.Add(ProposalCooldown)
	}
	if v := fresh(e, "u3"); !v.Allowed.EarlyEndPropose {
		t.Fatal("another person may still propose")
	}
	// the reviewer's probe: after the spam the current speaker's done works
	e.applied(speakerUser(e.view("u1")), KindDone)
}

// R2-M2: votes have their own counter; done and votes never use the
// personal 40.
func TestBudgetCounters(t *testing.T) {
	now := tStart.Add(time.Hour)
	var adjs []agenda.Adjustment
	add := func(n int, k agenda.AdjustmentKind, by string) {
		for range n {
			adjs = append(adjs, agenda.Adjustment{Seq: len(adjs) + 1, Kind: k, At: tStart, By: by})
		}
	}
	add(PersonalVotes, agenda.AdjEndEarlyApprove, "c-u2")
	add(50, agenda.AdjDone, "c-u2")
	if r, _ := budget(adjs, agenda.Result{}, "c-u2", agenda.AdjEndEarlyDecline, now, 0); r != ReasonAdjustmentLimit {
		t.Fatal("vote cap")
	}
	if r, _ := budget(adjs, agenda.Result{}, "c-u2", agenda.AdjPause, now, 0); r != "" {
		t.Fatal("votes and done counted against other actions")
	}
	add(PersonalAdjustments, agenda.AdjPause, "c-u2")
	if r, _ := budget(adjs, agenda.Result{}, "c-u2", agenda.AdjResume, now, 0); r != ReasonAdjustmentLimit {
		t.Fatal("personal cap")
	}
	if r, _ := budget(adjs, agenda.Result{}, "c-u2", agenda.AdjDone, now, 0); r != "" {
		t.Fatal("done is always accepted")
	}
	// a lapsed proposal starts the cooldown at its lapse
	res := agenda.Result{EarlyEnds: []agenda.EarlyEndRecord{{RequestedBy: "c-u1", Outcome: agenda.EarlyEndApproved},
		{RequestedBy: "c-u1", Outcome: agenda.EarlyEndLapsed, LapsesAt: now.Add(-10 * time.Second)}, {RequestedBy: "c-u3", Outcome: agenda.EarlyEndPending}}}
	if r, wait := budget(nil, res, "c-u1", agenda.AdjEndEarlyRequest, now, 0); r != ReasonAdjustmentLimit || wait != 50*time.Second {
		t.Fatal(r, wait)
	}
}

// R2-M2 probe 2: the reserve is for done and approvals only, and done by
// the current speaker is accepted even with the log full.
func TestFullLogStillTakesDone(t *testing.T) {
	e := started(t)
	e.applied("u2", KindEarlyEndPropose)
	fill := func(to int) {
		l := e.logRecord()
		for len(l.Entries) < to {
			l.Seq++
			l.Entries = append(l.Entries, LogEntry{Seq: l.Seq, Kind: agenda.AdjPause, At: tStart.Add(61 * time.Second), By: fmt.Sprintf("c-filler-%03d", l.Seq),
				UserID: "filler", RequestID: fmt.Sprintf("filler-request-%04d", l.Seq)})
		}
		e.put(LogKey(loc, 1), &l)
	}
	fill(MaxAdjustments - ReservedAdjustments)
	refusedWith(t, e.adjust("u1", KindPause), ReasonAdjustmentLimit)
	refusedWith(t, e.adjust("u3", KindEarlyEndVote, func(r *AdjustRequest) { r.Vote = VoteDecline }), ReasonAdjustmentLimit)
	if v := fresh(e, "u3"); v.Allowed.Pause || !v.Allowed.EarlyEndVote {
		t.Fatalf("%+v", *v.Allowed)
	}
	e.applied("u3", KindEarlyEndVote) // an approval uses the reserve
	fill(MaxAdjustments)
	refusedWith(t, e.adjust("u1", KindEarlyEndVote), ReasonAdjustmentLimit)
	sp := speakerUser(e.view("u1"))
	if v := fresh(e, sp); !v.Allowed.Done {
		t.Fatal("done not offered with the log full")
	}
	if v := e.applied(sp, KindDone); v.Timeline.Speaker == "c-"+sp || len(e.logRecord().Entries) != MaxAdjustments+1 {
		t.Fatal("done with the log full", len(e.logRecord().Entries))
	}
}

// R2-m2 probes: an actor whose leave was received after the cached
// snapshot is refused at commit (never applied, then dropped).
func TestJustDisconnectedActorIsRefused(t *testing.T) {
	e := started(t)
	e.at(80 * time.Second)
	v := fresh(e, "u1") // the cached snapshot
	e.at(80*time.Second + 200*time.Millisecond)
	e.leave("u1")
	e.deliverAll()
	e.at(80*time.Second + 600*time.Millisecond)
	res := rawAdjust(t, e, AdjustRequest{RequestID: "skip-after-leave-01", Kind: KindSkip, BasedOnSlot: slotRef(v)})
	refusedWith(t, res, string(agenda.ErrNotConnected))
	if len(e.logRecord().Entries) != 1 {
		t.Fatal("stored")
	}
	// the vote probe
	e = started(t)
	e.applied("u2", KindEarlyEndPropose)
	v = fresh(e, "u3")
	e.clk.Add(100 * time.Millisecond)
	e.leave("u3")
	e.deliverAll()
	e.clk.Add(400 * time.Millisecond)
	ra, _ := time.Parse(time.RFC3339Nano, v.Timeline.EarlyEnds[0].RequestedAt)
	res = rawAdjust(t, e, AdjustRequest{UserID: "u3", RequestID: "vote-after-leave-01", Kind: KindEarlyEndVote, Vote: VoteApprove, RequestedAt: ra})
	refusedWith(t, res, string(agenda.ErrNotConnected))
	// another member's leave in the window is still the snapshot's (m6)
	e = started(t)
	v = fresh(e, "u1")
	e.clk.Add(100 * time.Millisecond)
	e.leave("u3")
	e.deliverAll()
	if res := rawAdjust(t, e, AdjustRequest{RequestID: "skip-other-left-1", Kind: KindSkip, BasedOnSlot: slotRef(v)}); res.Outcome != OutcomeApplied {
		t.Fatal(res)
	}
}

// R2-m3 probe: a proposal on a view from before another member's leave is
// applied (the version moved, the proposal does not depend on it).
func TestProposalIsNotVersionChecked(t *testing.T) {
	e := started(t)
	v := fresh(e, "u2")
	e.at(70 * time.Second)
	e.leave("u3")
	e.deliverAll()
	e.at(101 * time.Second)
	if fresh(e, "u2").Timeline.TimelineVersion == v.Timeline.TimelineVersion {
		t.Fatal("the probe needs a version change")
	}
	res := rawAdjust(t, e, AdjustRequest{UserID: "u2", RequestID: "propose-old-view-1", Kind: KindEarlyEndPropose, BasedOnVersion: v.Timeline.TimelineVersion})
	if res.Outcome != OutcomeApplied {
		t.Fatal(res)
	}
}

// A failing snapshot load (not the plan source) is still the service error.
func TestAdjustSnapshotLoadFails(t *testing.T) {
	e := started(t)
	e.ag.cache.invalidate(loc)
	roomKey := room4meetingus.RoomKey(loc).String()
	e.db.setFault(func(op, key string) error {
		if op == "read" && key == roomKey {
			return errors.New("read failed")
		}
		return nil
	})
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "load-fails-request", Kind: KindMasterSet}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
}
