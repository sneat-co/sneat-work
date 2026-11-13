package roomagenda4meetingus

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// started: u1..u3 and mentor1 joined at T-4m (delivered), u1 master at T+0,
// the clock at T+61s with the first turn running.
func started(t *testing.T) *env {
	e := newEnv(t)
	e.at(-4 * time.Minute)
	for i, u := range []string{"u1", "u2", "u3", "mentor1"} {
		e.join(u, i+1)
	}
	e.deliverAll()
	e.at(0)
	e.applied("u1", KindMasterSet)
	e.at(61 * time.Second)
	return e
}

func speakerUser(v View) string { return strings.TrimPrefix(v.Timeline.Speaker, "c-") }

func notSpeaker(v View) string {
	for _, u := range []string{"u1", "u2", "u3"} {
		if "c-"+u != v.Timeline.Speaker {
			return u
		}
	}
	return ""
}

// TestCoreRefusals: every adjustment kind refused by the agenda core comes
// back as a typed refusal with the viewer's fresh view, and writes nothing.
func TestCoreRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(e *env)
		uid    string // "" = who(e)
		who    func(e *env) string
		kind   Kind
		mod    func(*AdjustRequest)
		reason agenda.Error
	}{
		{name: "skip by a non-master", uid: "u2", kind: KindSkip, reason: agenda.ErrNotMaster},
		{name: "extend by a non-master", uid: "u3", kind: KindExtend60, reason: agenda.ErrNotMaster},
		{name: "pause by a non-master", uid: "u2", kind: KindPause, reason: agenda.ErrNotMaster},
		{name: "reorder by a non-master", uid: "u2", kind: KindReorder, mod: func(r *AdjustRequest) { r.Order = []string{"c-u1"} }, reason: agenda.ErrNotMaster},
		{name: "observer master", setup: func(e *env) { e.applied("u1", KindMasterRelease) }, uid: "mentor1", kind: KindMasterSet, reason: agenda.ErrNotEligible},
		{name: "extend twice", setup: func(e *env) { e.applied("u1", KindExtend60) }, uid: "u1", kind: KindExtend60, reason: agenda.ErrAlreadyExtended},
		{name: "extend the opening", setup: func(e *env) { e.at(10 * time.Second) }, uid: "u1", kind: KindExtend60, reason: agenda.ErrNotATurn},
		{name: "done by a non-speaker", who: func(e *env) string { return notSpeaker(e.view("u1")) }, kind: KindDone, reason: agenda.ErrNotSpeaker},
		{name: "reorder mismatch", uid: "u1", kind: KindReorder, mod: func(r *AdjustRequest) { r.Order = []string{"c-u1"} }, reason: agenda.ErrReorderMismatch},
		{name: "vote with no request", uid: "u2", kind: KindEarlyEndVote, mod: func(r *AdjustRequest) { r.RequestedAt = tStart }, reason: agenda.ErrNoEndEarlyRequest},
		{name: "requester votes", setup: func(e *env) { e.applied("u2", KindEarlyEndPropose) }, uid: "u2", kind: KindEarlyEndVote, reason: agenda.ErrAlreadyApproved},
		{name: "requester declines", setup: func(e *env) { e.applied("u2", KindEarlyEndPropose) }, uid: "u2", kind: KindEarlyEndVote,
			mod: func(r *AdjustRequest) { r.Vote = VoteDecline }, reason: agenda.ErrAlreadyApproved},
		{name: "observer proposes", uid: "mentor1", kind: KindEarlyEndPropose, reason: agenda.ErrNotVoter},
		{name: "observer votes", setup: func(e *env) { e.applied("u2", KindEarlyEndPropose) }, uid: "mentor1", kind: KindEarlyEndVote, reason: agenda.ErrNotVoter},
		{name: "vote after lapse", setup: func(e *env) { e.applied("u2", KindEarlyEndPropose); e.at(130 * time.Second) }, uid: "u3", kind: KindEarlyEndVote,
			reason: agenda.ErrEndEarlyLapsed},
		{name: "disconnected member", setup: func(e *env) {
			e.leave("u2")
			e.deliverAll()
		}, uid: "u2", kind: KindEarlyEndPropose, reason: agenda.ErrNotConnected},
		{name: "master release after the early end (M1)", setup: func(e *env) {
			e.applied("u2", KindEarlyEndPropose)
			e.applied("u1", KindEarlyEndVote)
			e.applied("u3", KindEarlyEndVote)
			e.at(100 * time.Second)
		}, uid: "u1", kind: KindMasterRelease, reason: agenda.ErrStructuredEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := started(t)
			if tc.setup != nil {
				tc.setup(e)
			}
			uid := tc.uid
			if tc.who != nil {
				uid = tc.who(e)
			}
			before := e.logRecord()
			mod := []func(*AdjustRequest){}
			if tc.mod != nil {
				mod = append(mod, tc.mod)
			}
			res := e.adjust(uid, tc.kind, mod...)
			refusedWith(t, res, string(tc.reason))
			if res.View.Timeline == nil || res.View.Viewer.ParticipantID != "c-"+uid {
				t.Fatalf("no fresh view: %+v", res.View)
			}
			if after := e.logRecord(); after.Seq != before.Seq {
				t.Fatal("a refusal wrote")
			}
		})
	}
}

