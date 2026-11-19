package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

func viewerKinds() []c.ParticipantKind { return append(c.ShowKinds(), c.KindViewer) }

// Only a show binding may admit viewers.
func TestConfigViewerKindNeedsShowRoom(t *testing.T) {
	if _, err := New(append(validOpts(), withKinds(viewerKinds()...))...); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("group binding admitting viewers:", err)
	}
	if _, err := New(append(validOpts(), withRoomKind(RoomShow), withKinds(viewerKinds()...))...); err != nil {
		t.Fatal(err)
	}
}

// A viewer is admitted only by a show binding that lists the kind, and gets a
// view-only token; every other kind's token request is unchanged.
func TestViewerAdmissionAndToken(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kinds    []c.ParticipantKind
		kind     c.ParticipantKind
		admitted bool
		viewOnly bool
	}{
		{"viewer listed", viewerKinds(), c.KindViewer, true, true},
		{"viewer not listed", c.ShowKinds(), c.KindViewer, false, false},
		{"host beside viewers", viewerKinds(), c.KindHost, true, false},
		{"organizer beside viewers", viewerKinds(), c.KindOrganizer, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, withRoomKind(RoomShow), withKinds(tc.kinds...))
			e.clk.Set(tStart)
			var mu sync.Mutex
			var reqs []p.TokenRequest
			e.tr.tokenOverride = func(r p.TokenRequest) (p.Credential, error) {
				mu.Lock()
				reqs = append(reqs, r)
				mu.Unlock()
				return e.tr.Transport.IssueEntryToken(context.Background(), r)
			}
			e.auth.Decide(kindDecision(tc.kind))
			if !tc.admitted {
				malformed(t, e.enter("u1", 1))
				e.assertNothingAllocated()
				return
			}
			e.join(e.mustAdmit("u1", 1)) // the fake accepts the (view-only) token
			if len(reqs) != 1 || reqs[0].ViewOnly != tc.viewOnly {
				t.Fatalf("%+v", reqs)
			}
			if pe, ok := func() (ParticipantEntry, bool) { g := e.gate(1); return g.participant("u1") }(); !ok || pe.Kind != string(tc.kind) {
				t.Fatalf("%+v", pe)
			}
		})
	}
}

// A viewer listed on the stage of a show room is never put on air, even
// with a broadcast "yes": Removed, not streamed. The host beside them is.
func TestViewerNeverOnAir(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow), withKinds(viewerKinds()...))
	e.clk.Set(tStart)
	e.auth.Decide(oneDevice(c.KindHost))
	hostSession := e.join(e.mustAdmit("u_host01", 1))
	e.auth.Decide(oneDevice(c.KindViewer))
	e.join(e.mustAdmit("u2", 2))
	for _, uid := range []string{"u_host01", "u2"} {
		if _, err := e.svc.SetConsent(e.ctx, c.ConsentChange{Subject: stageSubject, UserID: uid, Answer: c.ConsentYes, Wording: "broadcast-v1"}); err != nil {
			t.Fatal(err)
		}
	}
	x, f := newStageStream(t, e)
	e.setStage(stageChange(0, "u2", "u_host01"))
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Equal(oa.Layout.OnAir, []string{hostSession}) || !slices.Equal(oa.Removed, []string{"u2"}) {
		t.Fatal(oa, err)
	}
	if s := f.sent(); len(s) != 1 || !slices.Equal(s[0].Layout.OnAir, []string{hostSession}) {
		t.Fatalf("%+v", s)
	}
}

