package room4meetingus

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// pg-two-devices: a member joins on a laptop and a phone; both stay
// connected. A third device is refused too_many_devices (policy) once the
// readback shows both slots connected, and nothing is displaced: no eject,
// no ban, both sessions stay. A slot frees only by the retirement rule.
func TestTwoDevices(t *testing.T) {
	e := newPromptEnv(t)
	e.clk.Set(tStart)
	laptop, phone := e.mustAdmit("u1", 1), e.mustAdmit("u1", 2)
	room := e.gate(1).RoomName
	s1, _ := e.join(laptop), e.join(phone)
	if laptop.RoomURL != phone.RoomURL || e.present(room) != 2 {
		t.Fatal("both devices are in the room")
	}
	if g := e.gate(1); len(g.Credentials) != 2 || g.Credentials[0].Slot == g.Credentials[1].Slot {
		t.Fatalf("%+v", g.Credentials)
	}
	e.clk.Add(reuseAfter) // both tokens expired; the readback decides the slots
	// one readback showing both slots is not proof (presence lags
	// departures): the retryable checking_devices, at most the lag
	third := e.enter("u1", 3)
	if third.Reason != c.ReasonCheckingDevices || third.Class != c.ClassRetry || third.RetryAfter != PresenceDepartureLag ||
		third.Credential.Reveal() != "" {
		t.Fatalf("%+v", third)
	}
	// a readback the lag later showing the same sessions confirms them: the policy too_many_devices
	e.clk.Add(third.RetryAfter)
	third = e.enter("u1", 5)
	if third.Reason != c.ReasonTooManyDevices || third.Class != c.ClassPolicy || third.Credential.Reveal() != "" {
		t.Fatalf("%+v", third)
	}
	if e.present(room) != 2 || e.tr.ejects.Load() != 0 || e.tr.bans.Load() != 0 {
		t.Fatal("a third device displaced one of the first two")
	}
	if s := e.state("u1"); !s.Open || s.Present != 1 { // people, not devices
		t.Fatalf("%+v", s)
	}
	// the laptop leaves: its slot frees by the rule (leave + readback after
	// expiry+F), and a new device takes it
	e.leave(s1)
	e.clk.Add(DefaultConfirmInterval)
	e.tick()
	e.mustAdmit("u1", 4)
	if e.present(room) != 1 || e.tr.ejects.Load() != 0 {
		t.Fatal("the phone was disturbed")
	}
}

// The device-slot rule under Daily's real presence lag (2026-11-13): a
// device that left is still listed for ~30 s, so within the lag a further
// device is refused too_many_devices even though only one is connected, and
// is admitted once the listing ages out. This pins today's behaviour for
// the open owner question (README "Device slots").
func TestDeviceSlotsUnderPresenceLag(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	s1, _ := e.join(e.mustAdmit("u1", 1)), e.join(e.mustAdmit("u1", 2))
	e.clk.Add(reuseAfter)
	e.leave(s1)
	// within the lag the departed laptop is still listed: never the policy
	// refusal (interim ruling, review 2 Q1), the retryable checking_devices
	r := e.enter("u1", 3)
	if r.Reason != c.ReasonCheckingDevices || r.Class != c.ClassRetry || r.RetryAfter <= 0 || r.RetryAfter > PresenceDepartureLag {
		t.Fatalf("within the lag: %+v", r)
	}
	if e.tr.ejects.Load() != 0 || e.tr.bans.Load() != 0 {
		t.Fatal("the newest device displaced one")
	}
	e.clk.Add(r.RetryAfter)
	e.mustAdmit("u1", 4) // the listing aged out: the slot is free
}

// A join event with no leave event (an open connection marker for the
// shown session) confirms the slot at once: too_many_devices on the first
// readback.
func TestDeviceSlotsConfirmedByConnectionFacts(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	s1, s2 := e.join(e.mustAdmit("u1", 1)), e.join(e.mustAdmit("u1", 2))
	e.clk.Add(reuseAfter)
	alias := e.gate(1).Participants[0].Alias
	at := tStart
	e.put(ConnectionsKey(loc, 1, alias), &ConnectionsRecord{Epoch: 1, Alias: alias, Sessions: []SessionFact{
		{SessionID: s1, Slot: 1, JoinAt: &at, JoinReceivedAt: &at, Joins: 1}, {SessionID: s2, Slot: 2, JoinAt: &at, JoinReceivedAt: &at, Joins: 1}}})
	e.editGate(func(g *GateRecord) {
		g.Connections = []ConnectionEntry{{SessionID: s1, Alias: alias, Slot: 1, JoinedAt: at}, {SessionID: s2, Alias: alias, Slot: 2, JoinedAt: at}}
	})
	if r := e.enter("u1", 3); r.Reason != c.ReasonTooManyDevices || r.Class != c.ClassPolicy {
		t.Fatalf("%+v", r)
	}
}