func TestDoneBySpeakerAndDecline(t *testing.T) {
	e := started(t)
	sp := speakerUser(e.view("u1"))
	if v := e.applied(sp, KindDone); "c-"+sp == v.Timeline.Speaker {
		t.Fatal("done did not end the turn")
	}
	e.applied("u2", KindEarlyEndPropose)
	v := e.applied("u3", KindEarlyEndVote, func(r *AdjustRequest) { r.Vote = VoteDecline })
	if ee := v.Timeline.EarlyEnds[0]; ee.Outcome != agenda.EarlyEndDeclined || ee.DeclinedBy != "c-u3" {
		t.Fatalf("%+v", ee)
	}
	// a new request may follow a declined one; a reorder by the master applies
	e.applied("u1", KindEarlyEndPropose)
	pending := e.view("u1").Timeline.Pending
	order := []string{pending[len(pending)-1].OwnerID}
	for _, p := range pending[:len(pending)-1] {
		order = append(order, p.OwnerID)
	}
	if v = e.applied("u1", KindReorder, func(r *AdjustRequest) { r.Order = order }); v.Timeline.Pending[0].OwnerID != order[0] {
		t.Fatalf("reorder: %+v", v.Timeline.Pending)
	}
}

// TestStale (m1): staleness is scoped to what the kind touches.
func TestStale(t *testing.T) {
	var e *env
	stale := func(why, uid string, kind Kind, mod ...func(*AdjustRequest)) {
		t.Helper()
		before := e.logRecord().Seq
		res := e.adjust(uid, kind, mod...)
		if res.Outcome != OutcomeStale || res.StaleBecause != why || res.Wire().StaleBecause != why || res.Reason != "" || res.View.Timeline == nil ||
			e.logRecord().Seq != before {
			t.Fatalf("%s: %+v", kind, res)
		}
	}
	e = started(t)
	stale(StaleSpeakerChanged, "u1", KindSkip, func(r *AdjustRequest) { r.BasedOnSlot.Attempt++ })
	stale(StaleSpeakerChanged, "u1", KindExtend60, func(r *AdjustRequest) { r.BasedOnSlot.ID = "turn-c-nobody" })
	stale(StaleTimelineChanged, "u1", KindReorder, func(r *AdjustRequest) { r.BasedOnVersion--; r.Order = owners(e.view("u1")) })
	stale(StaleMasterChanged, "u2", KindMasterSet)     // the seat is taken
	stale(StaleMasterChanged, "u2", KindMasterRelease) // not the viewer's seat
	stale(StalePausedChanged, "u1", KindResume)        // not paused
	e.applied("u1", KindPause)
	stale(StalePausedChanged, "u1", KindPause) // already paused
	e.applied("u1", KindResume)
	// R2-m3: a proposal is not version-checked, only the open request matters
	e.applied("u2", KindEarlyEndPropose, func(r *AdjustRequest) { r.BasedOnVersion = -1 })
	stale(StaleProposalChanged, "u3", KindEarlyEndPropose)
	stale(StaleProposalChanged, "u3", KindEarlyEndVote, func(r *AdjustRequest) { r.RequestedAt = r.RequestedAt.Add(-time.Millisecond) })
	// a vote is not version-checked: other changes do not make it stale
	e.applied("u1", KindExtend60)
	e.applied("u3", KindEarlyEndVote, func(r *AdjustRequest) { r.BasedOnVersion = -1 })
	// no current slot at all: a slot action is stale
	e = started(t)
	e.at(20*time.Minute - time.Second)
	stale(StaleSpeakerChanged, "u1", KindSkip)
	e.at(20*time.Minute + time.Second) // the structured part is over: a proposal is stale
	stale(StaleTimelineChanged, "u2", KindEarlyEndPropose)
}