// A per-room cap (c.Schedule.MaxConnections) lowers the provider room, is
// pinned on the epoch and holds on timing readback; a cap above the room
// kind's, or negative, is an invalid schedule.
func TestPerRoomMaxConnections(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind RoomKind
		max  int
		want int // provider max_participants; 0: refused schedule_unavailable
	}{
		{"show default", RoomShow, 0, p.MaxShowConnections},
		{"show demo", RoomShow, 6, 6},
		{"show at cap", RoomShow, p.MaxShowConnections, p.MaxShowConnections},
		{"show over cap", RoomShow, p.MaxShowConnections + 1, 0},
		{"group demo", RoomGroup, 6, 6},
		{"group over cap", RoomGroup, p.MaxGroupConnections + 1, 0},
		{"negative", RoomShow, -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, withRoomKind(tc.kind))
			e.clk.Set(tStart)
			schedule := baseSchedule()
			schedule.MaxConnections = tc.max
			e.sched.Set(schedule, nil)
			if tc.want == 0 {
				if r := e.enter("u1", 1); r.Outcome != OutcomeRefused || r.Reason != c.ReasonScheduleUnavailable {
					t.Fatalf("%+v", r)
				}
				e.assertNothingAllocated()
				return
			}
			e.mustAdmit("u1", 1)
			g := e.gate(1)
			if g.MaxConnections != tc.max {
				t.Fatal(g.MaxConnections)
			}
			room, err := e.tr.Transport.GetRoom(e.ctx, g.RoomName)
			if err != nil || room.Profile.MaxConnections != tc.want {
				t.Fatal(room.Profile, err)
			}
			// Timing readback accepts the per-room value.
			schedule.EndsAt = schedule.EndsAt.Add(time.Hour)
			e.sched.Set(schedule, nil)
			out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(schedule))
			if err != nil || !out.Confirmed {
				t.Fatal(out, err)
			}
			room, err = e.tr.Transport.GetRoom(e.ctx, g.RoomName)
			if err != nil || room.Profile.MaxConnections != tc.want || !room.Profile.ExpiresAt.Equal(closesAt(schedule)) {
				t.Fatal(room.Profile, err)
			}
		})
	}
}

// An epoch keeps the cap it was created with: a timing change of the same
// occurrence keeps the room at 6 even when the schedule now says 8, and the
// moved occurrence's cap applies from the next epoch.
func TestEpochKeepsPinnedCap(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow))
	e.clk.Set(tStart)
	schedule := baseSchedule()
	schedule.MaxConnections = 6
	e.sched.Set(schedule, nil)
	e.mustAdmit("u1", 1)
	first := e.gate(1).RoomName

	schedule.MaxConnections, schedule.EndsAt = 8, schedule.EndsAt.Add(time.Hour)
	e.sched.Set(schedule, nil)
	if out, err := e.svc.ReconcileRoomTiming(e.ctx, subj, closesAt(schedule)); err != nil || !out.Confirmed {
		t.Fatal(out, err)
	}
	if room, err := e.tr.Transport.GetRoom(e.ctx, first); err != nil || room.Profile.MaxConnections != 6 {
		t.Fatal(room.Profile, err)
	}

	moved := schedule
	moved.OccurrenceRevision = "rev2"
	moved.OpensAt, moved.StartsAt, moved.EndsAt = tStart.Add(3*time.Hour), tStart.Add(3*time.Hour+5*time.Minute), tStart.Add(4*time.Hour)
	e.sched.Set(moved, nil)
	if err := e.svc.ScheduleChanged(e.ctx, subj); err != nil {
		t.Fatal(err)
	}
	e.mustAdmit("u1", 2) // the live epoch, on its own times and cap
	if e.room().CurrentEpoch != 1 || e.gate(1).MaxConnections != 6 {
		t.Fatal(e.room().CurrentEpoch, e.gate(1).MaxConnections)
	}
	e.clk.Set(closesAt(schedule))
	if r := e.tick(); r.Closed != 1 {
		t.Fatalf("%+v", r)
	}
	e.clk.Set(moved.OpensAt)
	e.mustAdmit("u1", 3)
	g := e.gate(2)
	if e.room().CurrentEpoch != 2 || g.MaxConnections != 8 || g.OccurrenceRevision != "rev2" {
		t.Fatalf("%+v", g)
	}
	if room, err := e.tr.Transport.GetRoom(e.ctx, g.RoomName); err != nil || room.Profile.MaxConnections != 8 {
		t.Fatal(room.Profile, err)
	}
}

func devices(kind c.ParticipantKind, n int) func(c.EntryQuery) (c.EntryDecision, error) {
	return func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.Kind, d.MaxDevices = kind, n
		return d, nil
	}
}

// A speaker who connected two devices and then re-enters as a viewer loses
// broadcast at once, and every sending device is superseded (not only slot
// 1): the view-only token takes slot 1, nothing of the old polarity stays
// counted.
func TestSpeakerBackToViewerSupersedesEverySlot(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow), withKinds(viewerKinds()...))
	e.clk.Set(tStart)
	e.auth.Decide(oneDevice(c.KindHost))
	e.mustAdmit("u_host01", 9)
	e.acceptTurn("u1")
	e.auth.Decide(devices(c.KindSpeaker, 2))
	e.join(e.mustAdmit("u1", 1))
	e.join(e.mustAdmit("u1", 2))
	if g := e.gate(1); g.activeCredentials("u1") != 2 {
		t.Fatal(g.Credentials)
	}
	if err := e.broadcastGate("u1"); err != nil {
		t.Fatal(err)
	}
	e.auth.Decide(devices(c.KindViewer, 2))
	e.mustAdmit("u1", 3)
	g := e.gate(1)
	pe, _ := g.participant("u1")
	if pe.Kind != string(c.KindSpeaker) || pe.CurrentKind != string(c.KindViewer) || g.activeCredentials("u1") != 1 {
		t.Fatalf("%+v %+v", pe, g.Credentials)
	}
	for _, cr := range g.Credentials {
		if cr.UserID == "u1" && cr.AdmissionID != g.Credentials[len(g.Credentials)-1].AdmissionID && cr.SupersededAt == nil {
			t.Fatalf("not superseded: %+v", cr)
		}
	}
	if last := g.Credentials[len(g.Credentials)-1]; last.Slot != 1 {
		t.Fatalf("%+v", last)
	}
	if err := e.broadcastGate("u1"); !errors.Is(err, c.ErrBroadcastGateDenied) {
		t.Fatal("a viewer kept broadcast:", err)
	}
}

