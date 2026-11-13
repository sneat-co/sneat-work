package roomagenda4meetingus

// Regressions for the PR 79 review (rulings 2026-11-13): each reviewer
// probe is ported as a test here.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// three joins u1..u3 at T-4m (the entries pin the plan).
func three(e *env) {
	e.at(-4 * time.Minute)
	for i, u := range []string{"u1", "u2", "u3"} {
		e.join(u, i+1)
	}
	e.deliverAll()
}

func fresh(e *env, uid string) View {
	e.ag.cache.invalidate(loc)
	return e.view(uid)
}

func slotsJSON(t *testing.T, v View) string {
	t.Helper()
	b, err := json.Marshal(v.Timeline.Slots)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// P3 + version probe (B1): a plan edit after the start rewrites nothing; it
// only flags plan_changed.
func TestPlanEditAfterStartIsIgnored(t *testing.T) {
	for _, mode := range []string{"turn", "roster", "voters", "turn 4m->8m at 10m"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			three(e)
			e.at(6 * time.Minute)
			if mode == "turn 4m->8m at 10m" {
				e.at(10 * time.Minute)
			}
			before := fresh(e, "u1")
			if !*before.PlanPinned || before.Timeline.NeedsReview {
				t.Fatalf("pinned %v review %v", *before.PlanPinned, before.Timeline.ReviewReasons)
			}
			p := e.plan.Get()
			switch mode {
			case "turn":
				p.TurnDuration = 2 * time.Minute
			case "roster":
				p.Roster = slices.DeleteFunc(slices.Clone(p.Roster), func(id string) bool { return id == before.Timeline.Slots[1].OwnerID })
			case "voters":
				p.Voters = []string{"c-u1"}
			default:
				p.TurnDuration = 8 * time.Minute
			}
			e.plan.Set(p, nil)
			after := fresh(e, "u1")
			if slotsJSON(t, after) != slotsJSON(t, before) || after.Timeline.TimelineVersion < before.Timeline.TimelineVersion ||
				!after.Timeline.NeedsReview || !slices.Contains(after.Timeline.ReviewReasons, ReviewPlanChanged) || !*after.PlanPinned {
				t.Fatalf("before %s v%d\nafter  %s v%d %v", slotsJSON(t, before), before.Timeline.TimelineVersion, slotsJSON(t, after),
					after.Timeline.TimelineVersion, after.Timeline.ReviewReasons)
			}
			if mode == "voters" { // the pinned voters still decide
				e.applied("u1", KindEarlyEndPropose)
				e.at(6*time.Minute + 31*time.Second)
				if v := fresh(e, "u2"); v.Timeline.EarlyEnds[0].Outcome != agenda.EarlyEndPending || !v.Allowed.EarlyEndVote {
					t.Fatalf("%+v", v.Timeline.EarlyEnds[0])
				}
			}
		})
	}
}

// P9 (B1): a lapsed early end stays lapsed when the product's voter list
// changes later in the session.
func TestNoRetroactiveEarlyEnd(t *testing.T) {
	e := newEnv(t)
	three(e)
	e.at(4 * time.Minute)
	e.applied("u1", KindEarlyEndPropose)
	e.at(4*time.Minute + 5*time.Second)
	e.applied("u2", KindEarlyEndVote)
	e.at(8 * time.Minute)
	v := fresh(e, "u1")
	p := e.plan.Get()
	p.Voters = []string{"c-u1", "c-u2"}
	e.plan.Set(p, nil)
	w := fresh(e, "u1")
	if v.Timeline.EarlyEnds[0].Outcome != agenda.EarlyEndLapsed || w.Timeline.EarlyEnds[0].Outcome != agenda.EarlyEndLapsed ||
		deref(w.Timeline.StructuredEnd) != deref(v.Timeline.StructuredEnd) || w.Timeline.StructuredEndedBy == "early_end" ||
		w.Timeline.TimelineVersion < v.Timeline.TimelineVersion {
		t.Fatalf("%+v -> %+v; end %v; version %d -> %d", v.Timeline.EarlyEnds[0], w.Timeline.EarlyEnds[0], w.Timeline.StructuredEnd,
			v.Timeline.TimelineVersion, w.Timeline.TimelineVersion)
	}
}