// m1 probe (P8): an observer's leave moves timelineVersion, but a skip based
// on the slot from before it is not stale.
func TestUnrelatedEvidenceIsNotStale(t *testing.T) {
	e := started(t)
	v := e.view("u1")
	e.at(70 * time.Second)
	e.leave("mentor1")
	e.deliverAll()
	e.at(101 * time.Second)
	e.ag.cache.invalidate(loc)
	if e.view("u1").Timeline.TimelineVersion == v.Timeline.TimelineVersion {
		t.Fatal("the probe needs a version change")
	}
	res, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "skip-on-old-view-1", Kind: KindSkip,
		BasedOnVersion: v.Timeline.TimelineVersion, BasedOnSlot: slotRef(v)})
	if err != nil || res.Outcome != OutcomeApplied {
		t.Fatal(res, err)
	}
}

func TestIdempotentReplay(t *testing.T) {
	e := started(t)
	v := e.view("u1")
	req := AdjustRequest{UserID: "u1", Location: loc, RequestID: "replayed-request-1", Kind: KindSkip, BasedOnVersion: v.Timeline.TimelineVersion,
		BasedOnSlot: slotRef(v)}
	first, err := e.ag.Adjust(e.ctx, req)
	if err != nil || first.Outcome != OutcomeApplied {
		t.Fatal(first, err)
	}
	_, written := e.writes()
	e.at(70 * time.Second)
	for range 3 {
		again, err := e.ag.Adjust(e.ctx, req) // stale slot, later clock: still the same answer
		if err != nil || again.Outcome != OutcomeApplied || again.View.Timeline == nil {
			t.Fatal(again, err)
		}
	}
	if _, w := e.writes(); w != written || e.logRecord().Seq != 2 {
		t.Fatal("a replay wrote")
	}
	for name, mod := range map[string]func(*AdjustRequest){
		"kind":    func(r *AdjustRequest) { r.Kind = KindExtend60 },
		"slot":    func(r *AdjustRequest) { r.BasedOnSlot = &SlotRef{ID: r.BasedOnSlot.ID, Attempt: 2} },
		"version": func(r *AdjustRequest) { r.BasedOnVersion++ },
	} {
		other := req
		mod(&other)
		if _, err := e.ag.Adjust(e.ctx, other); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Fatal("one request id with two bodies:", name, err)
		}
	}
	// another user's identical request id is a different request
	other := e.adjust("u2", KindSkip, func(r *AdjustRequest) { r.RequestID = req.RequestID })
	refusedWith(t, other, string(agenda.ErrNotMaster))
}