// Only a revealed credential changes the stored kind: a speaker entry whose
// token fails leaves the person a viewer (no broadcast), and a retry
// switches them.
func TestFailedSwitchKeepsKind(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow), withKinds(viewerKinds()...))
	e.clk.Set(tStart)
	e.auth.Decide(oneDevice(c.KindViewer))
	e.join(e.mustAdmit("u1", 1))
	e.acceptTurn("u1")
	e.auth.Decide(oneDevice(c.KindSpeaker))
	e.tr.tokenOverride = func(p.TokenRequest) (p.Credential, error) {
		return p.Credential{}, p.NewError(p.KindInvalidRequest, "issue_entry_token", 400)
	}
	if r := e.enter("u1", 2); r.Outcome != OutcomeRefused {
		t.Fatalf("%+v", r)
	}
	if pe, _ := func() (ParticipantEntry, bool) { g := e.gate(1); return g.participant("u1") }(); pe.CurrentKind != "" {
		t.Fatalf("%+v", pe)
	}
	if err := e.broadcastGate("u1"); !errors.Is(err, c.ErrBroadcastGateDenied) {
		t.Fatal(err)
	}
	e.tr.tokenOverride = nil
	e.mustAdmit("u1", 3)
	if err := e.broadcastGate("u1"); err != nil {
		t.Fatal(err)
	}
}

// oneDevice is kindDecision with AskStage's one device per person.
func oneDevice(kind c.ParticipantKind) func(c.EntryQuery) (c.EntryDecision, error) {
	return func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.Kind, d.MaxDevices = kind, 1
		return d, nil
	}
}

// acceptTurn puts uid on the stage with an accepted turn and a broadcast
// "yes": what the room's speaker gate checks.
func (e *env) acceptTurn(uid string) {
	e.t.Helper()
	st := e.setStage(c.StageChange{Subject: stageSubject, By: "u_host01", OnAir: []string{"u_host01"},
		Prompt: &c.StagePrompt{PromptID: "p1", UserID: uid, QuestionID: "q1"}})
	e.setStage(c.StageChange{Subject: stageSubject, Rev: st.Rev, By: "u_host01", OnAir: []string{"u_host01", uid},
		Turn: &c.StageTurn{UserID: uid, PromptID: "p1", EndsAt: e.clk.Now().Add(time.Minute)}})
	if _, err := e.svc.SetConsent(e.ctx, c.ConsentChange{Subject: stageSubject, UserID: uid, Answer: c.ConsentYes, Wording: "broadcast-v1"}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) broadcastGate(uid string) error {
	return e.db.RunReadonlyTransaction(e.ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		_, err := e.svc.BroadcastGateInTx(ctx, tx, stageSubject, uid)
		return err
	})
}