// m4: Voters must contain the roster; a plan that drops a member is
// schedule_unavailable.
func TestVotersMustContainTheRoster(t *testing.T) {
	e := newEnv(t)
	p := e.plan.Get()
	p.Voters = []string{"c-u1"}
	e.plan.Set(p, nil)
	three(e)
	if v, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); err != nil || v.Reason != c.ReasonScheduleUnavailable {
		t.Fatal(v, err)
	}
	p.Voters = []string{"c-u1", "c-u2", "c-u3", "c-mentor1"} // adding a listed observer is fine
	e.plan.Set(p, nil)
	e.ag.cache.invalidate(loc)
	if v, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); err != nil || v.Reason != "" {
		t.Fatal(v, err)
	}
}

// B1: after the start with no pin (nobody entered before it, entries of an
// older build), a read computes from the live plan, says planPinned=false,
// offers nothing and writes nothing; the first adjustment pins the plan.
func TestUnpinnedAfterStart(t *testing.T) {
	e := newEnv(t)
	three(e)
	g := e.gate()
	g.AgendaPlan = nil
	e.put(room4meetingus.EpochKey(loc, 1), &g)
	e.at(2 * time.Minute)
	rw, _ := e.writes()
	v := fresh(e, "u1")
	if *v.PlanPinned || *v.Allowed != (Allowed{}) || v.Timeline.Phase != agenda.PhaseStructured {
		t.Fatalf("%+v %+v", *v.PlanPinned, *v.Allowed)
	}
	if w, _ := e.writes(); w != rw || e.gate().AgendaPlan != nil {
		t.Fatal("a read wrote")
	}
	before := e.plan.Get()
	v = e.applied("u1", KindMasterSet)
	pin := e.gate().AgendaPlan
	if !*v.PlanPinned || pin == nil || !pin.PinnedAt.Equal(stamp(e.clk.Now())) || pin.Hash != room4meetingus.PlanHash(before) || !v.Allowed.MasterRelease {
		t.Fatalf("pin %+v view %+v", pin, *v.PlanPinned)
	}
	// a refused adjustment pins nothing
	e2 := newEnv(t)
	three(e2)
	g = e2.gate()
	g.AgendaPlan = nil
	e2.put(room4meetingus.EpochKey(loc, 1), &g)
	e2.at(2 * time.Minute)
	refusedWith(t, e2.adjust("u1", KindPause), string(agenda.ErrNotMaster))
	if e2.gate().AgendaPlan != nil {
		t.Fatal("a refusal pinned")
	}
	// an undecodable pin fails closed
	g = e2.gate()
	g.AgendaPlan = &room4meetingus.PinnedPlan{JSON: "{", Hash: "x", PinnedAt: tStart}
	e2.put(room4meetingus.EpochKey(loc, 1), &g)
	e2.ag.cache.invalidate(loc)
	if v, err := e2.ag.Agenda(e2.ctx, Request{UserID: "u1", Location: loc}); err != nil || v.Reason != c.ReasonScheduleUnavailable {
		t.Fatal(v, err)
	}
}

// P1 (M1): one member alternating master_set / master_release can no longer
// exhaust the log or block anybody else.
func TestOneMemberCannotExhaustTheLog(t *testing.T) {
	e := newEnv(t)
	three(e)
	e.at(-3 * time.Minute)
	n := 0
	for {
		res := e.adjust("u2", KindMasterSet)
		if res.Outcome != OutcomeApplied {
			refusedWith(t, res, ReasonAdjustmentLimit)
			if res.RetryAfter != 0 {
				t.Fatal("the personal cap is not a wait", res.RetryAfter)
			}
			break
		}
		n++
		e.clk.Add(time.Millisecond)
		e.applied("u2", KindMasterRelease)
		n++
		if n == PersonalAdjustments {
			continue // the next master_set meets the personal cap
		}
		again := e.adjust("u2", KindMasterSet)
		refusedWith(t, again, ReasonAdjustmentLimit)
		if again.RetryAfter != MasterSetCooldown-time.Millisecond || again.Wire().RetryAfter == nil || *again.Wire().RetryAfter != 30 {
			t.Fatal("cooldown", again.RetryAfter)
		}
		if v := fresh(e, "u2"); v.Allowed.MasterSet {
			t.Fatal("master_set offered during the cooldown")
		}
		e.clk.Add(MasterSetCooldown)
	}
	if n != PersonalAdjustments {
		t.Fatalf("u2 stored %d", n)
	}
	if v := fresh(e, "u2"); v.Allowed.MasterSet || v.Allowed.EarlyEndPropose {
		t.Fatalf("capped person offered %+v", *v.Allowed)
	}
	e.applied("u1", KindMasterSet) // others are never blocked (the clock is past T+6m now)
	e.applied(speakerUser(e.view("u1")), KindDone)
	e.applied("u3", KindEarlyEndPropose)
	if v := fresh(e, "u2"); !v.Allowed.EarlyEndVote {
		t.Fatal("a capped person can still vote")
	}
	e.applied("u2", KindEarlyEndVote)
	if b, _ := json.Marshal(e.logRecord()); len(b) > 64<<10 {
		t.Fatal("log size", len(b))
	}
}