func TestRoomRefusals(t *testing.T) {
	t.Run("nobody entered", func(t *testing.T) {
		e := newEnv(t)
		e.at(0)
		refusedWith(t, e.adjust("u1", KindMasterSet), string(agenda.ErrNotConnected))
		if rw, _ := e.writes(); rw != 1 {
			t.Fatal(rw)
		}
		p := e.plan.Get()
		p.Opening = time.Second
		e.plan.Set(p, nil)
		e.ag.cache.invalidate(loc)
		res, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "nobody-entered-req", Kind: KindMasterSet})
		if err != nil {
			t.Fatal(err)
		}
		refusedWith(t, res, string(c.ReasonScheduleUnavailable))
	})
	t.Run("adjustment limit", func(t *testing.T) {
		e := started(t)
		l := e.logRecord()
		for len(l.Entries) < MaxAdjustments {
			l.Seq++
			l.Entries = append(l.Entries, LogEntry{Seq: l.Seq, Kind: agenda.AdjMasterSet, At: tStart, By: "c-u2", UserID: "u2",
				RequestID: fmt.Sprintf("filler-request-%04d", l.Seq)})
		}
		e.put(LogKey(loc, 1), &l)
		refusedWith(t, e.adjust("u1", KindSkip), ReasonAdjustmentLimit)
		if v := e.view("u1"); v.Timeline.Speaker == "" {
			t.Fatal("the timeline must keep working")
		}
	})
	t.Run("clock behind the log", func(t *testing.T) {
		e := started(t)
		l := e.logRecord()
		l.Entries[0].At = tStart.Add(65 * time.Second)
		e.put(LogKey(loc, 1), &l)
		res := e.adjust("u1", KindSkip)
		refusedWith(t, res, ReasonRetry)
		if res.RetryAfter != 4*time.Second {
			t.Fatal(res.RetryAfter)
		}
	})
	t.Run("slower than grace (m4)", func(t *testing.T) {
		e := started(t)
		e.ag.afterReads = func() { e.clk.Add(Grace + time.Millisecond) }
		res := e.adjust("u1", KindSkip)
		refusedWith(t, res, ReasonRetry)
		if res.RetryAfter != time.Second || e.logRecord().Seq != 1 {
			t.Fatal(res)
		}
	})
	t.Run("invalid plan", func(t *testing.T) {
		e := newEnv(t)
		p := basePlan(20 * time.Minute)
		p.Opening = time.Second // shorter than Grace: pinned invalid, so the session has no agenda
		e.plan.Set(p, nil)
		e.at(-4 * time.Minute)
		e.join("u1", 1)
		e.deliverAll()
		e.at(time.Minute)
		res, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "invalid-plan-req-1", Kind: KindPause})
		if err != nil || res.Outcome != OutcomeRefused || res.Reason != string(c.ReasonScheduleUnavailable) || res.View.Reason != c.ReasonScheduleUnavailable {
			t.Fatal(res, err)
		}
		if v, err := e.ag.Agenda(e.ctx, Request{UserID: "u1", Location: loc}); err != nil || v.Reason != c.ReasonScheduleUnavailable ||
			v.Class != c.ClassService || v.Timeline != nil {
			t.Fatal(v, err)
		}
	})
	t.Run("core cannot evaluate the adjustment", func(t *testing.T) {
		e := started(t)
		v := e.view("u1")
		compute = func(in agenda.Input) (agenda.Result, error) {
			if n := len(in.Adjustments); n > 0 && in.Adjustments[n-1].Seq == 2 && in.Adjustments[n-1].At.Equal(in.Now) {
				return agenda.Result{}, agenda.ErrInvalidSeq
			}
			return agenda.Compute(in)
		}
		defer func() { compute = agenda.Compute }()
		res, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "core-fails-req-01", Kind: KindSkip,
			BasedOnVersion: v.Timeline.TimelineVersion, BasedOnSlot: slotRef(v)})
		if err != nil || res.Outcome != OutcomeRefused || res.Reason != string(agenda.ErrInvalidPlan) || res.View.Timeline == nil {
			t.Fatal(res, err)
		}
	})
}

