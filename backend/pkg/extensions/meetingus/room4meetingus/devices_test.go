package room4meetingus

import (
	"testing"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// pg-two-devices: a member joins on a laptop and a phone; both stay
// connected. A third device is refused too_many_devices (policy) once the
// readback shows both slots connected, and nothing is displaced: no eject,
// no ban, both sessions stay. A slot frees only by the retirement rule.
func TestTwoDevices(t *testing.T) {
	e := newEnv(t)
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
	third := e.enter("u1", 3)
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