// M1: the last ReservedAdjustments entries are for votes, done and
// proposals only.
func TestReservedLogEntries(t *testing.T) {
	e := started(t)
	l := e.logRecord()
	for len(l.Entries) < MaxAdjustments-ReservedAdjustments {
		l.Seq++
		l.Entries = append(l.Entries, LogEntry{Seq: l.Seq, Kind: agenda.AdjMasterSet, At: tStart, By: fmt.Sprintf("c-filler-%03d", l.Seq),
			UserID: "filler", RequestID: fmt.Sprintf("filler-request-%04d", l.Seq)})
	}
	e.put(LogKey(loc, 1), &l)
	refusedWith(t, e.adjust("u1", KindPause), ReasonAdjustmentLimit)
	if v := fresh(e, "u1"); v.Allowed.Pause || !v.Allowed.EarlyEndPropose {
		t.Fatalf("%+v", *v.Allowed)
	}
	e.applied("u2", KindEarlyEndPropose)
	e.applied("u3", KindEarlyEndVote, func(r *AdjustRequest) { r.Vote = VoteDecline })
	l = e.logRecord()
	for len(l.Entries) < MaxAdjustments {
		l.Seq++
		l.Entries = append(l.Entries, LogEntry{Seq: l.Seq, Kind: agenda.AdjDone, At: tStart.Add(61 * time.Second), By: "c-filler",
			UserID: "filler", RequestID: fmt.Sprintf("filler-request-%04d", l.Seq)})
	}
	e.put(LogKey(loc, 1), &l)
	refusedWith(t, e.adjust("u1", KindEarlyEndPropose), ReasonAdjustmentLimit)
}

// P2 (m3): an early end in the last seconds.
func TestEarlyEndInTheLastSeconds(t *testing.T) {
	end := 20 * time.Minute
	for _, tc := range []struct {
		off, gap time.Duration
		outcome  agenda.EarlyEndOutcome
		endedBy  string
	}{
		{3 * time.Minute, time.Second, agenda.EarlyEndApproved, "early_end"},
		{40 * time.Second, time.Second, agenda.EarlyEndApproved, "early_end"},
		{36 * time.Second, 7 * time.Second, agenda.EarlyEndMoot, "scheduled_end"},
		{20 * time.Second, 0, "", "scheduled_end"},
		{5 * time.Second, 0, "", "scheduled_end"},
	} {
		t.Run(tc.off.String(), func(t *testing.T) {
			e := newEnv(t)
			p := e.plan.Get()
			p.TurnDuration = 340 * time.Second // the turns run until the closing at T+18m
			e.plan.Set(p, nil)
			three(e)
			e.at(end - tc.off)
			if tc.outcome == "" {
				if v := fresh(e, "u1"); v.Allowed.EarlyEndPropose {
					t.Fatal("offered too late")
				}
				refusedWith(t, e.adjust("u1", KindEarlyEndPropose), string(agenda.ErrEndEarlyTooLate))
			} else {
				e.applied("u1", KindEarlyEndPropose)
				e.at(end - tc.off + tc.gap)
				e.applied("u2", KindEarlyEndVote)
				e.at(end - tc.off + tc.gap + time.Second)
				e.applied("u3", KindEarlyEndVote)
			}
			for _, d := range []time.Duration{end + time.Second, end + 11*time.Minute} {
				e.at(d)
				v := fresh(e, "u1")
				if v.Timeline.StructuredEndedBy != tc.endedBy || (tc.outcome != "" && v.Timeline.EarlyEnds[0].Outcome != tc.outcome) {
					t.Fatalf("at %v: %s %+v", d, v.Timeline.StructuredEndedBy, v.Timeline.EarlyEnds)
				}
			}
		})
	}
	// after the structured part ended by plan, no proposal is offered
	e := newEnv(t)
	three(e)
	e.at(16 * time.Minute)
	if v := fresh(e, "u1"); v.Timeline.StructuredEndedBy == "" || v.Allowed.EarlyEndPropose {
		t.Fatalf("%s %+v", v.Timeline.StructuredEndedBy, *v.Allowed)
	}
}