func TestInvalidRequests(t *testing.T) {
	e := started(t)
	ok := AdjustRequest{UserID: "u1", Location: loc, RequestID: "valid-request-0001", Kind: KindSkip, BasedOnSlot: &SlotRef{ID: "opening", Attempt: 1}}
	if res, err := e.ag.Adjust(e.ctx, ok); err != nil {
		t.Fatal("the base request must be valid", res, err)
	}
	for name, mod := range map[string]func(*AdjustRequest){
		"user":             func(r *AdjustRequest) { r.UserID = "a b" },
		"location":         func(r *AdjustRequest) { r.MeetingID = "" },
		"request id":       func(r *AdjustRequest) { r.RequestID = "short" },
		"unknown kind":     func(r *AdjustRequest) { r.Kind, r.BasedOnSlot = "explode", nil },
		"vote, no vote":    func(r *AdjustRequest) { r.Kind, r.RequestedAt = KindEarlyEndVote, tStart },
		"vote, bad vote":   func(r *AdjustRequest) { r.Kind, r.Vote, r.RequestedAt = KindEarlyEndVote, "maybe", tStart },
		"vote, no request": func(r *AdjustRequest) { r.Kind, r.Vote = KindEarlyEndVote, VoteApprove },
		"vote elsewhere":   func(r *AdjustRequest) { r.Vote = VoteApprove },
		"requestedAt":      func(r *AdjustRequest) { r.RequestedAt = tStart },
		"reorder, none":    func(r *AdjustRequest) { r.Kind = KindReorder },
		"reorder, empty":   func(r *AdjustRequest) { r.Kind, r.Order = KindReorder, []string{} },
		"reorder, bad id":  func(r *AdjustRequest) { r.Kind, r.Order = KindReorder, []string{"a b"} },
		"reorder, repeat":  func(r *AdjustRequest) { r.Kind, r.Order = KindReorder, []string{"c-u1", "c-u1"} },
		"order elsewhere":  func(r *AdjustRequest) { r.Order = []string{"c-u1"} },
		"skip, no slot":    func(r *AdjustRequest) { r.BasedOnSlot = nil },
		"slot, bad id":     func(r *AdjustRequest) { r.BasedOnSlot = &SlotRef{ID: "a b", Attempt: 1} },
		"slot, attempt 0":  func(r *AdjustRequest) { r.BasedOnSlot = &SlotRef{ID: "opening"} },
		"slot elsewhere":   func(r *AdjustRequest) { r.Kind = KindPause },
	} {
		req := ok
		mod(&req)
		if _, err := e.ag.Adjust(e.ctx, req); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
			t.Error(name, err)
		}
	}
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "", Location: loc}); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err := e.ag.Agenda(e.ctx, Request{UserID: "u1"}); !errors.Is(err, room4meetingus.ErrInvalidRequest) {
		t.Fatal(err)
	}
}

