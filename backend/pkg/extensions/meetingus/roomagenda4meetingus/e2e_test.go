package roomagenda4meetingus

import (
	"slices"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
)

func wireAt(d time.Duration) string { return tStart.Add(d).Format("2006-01-02T15:04:05.000Z") }

func slotByID(t *testing.T, v View, id string, attempt int) agenda.TimelineSlot {
	t.Helper()
	for _, s := range v.Timeline.Slots {
		if s.ID == id && s.Attempt == attempt {
			return s
		}
	}
	t.Fatalf("no slot %s/%d in %+v", id, attempt, v.Timeline.Slots)
	return agenda.TimelineSlot{}
}

func refusedWith(t *testing.T, res AdjustResult, reason string) {
	t.Helper()
	if res.Outcome != OutcomeRefused || res.Reason != reason {
		t.Fatalf("want refused %s, got %s %s", reason, res.Outcome, res.Reason)
	}
}

// TestEndToEndThreeMembers: three members enter and join through the
// provider fake (webhooks delivered to the feed), a mentor joins as an
// observer, and the meeting runs: master, a skip, a done, an extend, a
// pause/resume and an approved early end. The DTO is asserted at each instant.
func TestEndToEndThreeMembers(t *testing.T) {
	e := newEnv(t)
	e.at(-4 * time.Minute)
	for i, u := range []string{"u1", "u2", "u3", "mentor1"} {
		e.join(u, i+1)
	}
	e.deliverAll()
	order := agenda.SpeakingOrder([]string{"c-u1", "c-u2", "c-u3"}, nil, meetingID)
	owner := map[string]string{"c-u1": "u1", "c-u2": "u2", "c-u3": "u3"}
	first, second, third := order[0], order[1], order[2]

	// T-4m: not started; three planned turns in the shuffle seeded by the
	// meeting id; the mentor is an observer with nothing to do but watch
	v := e.view("u1")
	tl := v.Timeline
	if tl.Phase != agenda.PhaseNotStarted || len(tl.Slots) != 5 || tl.Slots[0].ID != OpeningSlotID || tl.Slots[4].ID != ClosingSlotID ||
		tl.Slots[1].OwnerID != first || tl.Slots[2].OwnerID != second || tl.Slots[3].OwnerID != third ||
		!slices.Equal(tl.Observers, []string{"c-mentor1"}) || v.Viewer.ParticipantID != "c-u1" ||
		*v.Allowed != (Allowed{MasterSet: true}) {
		t.Fatalf("T-4m: %+v %+v", tl, v.Allowed)
	}
	if mv := e.view("mentor1"); *mv.Allowed != (Allowed{}) || mv.Viewer.ParticipantID != "c-mentor1" {
		t.Fatalf("observer allowed %+v", mv.Allowed)
	}
	refusedWith(t, e.adjust("mentor1", KindMasterSet), string(agenda.ErrNotEligible))

	// T+0: u1 takes the master seat; a second taker acted on a view with a
	// free seat: stale (m1), with the fresh view
	e.at(0)
	if v = e.applied("u1", KindMasterSet); v.Timeline.Master != "c-u1" || v.Allowed.MasterSet || !v.Allowed.MasterRelease {
		t.Fatalf("T+0 %+v", v)
	}
	if r := e.adjust("u2", KindMasterSet); r.Outcome != OutcomeStale || r.View.Timeline.Master != "c-u1" {
		t.Fatalf("second master %+v", r)
	}

	// T+61: the first turn runs (provisional until T+90)
	e.at(61 * time.Second)
	v = e.view("u1")
	if v.Timeline.Speaker != first || !v.Timeline.Provisional || !v.Allowed.Skip || !v.Allowed.Extend60 || !v.Allowed.Pause ||
		!v.Allowed.Reorder || v.Allowed.Resume || v.Allowed.Done != (first == "c-u1") {
		t.Fatalf("T+61 %+v %+v", v.Timeline.Speaker, v.Allowed)
	}
	if sv := e.view(owner[first]); !sv.Allowed.Done {
		t.Fatal("the speaker may end their own turn")
	}

	// T+90: the master skips the first turn
	e.at(90 * time.Second)
	v = e.applied("u1", KindSkip)
	if s := slotByID(t, v, TurnSlotPrefix+first, 1); s.Status != agenda.StatusSkipped || s.End == nil || *s.End != wireAt(90*time.Second) ||
		v.Timeline.Speaker != second {
		t.Fatalf("T+90 %+v speaker %s", s, v.Timeline.Speaker)
	}

	// T+100: the master extends the second turn once
	e.at(100 * time.Second)
	v = e.applied("u1", KindExtend60)
	if s := slotByID(t, v, TurnSlotPrefix+second, 1); !s.Extended || *s.End != wireAt(90*time.Second+4*time.Minute+agenda.ExtensionDuration) || v.Allowed.Extend60 {
		t.Fatalf("T+100 %+v", s)
	}
	refusedWith(t, e.adjust("u1", KindExtend60), string(agenda.ErrAlreadyExtended))

	// T+120: pause; the pause holds at most MaxPause; T+150: resume
	e.at(120 * time.Second)
	v = e.applied("u1", KindPause)
	if !v.Timeline.Paused || *v.Timeline.PausedAt != wireAt(120*time.Second) || *v.Timeline.PauseEndsAt != wireAt(270*time.Second) ||
		!v.Allowed.Resume || v.Allowed.Pause {
		t.Fatalf("T+120 %+v", v.Timeline)
	}
	refusedWith(t, e.adjust("u2", KindResume), string(agenda.ErrNotMaster))
	e.at(150 * time.Second)
	if v = e.applied("u1", KindResume); v.Timeline.Paused || v.Timeline.PauseEndsAt != nil {
		t.Fatalf("T+150 %+v", v.Timeline)
	}

	// T+170: the second speaker is done; the third speaks at once
	e.at(170 * time.Second)
	refusedWith(t, e.adjust(owner[third], KindDone), string(agenda.ErrNotSpeaker))
	v = e.applied(owner[second], KindDone)
	if s := slotByID(t, v, TurnSlotPrefix+second, 1); s.Status != agenda.StatusDone || !s.Truncated || v.Timeline.Speaker != third {
		t.Fatalf("T+170 %+v speaker %s", s, v.Timeline.Speaker)
	}

	// T+200: u2 proposes to end early; the mentor may not vote; u1 and u3 approve
	e.at(200 * time.Second)
	v = e.applied("u2", KindEarlyEndPropose)
	if len(v.Timeline.EarlyEnds) != 1 || v.Timeline.EarlyEnds[0].Outcome != agenda.EarlyEndPending ||
		!slices.Equal(slices.Sorted(slices.Values(v.Timeline.EarlyEnds[0].Voters)), []string{"c-u1", "c-u2", "c-u3"}) || v.Allowed.EarlyEndVote || v.Allowed.EarlyEndPropose {
		t.Fatalf("T+200 %+v %+v", v.Timeline.EarlyEnds, v.Allowed)
	}
	if mv := e.view("mentor1"); mv.Allowed.EarlyEndVote {
		t.Fatal("observer may vote")
	}
	refusedWith(t, e.adjust("mentor1", KindEarlyEndVote), string(agenda.ErrNotVoter))
	e.at(210 * time.Second)
	if uv := e.view("u1"); !uv.Allowed.EarlyEndVote {
		t.Fatal("u1 may vote")
	}
	e.applied("u1", KindEarlyEndVote)
	e.at(220 * time.Second)
	v = e.applied("u3", KindEarlyEndVote)
	ee := v.Timeline.EarlyEnds[0]
	if ee.ApprovedAt == nil || *ee.ApprovedAt != wireAt(220*time.Second) || ee.EffectiveAt != nil || v.Timeline.Phase != agenda.PhaseStructured {
		t.Fatalf("T+220 %+v", ee)
	}
	// effective at approvedAt + Grace, never backdated
	e.at(250 * time.Second)
	v = e.view("u1")
	ee = v.Timeline.EarlyEnds[0]
	if ee.Outcome != agenda.EarlyEndApproved || *ee.EffectiveAt != wireAt(250*time.Second) || v.Timeline.Phase != agenda.PhaseInformal ||
		v.Timeline.StructuredEndedBy != "early_end" || *v.Timeline.StructuredEnd != wireAt(250*time.Second) || v.Allowed.Skip {
		t.Fatalf("T+250 %+v phase %s", ee, v.Timeline.Phase)
	}
	if l := e.logRecord(); l.Seq != 9 || len(l.Entries) != 9 {
		t.Fatalf("log %+v", l)
	}
}