// P6 (m2): the same request id with another body is invalid_request.
func TestReplayWithAnotherBody(t *testing.T) {
	e := started(t)
	o := owners(e.view("u1"))
	if len(o) < 2 {
		t.Fatal("needs two pending turns")
	}
	rev := slices.Clone(o)
	slices.Reverse(rev)
	v := e.view("u1")
	req := AdjustRequest{UserID: "u1", Location: loc, RequestID: "reorder-request-01", Kind: KindReorder, BasedOnVersion: v.Timeline.TimelineVersion, Order: rev}
	if r, err := e.ag.Adjust(e.ctx, req); err != nil || r.Outcome != OutcomeApplied {
		t.Fatal(r, err)
	}
	req.Order = o
	if _, err := e.ag.Adjust(e.ctx, req); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
		t.Fatal(err)
	}
	req.Order = rev
	if r, err := e.ag.Adjust(e.ctx, req); err != nil || r.Outcome != OutcomeApplied {
		t.Fatal("the same body replays", r, err)
	}
}

// M2: notModified when the request's etag is current.
func TestNotModified(t *testing.T) {
	e := started(t)
	v := fresh(e, "u1")
	e.clk.Add(500 * time.Millisecond)
	nm, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc, ETag: v.ETag})
	if err != nil || !nm.NotModified || nm.ServerNow != v.Timeline.ServerNow || nm.Timeline != nil || nm.ETag != "" {
		t.Fatal(nm, err)
	}
	b, _ := json.Marshal(nm)
	if string(b) != `{"notModified":true,"serverNow":"`+v.Timeline.ServerNow+`"}` {
		t.Fatal(string(b))
	}
	if full, _ := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc, ETag: "other"}); full.NotModified || full.Timeline == nil {
		t.Fatal(full)
	}
}

// m5: one Compute per snapshot, however many viewers.
func TestOneComputePerSnapshot(t *testing.T) {
	e := started(t)
	e.join("mentor1", 9)
	e.deliverAll()
	var n atomic.Int32
	compute = func(in agenda.Input) (agenda.Result, error) { n.Add(1); return agenda.Compute(in) }
	defer func() { compute = agenda.Compute }()
	e.ag.cache.invalidate(loc)
	for _, u := range []string{"u1", "u2", "u3", "mentor1", "u1"} {
		e.view(u)
	}
	if n.Load() != 1 {
		t.Fatalf("%d computes", n.Load())
	}
}

// m6: the snapshot load reads the gate once; the adjustment transaction
// reads no connection facts (it validates against the snapshot's).
func TestTransactionFootprint(t *testing.T) {
	e := started(t)
	var gateReads atomic.Int32
	gateKey := room4meetingus.EpochKey(loc, 1).String()
	e.db.setFault(func(op, key string) error {
		if op == "read" && key == gateKey {
			gateReads.Add(1)
		}
		return nil
	})
	fresh(e, "u1")
	if gateReads.Load() != 1 {
		t.Fatalf("the load read the gate %d times", gateReads.Load())
	}
	v := e.view("u1") // warm snapshot
	e.db.setFault(func(op, key string) error {
		if op == "read" && (strings.Contains(key, "/connections/") || strings.HasPrefix(key, "query")) {
			return errors.New("the adjustment transaction must not read connection facts")
		}
		return nil
	})
	res, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "footprint-request", Kind: KindExtend60, BasedOnSlot: slotRef(v)})
	if err != nil || res.Outcome != OutcomeApplied {
		t.Fatal(res, err)
	}
}

