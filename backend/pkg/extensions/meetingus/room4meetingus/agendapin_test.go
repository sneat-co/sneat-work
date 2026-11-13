package room4meetingus

import (
	"context"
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
	e.mustAdmit("u1", 3)
	if p, _ = pinned(t, e); p.TurnDuration != 3*time.Minute {
		t.Fatal("the pin is frozen from the start", p.TurnDuration)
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

// A product without an agenda pins nothing. R2-M1: a failing plan source
// never blocks entry: the entry is admitted and the existing pin is kept.
func TestAgendaPinWithoutAgendaAndOnError(t *testing.T) {
	e := newEnv(t)
	e.mustAdmit("u1", 1)
	if e.gate(1).AgendaPlan != nil {
		t.Fatal("pinned without an agenda")
	}
	e2, plan := agendaEnv(t)
	plan.Set(c.AgendaPlan{}, errors.New("plan store down"))
	e2.mustAdmit("u1", 1) // creates the epoch with no pin
	if e2.gate(1).AgendaPlan != nil {
		t.Fatal("pinned without a plan")
	}
	e3, plan3 := agendaEnv(t)
	e3.mustAdmit("u1", 1)
	_, pin := pinned(t, e3)
	e3.clk.Add(4 * time.Minute) // T-1m
	plan3.Set(c.AgendaPlan{}, errors.New("plan store down"))
	res := e3.mustAdmit("u2", 2)
	if res.Attempt == AttemptRefusedService {
		t.Fatal("refused_service from the plan path")
	}
	if _, kept := pinned(t, e3); *kept != *pin {
		t.Fatalf("pin replaced: %+v", kept)
	}
	plan3.Set(pinPlan(), nil) // back: the next entry before the start re-pins
	e3.mustAdmit("u1", 3)
	if _, now := pinned(t, e3); !now.PinnedAt.After(pin.PinnedAt) {
		t.Fatal("not re-pinned after recovery")
	}
}

// laggingPlan returns the plan, then runs after (the clock moves on between
// the plan read and tx1).
type laggingPlan struct {
	src   *roomtest.AgendaPlan
	after func()
}

func (l laggingPlan) AgendaPlan(ctx context.Context, tx c.ReadTx, s c.Subject) (c.AgendaPlan, error) {
	p, err := l.src.AgendaPlan(ctx, tx, s)
	l.after()
	return p, err
}

// R2-m1: a plan read before StartsAt whose transaction commits at or after
// StartsAt never replaces the pin; with no pin it still pins.
func TestEntryStraddlingTheStartKeepsThePin(t *testing.T) {
	e, plan := agendaEnv(t)
	e.mustAdmit("u1", 1)
	_, pin := pinned(t, e)
	e.clk.t = tStart.Add(-time.Millisecond)
	edited := pinPlan()
	edited.TurnDuration = time.Minute
	plan.Set(edited, nil)
	b := e.svc.cf.products[product]
	b.Agenda = laggingPlan{src: plan, after: func() { e.clk.t = tStart }}
	e.svc.cf.products[product] = b
	e.mustAdmit("u2", 2)
	if _, kept := pinned(t, e); *kept != *pin {
		t.Fatalf("a straddling entry re-pinned: %+v", kept)
	}
	// no pin yet: the straddling entry pins
	e2, plan2 := agendaEnv(t)
	e2.clk.t = tStart.Add(-time.Millisecond)
	b2 := e2.svc.cf.products[product]
	b2.Agenda = laggingPlan{src: plan2, after: func() { e2.clk.t = tStart }}
	e2.svc.cf.products[product] = b2
	e2.mustAdmit("u1", 1)
	if _, p := pinned(t, e2); !p.PinnedAt.Equal(tStart.Add(-time.Millisecond)) {
		t.Fatalf("%+v", p)
	}
	// an older read never replaces a newer pin
	e3, _ := agendaEnv(t)
	e3.mustAdmit("u1", 1)
	g := e3.gate(1)
	newer := *g.AgendaPlan
	newer.PinnedAt = e3.clk.Now().Add(time.Minute)
	g.AgendaPlan = &newer
	e3.put(EpochKey(loc, 1), &g)
	e3.mustAdmit("u2", 2)
	if _, p := pinned(t, e3); !p.PinnedAt.Equal(newer.PinnedAt) {
		t.Fatal("an older read replaced a newer pin")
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

// PR 79 R3-m3: the plan is read only for a requester tx1 admitted, and
// pinned in tx2: a non-member, an entry before the opening and an entry
// refused by the room cause no plan read.
func TestPlanReadOnlyForAdmittedRequesters(t *testing.T) {
	e, plan := agendaEnv(t)
	e.auth.Decide(func(q c.EntryQuery) (c.EntryDecision, error) {
		if q.UserID == "stranger" {
			return c.EntryDecision{Reason: c.ReasonNotFound}, nil
		}
		return allow(q.UserID, q.At), nil
	})
	if res := e.enter("stranger", 1); res.Reason != c.ReasonNotFound || plan.Calls() != 0 {
		t.Fatalf("%+v calls=%d", res, plan.Calls())
	}
	e.clk.t = tStart.Add(-6 * time.Minute)
	if res := e.enter("u1", 2); res.Reason != c.ReasonOpensLater || plan.Calls() != 0 {
		t.Fatalf("%+v calls=%d", res, plan.Calls())
	}
	e.clk.t = tStart.Add(-5 * time.Minute)
	e.mustAdmit("u1", 3)
	if plan.Calls() != 1 {
		t.Fatal("one plan read per admitted entry", plan.Calls())
	}
	if _, pin := pinned(t, e); !pin.PinnedAt.Equal(e.clk.Now()) {
		t.Fatalf("%+v", pin)
	}
}

// B1: a plan without items keeps its encoding and its hash byte for byte
// (pinned: computed before AgendaPlan.Items existed); items change both.
func TestPlanHashWithoutItemsUnchanged(t *testing.T) {
	const want = `{"MeetingID":"sess1","StartsAt":"2027-01-15T09:00:00Z","EndsAt":"2027-01-15T09:20:00Z","Extension":0,"Opening":60000000000,` +
		`"Closing":120000000000,"TurnDuration":240000000000,"LateTurnDuration":0,"MinTurn":0,"MaxPause":0,"Roster":["c-u1","c-u2"],` +
		`"SpeakingOrder":null,"MasterEligible":null,"Voters":[]}`
	const hash = "966b71601138a652135473e2eebe72096b631032db4b064562f6a29e8bca2abd"
	p := pinPlan()
	if string(encodePlan(p)) != want || PlanHash(p) != hash {
		t.Fatalf("%s %s", encodePlan(p), PlanHash(p))
	}
	p.Items = []c.AgendaItem{}
	if PlanHash(p) != hash {
		t.Fatal("an empty item list is no items")
	}
	p.Items = []c.AgendaItem{{ID: "budget", Title: "Budget", OwnerID: "c-u1", Duration: time.Minute}}
	got, err := PinPlan(p, tStart).Plan()
	if PlanHash(p) == hash || err != nil || len(got.Items) != 1 || got.Items[0] != p.Items[0] {
		t.Fatal("items are part of the plan", got, err)
	}
}
