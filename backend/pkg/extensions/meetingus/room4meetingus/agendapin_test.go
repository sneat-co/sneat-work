package room4meetingus

import (
	"errors"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus/roomtest"
)

func pinPlan() c.AgendaPlan {
	return c.AgendaPlan{MeetingID: meetingID, StartsAt: tStart, EndsAt: tStart.Add(20 * time.Minute), Opening: time.Minute,
		Closing: 2 * time.Minute, TurnDuration: 4 * time.Minute, Roster: []string{"c-u1", "c-u2"}, Voters: []string{}}
}

func agendaEnv(t *testing.T) (*env, *roomtest.AgendaPlan) {
	plan := roomtest.NewAgendaPlan(pinPlan())
	e := newEnv(t)
	b := e.svc.cf.products[product]
	b.Agenda = plan
	e.svc.cf.products[product] = b
	return e, plan
}

func pinned(t *testing.T, e *env) (c.AgendaPlan, *PinnedPlan) {
	t.Helper()
	pin := e.gate(1).AgendaPlan
	if pin == nil {
		t.Fatal("no pinned plan")
	}
	p, err := pin.Plan()
	if err != nil || pin.Hash != PlanHash(p) {
		t.Fatalf("pin %+v: %v", pin, err)
	}
	return p, pin
}

// B1: every entry before the start re-pins (latest wins); from the start the pin is frozen.
func TestEntryPinsTheAgendaPlan(t *testing.T) {
	e, plan := agendaEnv(t)
	e.mustAdmit("u1", 1)
	p, pin := pinned(t, e)
	if p.TurnDuration != 4*time.Minute || !pin.PinnedAt.Equal(e.clk.Now()) || p.Voters == nil || p.MasterEligible != nil {
		t.Fatalf("first pin %+v %+v (nil and empty lists must survive)", p, pin)
	}
	e.clk.Add(time.Minute)
	edited := pinPlan()
	edited.TurnDuration = 3 * time.Minute
	plan.Set(edited, nil)
	e.mustAdmit("u2", 2)
	if p, _ = pinned(t, e); p.TurnDuration != 3*time.Minute {
		t.Fatal("latest entry before the start must win", p.TurnDuration)
	}
	e.clk.t = tStart
	edited.TurnDuration = 2 * time.Minute
	plan.Set(edited, nil)
	calls := plan.Calls()
	e.mustAdmit("u1", 3)
	if p, _ = pinned(t, e); p.TurnDuration != 3*time.Minute || plan.Calls() != calls {
		t.Fatal("the pin is frozen from the start and the plan is not read again", p.TurnDuration)
	}
}

// B1: with no pin before the start (no entry), the first entry at or after the start pins.
func TestFirstEntryAfterStartPins(t *testing.T) {
	e, _ := agendaEnv(t)
	e.clk.t = tStart.Add(10 * time.Second)
	e.mustAdmit("u1", 1)
	if _, pin := pinned(t, e); !pin.PinnedAt.Equal(e.clk.Now()) || !pin.Frozen(tStart, e.clk.Now()) {
		t.Fatalf("%+v", pin)
	}
	var none *PinnedPlan
	if none.Frozen(tStart, e.clk.Now()) {
		t.Fatal("no pin is never frozen")
	}
}

// A product without an agenda pins nothing; a plan read error fails the entry (never swallowed).
func TestAgendaPinWithoutAgendaAndOnError(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	if e.gate(1).AgendaPlan != nil {
		t.Fatal("pinned without an agenda")
	}
	e2, plan := agendaEnv(t)
	plan.Set(c.AgendaPlan{}, errors.New("plan store down"))
	res, err := e2.svc.Enter(e2.ctx, EnterRequest{UserID: "u1", Location: loc, RequestID: rid(1), Role: c.RoleParticipant})
	if err == nil && res.Outcome == OutcomeAdmitted {
		t.Fatalf("admitted without a plan: %+v", res)
	}
	e3, plan3 := agendaEnv(t)
	e3.mustAdmit("u1", 1)
	plan3.Set(c.AgendaPlan{}, errors.New("plan store down"))
	res, err = e3.svc.Enter(e3.ctx, EnterRequest{UserID: "u2", Location: loc, RequestID: rid(2), Role: c.RoleParticipant})
	if err == nil && res.Outcome == OutcomeAdmitted {
		t.Fatalf("joined without a plan: %+v", res)
	}
}

func TestPinnedPlanEncoding(t *testing.T) {
	if _, err := (&PinnedPlan{JSON: "{"}).Plan(); err == nil {
		t.Fatal("an undecodable pin must fail closed")
	}
	a, b := pinPlan(), pinPlan()
	b.StartsAt = b.StartsAt.In(time.FixedZone("x", 3600))
	if PlanHash(a) != PlanHash(b) {
		t.Fatal("the hash is of the instant, not its zone")
	}
	b.Roster = append(b.Roster, "c-u3")
	if PlanHash(a) == PlanHash(b) {
		t.Fatal("hash must change with the plan")
	}
	got, _ := PinPlan(a, tStart).Plan()
	if !got.StartsAt.Equal(a.StartsAt) || got.StartsAt.Location() != time.UTC {
		t.Fatal("instants are stored in UTC")
	}
}