func TestObserveShown(t *testing.T) {
	alias := mustAlias(t, "a1").String()
	sn := func(at time.Time, sessions ...string) presenceSnapshot {
		out := presenceSnapshot{At: at}
		for i, sid := range sessions {
			out.Present = append(out.Present, p.PresentParticipant{SessionID: sid, UserID: p.UserID(mustAlias(t, "a1"), i+1)})
		}
		return out
	}
	left := tStart
	d := &ConnectionsRecord{Sessions: []SessionFact{{SessionID: "s2", LeaveAt: &left}}}
	g := &GateRecord{Shown: []ShownSlot{{Alias: "other", Slot: 1, SessionID: "x", At: tStart}}}
	if !g.observeShown(alias, sn(tStart, "s1"), d) || len(g.Shown) != 2 || g.Shown[1].Left {
		t.Fatalf("%+v", g.Shown)
	}
	if g.observeShown(alias, sn(tStart.Add(-time.Second)), d) { // an older snapshot changes nothing
		t.Fatalf("%+v", g.Shown)
	}
	if g.observeShown(alias, sn(tStart, "s1"), d) { // the same: nothing changed
		t.Fatalf("%+v", g.Shown)
	}
	if !g.observeShown(alias, sn(tStart.Add(time.Second), "s2"), d) || !g.Shown[1].Left || g.proofOf(alias, 1, sn(tStart, "s2")) != proofNone {
		t.Fatalf("a recorded leave never confirms: %+v", g.Shown)
	}
	// a leave delivered after the readback marks the listing too
	g.Shown[1].Left = false
	if !g.noteLeaves(alias, d) || !g.Shown[1].Left || g.noteLeaves(alias, d) {
		t.Fatalf("%+v", g.Shown)
	}
	if g.proofOf(alias, 2, sn(tStart, "s1")) != proofNone || g.proofOf(alias, 1, sn(tStart, "s9")) != proofListed {
		t.Fatal("proof")
	}
	// challenges: one per person, expiring after ChallengeTTL
	g.challengeAt("u1", tStart)
	if g.challenge("u1", tStart.Add(ChallengeTTL-time.Second)) == nil || g.challenge("u1", tStart.Add(ChallengeTTL)) != nil ||
		g.challenge("u2", tStart) != nil {
		t.Fatal("challenge window")
	}
	g.challengeAt("u1", tStart.Add(time.Hour))
	if len(g.Challenges) != 1 || !g.clearChallenge("u1") || g.clearChallenge("u1") {
		t.Fatalf("%+v", g.Challenges)
	}
}

func mustAlias(t *testing.T, seed string) p.Alias {
	t.Helper()
	a, err := p.ParseAlias((seed + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")[:p.AliasLen])
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Review 2 minor 3: a member churning one token (each rejoin displaces the
// last connection, which presence keeps listing for the lag) overflows the
// presence page. The room reads it as "everyone shown": a further device
// waits (checking_devices, never too_many_devices on a partial list),
// another participant remains for a reconnect, and the room is not empty.
func TestTruncatedPresenceReadsAsEveryoneShown(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	e.join(e.mustAdmit("u1", 1))
	e.join(e.mustAdmit("u1", 2))
	churn := e.mustAdmit("u2", 3)
	room := e.gate(1).RoomName
	for range 8*p.MaxRoomConnections + 4 { // over one presence page (daily4meetingus maxPresence)
		if _, err := e.fake.Join(room, churn.Credential.Reveal()); err != nil {
			t.Fatal(err)
		}
	}
	e.clk.Add(time.Second)
	if r := e.enter("u1", 5); r.Reason != c.ReasonCheckingDevices || r.RetryAfter != PresenceDepartureLag {
		t.Fatalf("%+v", r)
	}
	sn, err := e.svc.snapshot(e.ctx, loc, 1, room)
	if err != nil || !sn.Truncated {
		t.Fatal(sn.Truncated, err)
	}
	g := e.gate(1)
	if ok, err := e.svc.othersRemain(e.ctx, loc, 1, &g, sn, "nobody"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	g.EndsAt = sn.At.Add(-time.Minute)
	if e.svc.applyEmptiness(&g, presenceSnapshot{At: sn.At, Truncated: true}); g.EmptySince != nil {
		t.Fatal("a truncated listing emptied the room")
	}
}

// Review 3 D1 (ported TestReview3SwitchDeviceAfterLongCall): a laptop and
// a phone are connected and swept for about 4 minutes; the laptop leaves
// and a third device enters 5 s later. Presence still lists the laptop, but
// a listing older than the person's device check proves nothing: the
// retryable checking_devices, then admitted once the listing ages out. The
// inverse: both really stay connected, so after the check the policy
// too_many_devices; the next attempt opens a new check.
func TestSwitchDeviceAfterLongCall(t *testing.T) {
	for _, laptopLeaves := range []bool{true, false} {
		e := newEnv(t)
		e.clk.Set(tStart)
		laptop, _ := e.join(e.mustAdmit("u1", 1)), e.join(e.mustAdmit("u1", 2))
		e.join(e.mustAdmit("u2", 3))
		for range 12 { // ~4 minutes of normal sweeps
			e.clk.Add(20 * time.Second)
			e.tick()
		}
		if laptopLeaves {
			e.leave(laptop)
		}
		e.clk.Add(5 * time.Second)
		r := e.enter("u1", 4)
		if r.Reason != c.ReasonCheckingDevices || r.Class != c.ClassRetry || r.RetryAfter != PresenceDepartureLag {
			t.Fatalf("leaves=%v: %+v", laptopLeaves, r)
		}
		if len(e.gate(1).Challenges) != 1 {
			t.Fatalf("%+v", e.gate(1).Challenges)
		}
		e.clk.Add(r.RetryAfter)
		r = e.enter("u1", 5)
		if laptopLeaves {
			if r.Outcome != OutcomeAdmitted || len(e.gate(1).Challenges) != 0 {
				t.Fatalf("%+v %+v", r, e.gate(1).Challenges)
			}
			continue
		}
		if r.Reason != c.ReasonTooManyDevices || r.Class != c.ClassPolicy || len(e.gate(1).Challenges) != 0 {
			t.Fatalf("%+v", r)
		}
		if r = e.enter("u1", 6); r.Reason != c.ReasonCheckingDevices { // a new check
			t.Fatalf("%+v", r)
		}
		if e.tr.ejects.Load() != 0 || e.tr.bans.Load() != 0 {
			t.Fatal("a device was displaced")
		}
	}
}