// TestConcurrentAdjustments: N simultaneous adjustments of one intent,
// all based on the same version: exactly one wins; the others are stale or
// refused, and the log holds exactly one. Run with -count=30.
func TestConcurrentAdjustments(t *testing.T) {
	const n = 8
	for _, kind := range []Kind{KindExtend60, KindPause, KindSkip, KindEarlyEndPropose, KindMasterRelease} {
		t.Run(string(kind), func(t *testing.T) {
			e := started(t)
			v := e.view("u1")
			uid := func(i int) string {
				if kind == KindEarlyEndPropose {
					return []string{"u1", "u2", "u3"}[i%3]
				}
				return "u1"
			}
			results := make([]AdjustResult, n)
			errs := make([]error, n)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					req := AdjustRequest{UserID: uid(i), Location: loc, RequestID: fmt.Sprintf("concurrent-req-%04d", i),
						Kind: kind, BasedOnVersion: v.Timeline.TimelineVersion}
					if slotKind(kind) {
						req.BasedOnSlot = slotRef(v)
					}
					results[i], errs[i] = e.ag.Adjust(e.ctx, req)
				}()
			}
			close(start)
			wg.Wait()
			applied := 0
			for i, r := range results {
				if errs[i] != nil {
					t.Fatal(errs[i])
				}
				switch r.Outcome {
				case OutcomeApplied:
					applied++
				case OutcomeStale, OutcomeRefused:
				default:
					t.Fatal(r)
				}
			}
			if l := e.logRecord(); applied != 1 || len(l.Entries) != 2 || l.Seq != 2 || l.Entries[1].Kind != coreKinds[kind] {
				t.Fatalf("%d applied, log %+v", applied, l)
			}
		})
	}
	t.Run("master_set before the start", func(t *testing.T) {
		e := newEnv(t)
		e.at(-4 * time.Minute)
		for i, u := range []string{"u1", "u2", "u3"} {
			e.join(u, i+1)
		}
		e.deliverAll()
		v := e.view("u1")
		var wg sync.WaitGroup
		var mu sync.Mutex
		applied := 0
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: []string{"u1", "u2", "u3"}[i%3], Location: loc,
					RequestID: fmt.Sprintf("concurrent-master-%04d", i), Kind: KindMasterSet, BasedOnVersion: v.Timeline.TimelineVersion})
				mu.Lock()
				defer mu.Unlock()
				if err == nil && r.Outcome == OutcomeApplied {
					applied++
				}
			}()
		}
		wg.Wait()
		if l := e.logRecord(); applied != 1 || len(l.Entries) != 1 || e.view("u1").Timeline.Master == "" {
			t.Fatal(applied, l)
		}
	})
}

func TestAdjustFailures(t *testing.T) {
	e := started(t)
	e.db.setFault(func(op, key string) error {
		if op == "write" && strings.Contains(key, adjustmentsCollection) {
			return errors.New("write failed")
		}
		return nil
	})
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "failing-request-01", Kind: KindPause}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e.db.setFault(nil)
	e.auth.Set(c.EntryDecision{}, errors.New("authority down"))
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "failing-request-02", Kind: KindPause}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal(err)
	}
	e = started(t)
	e.plan.Set(c.AgendaPlan{}, errors.New("plan down"))
	e.ag.cache.invalidate(loc)
	if r, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "failing-request-03", Kind: KindPause}); err != nil ||
		r.Outcome != OutcomeApplied || r.View.PlanUnavailable || r.View.Timeline.NeedsReview {
		t.Fatal("a frozen pin does not need the live plan (R2-M1)", r, err)
	}
	// Before the start the transaction reads the live plan; the snapshot is cached.
	e = newEnv(t)
	e.at(-4 * time.Minute)
	e.join("u1", 1)
	e.deliverAll()
	e.view("u1")
	e.plan.Set(c.AgendaPlan{}, errors.New("plan down"))
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "failing-request-04", Kind: KindMasterSet}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal("live plan in the transaction", err)
	}
	e.plan.Set(basePlan(20*time.Minute), nil)
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, "/connections/") {
			return errors.New("read failed")
		}
		return nil
	})
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "failing-request-06", Kind: KindMasterSet}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal("the actor's connections read in the transaction (R2-m2)", err)
	}
	e.db.setFault(func(op, key string) error {
		if op == "read" && strings.Contains(key, adjustmentsCollection) {
			return errors.New("read failed")
		}
		return nil
	})
	if _, err := e.ag.Adjust(e.ctx, AdjustRequest{UserID: "u1", Location: loc, RequestID: "failing-request-05", Kind: KindMasterSet}); !errors.Is(err, room4meetingus.ErrServiceUnavailable) {
		t.Fatal("epoch read in the transaction", err)
	}
}

func owners(v View) []string {
	out := []string{}
	for _, p := range v.Timeline.Pending {
		out = append(out, p.OwnerID)
	}
	return out
}