// B1 finality: random plan edits after the start, with joins, leaves and
// adjustments: timelineVersion never decreases and a final slot never
// changes.
func TestFinalityUnderPlanEdits(t *testing.T) {
	kinds := []Kind{KindExtend60, KindDone, KindSkip, KindPause, KindResume, KindMasterSet, KindMasterRelease, KindEarlyEndPropose, KindEarlyEndVote}
	users := []string{"u1", "u2", "u3", "mentor1"}
	for seed := int64(1); seed <= 10; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))
			e := newEnv(t)
			three(e)
			e.join("mentor1", 4)
			e.deliverAll()
			req := 10
			online := map[string]bool{"u1": true, "u2": true, "u3": true, "mentor1": true}
			final := map[string]string{}
			var version int64
			for d := 30 * time.Second; d < 31*time.Minute; d += time.Duration(5+r.Intn(60)) * time.Second {
				e.at(d)
				switch r.Intn(6) {
				case 0:
					p := e.plan.Get()
					p.TurnDuration = time.Duration(1+r.Intn(8)) * time.Minute
					p.Opening = time.Duration(30+r.Intn(90)) * time.Second
					if r.Intn(2) == 0 {
						p.Roster = p.Roster[:1+r.Intn(len(p.Roster))]
					}
					if r.Intn(2) == 0 {
						p.Voters = []string{"c-u1"}
					}
					e.plan.Set(p, nil)
				case 1:
					if d > 18*time.Minute {
						continue // no entry after the scheduled end
					}
					u := users[r.Intn(len(users))]
					if online[u] {
						e.leave(u)
					} else {
						req++
						e.join(u, req)
					}
					online[u] = !online[u]
					e.deliverAll()
				default:
					u := users[r.Intn(len(users))]
					k := kinds[r.Intn(len(kinds))]
					if k == KindEarlyEndVote && !pendingEnd(e.view(u)) {
						k = KindEarlyEndPropose
					}
					if online[u] {
						e.adjust(u, k)
					}
				}
				v := fresh(e, "u1")
				if v.Timeline.TimelineVersion < version {
					t.Fatalf("at %v version %d < %d", d, v.Timeline.TimelineVersion, version)
				}
				version = v.Timeline.TimelineVersion
				seen := map[string]string{}
				for _, s := range v.Timeline.Slots {
					if s.Status == agenda.StatusCurrent { // a final current slot: its identity and start are fixed
						s.Status, s.End, s.Extended, s.Truncated = "", nil, false, false
					}
					b, _ := json.Marshal(s)
					seen[fmt.Sprintf("%s#%d", s.ID, s.Attempt)] = string(b)
				}
				for k, was := range final {
					if seen[k] != was && (!strings.Contains(was, `"status":""`) || !sameStart(was, seen[k])) {
						t.Fatalf("at %v final slot %s changed:\n%s\n%s", d, k, was, seen[k])
					}
				}
				for _, s := range v.Timeline.Slots {
					if s.Final {
						final[fmt.Sprintf("%s#%d", s.ID, s.Attempt)] = seen[fmt.Sprintf("%s#%d", s.ID, s.Attempt)]
					}
				}
			}
			if len(final) < 3 {
				t.Fatalf("only %d final slots", len(final))
			}
		})
	}
}

// sameStart: a slot that was final while current kept its identity and start.
func sameStart(was, now string) bool {
	var a, b agenda.TimelineSlot
	_ = json.Unmarshal([]byte(was), &a)
	_ = json.Unmarshal([]byte(now), &b)
	return a.ID == b.ID && a.Attempt == b.Attempt && a.OwnerID == b.OwnerID && a.Start != nil && b.Start != nil && *a.Start == *b.Start && b.Final
}

func deref(p *string) string {
	if p == nil {
		return "nil"
	}
	return *p
}

func pendingEnd(v View) bool {
	for _, ee := range v.Timeline.EarlyEnds {
		if ee.Outcome == agenda.EarlyEndPending {
			return true
		}
	}
	return false
}