// A viewer called on for a turn re-enters as a speaker while their viewer
// device is still connected (one device each, presence still showing it):
// the speaker admission takes the slot over at once, its token sends, the
// provider drops the viewer connection when the speaker joins, and the
// broadcast gate and the on-air picture judge the person by the speaker
// admission. Going back to watching switches the same way.
func TestViewerCalledOnAsSpeaker(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow), withKinds(viewerKinds()...))
	e.clk.Set(tStart)
	var mu sync.Mutex
	var reqs []p.TokenRequest
	e.tr.tokenOverride = func(r p.TokenRequest) (p.Credential, error) {
		mu.Lock()
		reqs = append(reqs, r)
		mu.Unlock()
		return e.tr.Transport.IssueEntryToken(context.Background(), r)
	}
	e.auth.Decide(oneDevice(c.KindViewer))
	viewerSession := e.join(e.mustAdmit("u1", 1))
	if err := e.broadcastGate("u1"); !errors.Is(err, c.ErrBroadcastGateDenied) {
		t.Fatal("viewer passed the broadcast gate:", err)
	}
	e.acceptTurn("u1")
	e.clk.Add(2 * time.Second) // well inside the presence departure lag

	e.auth.Decide(oneDevice(c.KindSpeaker))
	speaker := e.mustAdmit("u1", 2)
	g := e.gate(1)
	pe, _ := g.participant("u1")
	if pe.Kind != string(c.KindViewer) || pe.CurrentKind != string(c.KindSpeaker) || len(reqs) != 2 || reqs[1].ViewOnly || reqs[1].Slot != 1 {
		t.Fatalf("%+v %+v", pe, reqs)
	}
	if err := e.broadcastGate("u1"); err != nil {
		t.Fatal("speaker refused by the broadcast gate:", err)
	}
	speakerSession := e.join(speaker)
	if e.fake.Live(g.RoomName) != 1 {
		t.Fatal("the viewer connection was not replaced")
	}
	x, _ := newStageStream(t, e)
	oa, err := x.Sync(e.ctx, stageSubject, mark)
	if err != nil || !slices.Contains(oa.Layout.OnAir, speakerSession) || slices.Contains(oa.Layout.OnAir, viewerSession) {
		t.Fatal(oa, err)
	}

	// back to watching: a view-only token takes the slot over again
	e.clk.Add(2 * time.Second)
	e.auth.Decide(oneDevice(c.KindViewer))
	e.mustAdmit("u1", 3)
	g = e.gate(1)
	pe, _ = g.participant("u1")
	if pe.CurrentKind != "" || !reqs[2].ViewOnly || !g.viewOnly("u1") {
		t.Fatalf("%+v %+v", pe, reqs)
	}
	if err := e.broadcastGate("u1"); !errors.Is(err, c.ErrBroadcastGateDenied) {
		t.Fatal(err)
	}
}

// Without a kind switch, one device per person still waits for presence:
// the slot takeover is only for a switch.
func TestSameKindReentryStillChecksDevices(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow), withKinds(viewerKinds()...))
	e.clk.Set(tStart)
	e.auth.Decide(oneDevice(c.KindViewer))
	e.join(e.mustAdmit("u1", 1))
	e.clk.Add(2 * time.Second)
	if r := e.enter("u1", 2); r.Outcome != OutcomeRefused {
		t.Fatalf("%+v", r)
	}
}

func TestAdmittedPeople(t *testing.T) {
	e := newEnv(t, withRoomKind(RoomShow), withKinds(viewerKinds()...))
	e.clk.Set(tStart)
	if n, err := e.svc.AdmittedPeople(e.ctx, stageSubject); err != nil || n != 0 {
		t.Fatal("no room:", n, err)
	}
	if _, err := e.svc.AdmittedPeople(e.ctx, c.Subject{Product: "unbound", SpaceID: space, MeetingID: meetingID}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	e.auth.Decide(oneDevice(c.KindViewer))
	e.join(e.mustAdmit("u1", 1))
	e.mustAdmit("u2", 2)
	e.acceptTurn("u1")
	e.auth.Decide(oneDevice(c.KindSpeaker))
	e.mustAdmit("u1", 3) // the same person again, as a speaker
	if n, err := e.svc.AdmittedPeople(e.ctx, stageSubject); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	// a second epoch: the same people and one more count once each
	var room RoomRecord
	e.get(RoomKey(loc), &room)
	g := e.gate(1)
	g.Epoch, g.Participants = 2, append(g.Participants, ParticipantEntry{UserID: "u3"})
	e.put(EpochKey(loc, 2), &g)
	room.CurrentEpoch = 3 // epoch 3's gate is missing: skipped
	e.put(RoomKey(loc), &room)
	if n, err := e.svc.AdmittedPeople(e.ctx, stageSubject); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	room.CurrentEpoch = 0
	e.put(RoomKey(loc), &room)
	if _, err := e.svc.AdmittedPeople(e.ctx, stageSubject); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal(err)
	}
	room.CurrentEpoch = 2
	e.put(RoomKey(loc), &room)
	for _, key := range []string{RoomKey(loc).String(), EpochKey(loc, 2).String()} {
		e.db.fault = func(op, k string) error {
			if op == "read" && k == key {
				return errors.New("boom")
			}
			return nil
		}
		if _, err := e.svc.AdmittedPeople(e.ctx, stageSubject); err == nil {
			t.Fatal("read error swallowed:", key)
		}
	}
	e.db.fault = nil
}
