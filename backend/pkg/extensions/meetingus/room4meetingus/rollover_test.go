package room4meetingus

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// A failed provider room (another room under the epoch's name) blocks only
// the entry that found it: the next entry closes the epoch
// (provider_failed) and rolls over to a new epoch under a new name.
func TestRolloverAfterAFailedProviderRoom(t *testing.T) {
	e, _, _ := twoConnected(t)
	first := e.gate(1).RoomName
	e.editGate(func(g *GateRecord) { g.Provider.State = ProviderFailed })
	if s := e.state("u1"); s.Lifecycle != LifecycleOpen {
		t.Fatalf("%+v", s)
	}
	res := e.mustAdmit("u1", 3)
	g := e.gate(2)
	if e.room().CurrentEpoch != 2 || g.RoomName == first || res.RoomURL == "" || g.Provider.State != ProviderReady {
		t.Fatalf("%+v", g)
	}
	if old := e.gate(1); old.State != GateClosing || old.CloseReason != CloseProviderFailed {
		t.Fatalf("%+v", old)
	}
	e.tick()
	e.assertClosed(1, CloseProviderFailed)
	// a closed provider_failed epoch also rolls over (here: already did)
	if r := (&GateRecord{State: GateClosed, CloseReason: CloseProviderFailed}).rollsOver(c.Schedule{}, tStart); r != CloseProviderFailed {
		t.Fatal(r)
	}
	if r := (&GateRecord{State: GateClosed, CloseReason: CloseEnded}).rollsOver(c.Schedule{}, tStart); r != "" {
		t.Fatal(r)
	}
}

// A reconnect goes back through entry: a dropped device whose token
// expired re-enters on its own slot and gets a new token; no token outlives
// the decision's validity or the room's close.
func TestReconnectGoesThroughEntry(t *testing.T) {
	e := newEnv(t)
	e.clk.Set(tStart)
	res := e.mustAdmit("u1", 1)
	room := e.gate(1).RoomName
	s := e.join(res)
	e.leave(s) // network loss
	e.clk.Add(2 * time.Minute)
	if _, err := e.fake.Join(room, res.Credential.Reveal()); err == nil {
		t.Fatal("an expired token reconnected")
	}
	again := e.mustAdmit("u1", 2)
	e.join(again)
	// the decision horizon caps the token: a decision valid for 45 s more
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		d := allow(q.UserID, q.At)
		d.ValidUntil = q.At.Add(c.MinDecisionHorizon + 5*time.Second)
		return d, nil
	})
	capped := e.mustAdmit("u2", 3)
	if capped.CredentialExpiresAt.After(e.clk.Now().Add(c.MinDecisionHorizon + 5*time.Second)) {
		t.Fatalf("%+v", capped)
	}
	// the room close caps it: 50 s before the close
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) { return allow(q.UserID, q.At), nil })
	e.clk.Set(tStart.Add(30*time.Minute - 50*time.Second))
	late := e.mustAdmit("u2", 4) // a reconnect during the extension (u1 is still connected)
	if !late.CredentialExpiresAt.Equal(tStart.Add(30 * time.Minute)) {
		t.Fatalf("%+v", late)
	}
}