// P5 (kept as is, README): a member connected 10 s into the opening is a
// late joiner, not part of the shuffle.
func TestJoinDuringOpeningIsLate(t *testing.T) {
	e := newEnv(t)
	e.at(-4 * time.Minute)
	e.join("u1", 1)
	e.join("u2", 2)
	e.deliverAll()
	e.at(10 * time.Second)
	e.join("u3", 3)
	e.deliverAll()
	e.at(45 * time.Second)
	v := fresh(e, "u1")
	late := map[string]bool{}
	for _, s := range v.Timeline.Slots {
		late[s.OwnerID] = s.Late
	}
	if !late["c-u3"] || late["c-u1"] || late["c-u2"] {
		t.Fatalf("%+v", v.Timeline.Slots)
	}
}

// P4 (J2): a late joiner is appended, an absent speaker moves to the end
// once; the order is the same for every viewer and for a fresh service.
func TestOrderIsSharedAndSurvivesARestart(t *testing.T) {
	e := newEnvSpan(t, 30*time.Minute)
	p := e.plan.Get()
	p.Roster = []string{"c-u1", "c-u2", "c-u3", "c-u4"}
	e.plan.Set(p, nil)
	three(e)
	order := agenda.SpeakingOrder([]string{"c-u1", "c-u2", "c-u3"}, nil, meetingID)
	second := strings.TrimPrefix(order[1], "c-")
	e.at(3 * time.Minute)
	e.leave(second)
	e.deliverAll()
	e.at(6 * time.Minute)
	e.join("u4", 9)
	e.deliverAll()
	e.at(15 * time.Minute)
	ids := func(v View) []string {
		var out []string
		for _, s := range v.Timeline.Slots {
			out = append(out, fmt.Sprintf("%s#%d/%s", s.ID, s.Attempt, s.Status))
		}
		return out
	}
	a, b := ids(fresh(e, "u1")), ids(e.view("u3"))
	fv, err := New(e.svc, e.feed).Agenda(e.ctx, Request{UserID: "u4", Location: loc})
	if err != nil || !slices.Equal(a, b) || !slices.Equal(a, ids(fv)) {
		t.Fatalf("orders differ: %v %v %v %v", a, b, ids(fv), err)
	}
	if !slices.Contains(a, "late-c-u4#1/done") {
		t.Fatalf("the late joiner is not appended: %v", a)
	}
	if !slices.Contains(a, TurnSlotPrefix+"c-"+second+"#1/skipped") {
		t.Fatalf("the absent speaker is not moved: %v", a)
	}
}

// P7: the plan bounds (256 members, 256 adjustments): one Compute serves
// every viewer's flags.
func TestViewCostAtTheBounds(t *testing.T) {
	var roster []string
	conns := map[string][]agenda.Interval{}
	for i := range maxRoster {
		id := fmt.Sprintf("c-member-%03d", i)
		roster = append(roster, id)
		conns[id] = []agenda.Interval{{Start: tStart.Add(-time.Minute)}}
	}
	p := c.AgendaPlan{MeetingID: meetingID, StartsAt: tStart, EndsAt: tStart.Add(23 * time.Hour), Opening: time.Minute, Closing: 2 * time.Minute,
		TurnDuration: time.Minute, LateTurnDuration: time.Minute, Roster: roster}
	adjs := []agenda.Adjustment{{Seq: 1, Kind: agenda.AdjMasterSet, At: tStart.Add(time.Second), By: roster[0]}}
	at := tStart.Add(2 * time.Minute)
	for s := 2; s <= MaxAdjustments; s++ {
		k := agenda.AdjPause
		if s%2 == 1 {
			k = agenda.AdjResume
		}
		adjs = append(adjs, agenda.Adjustment{Seq: s, Kind: k, At: at, By: roster[0]})
		at = at.Add(10 * time.Second)
	}
	var n atomic.Int32
	compute = func(in agenda.Input) (agenda.Result, error) { n.Add(1); return agenda.Compute(in) }
	defer func() { compute = agenda.Compute }()
	st := state{plan: p, conns: conns, pinned: true}
	for _, a := range adjs {
		st.log.Entries = append(st.log.Entries, LogEntry{Seq: a.Seq, Kind: a.Kind, At: a.At, By: a.By})
	}
	cp, ok := st.compute(room4meetingus.Location{Product: product, SpaceID: space, MeetingID: meetingID}, at.Add(time.Second))
	if !ok {
		t.Fatal("invalid")
	}
	for _, id := range roster {
		cp.view(id)
	}
	if n.Load() != 1 {
		t.Fatal(n.Load())
	}
}
