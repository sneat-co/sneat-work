package roomagenda4meetingus

// Follow-up B1: agenda items in the product's plan (topic slots).

import (
	"fmt"
	"strings"
	"testing"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

func items() []c.AgendaItem {
	return []c.AgendaItem{{ID: "budget", Title: "Budget", OwnerID: "c-u1", Duration: 5 * time.Minute},
		{ID: "hiring", Title: "Hiring", Duration: 4 * time.Minute},
		{ID: "aob", Title: "Any other business", OwnerID: "c-mentor1", Duration: 3 * time.Minute}}
}

// itemsPlan: an items-only plan (no turns) whose last item is the mentor's.
func itemsPlan() c.AgendaPlan {
	p := basePlan(20 * time.Minute)
	p.TurnDuration, p.LateTurnDuration = 0, 0
	p.Voters = []string{"c-u1", "c-u2", "c-u3", "c-mentor1"}
	p.Items = items()
	return p
}

func TestValidPlanItems(t *testing.T) {
	mixed := basePlan(20 * time.Minute) // 1 + 3 x 4 + 2 = 15 minutes, 5 left
	mixed.Items = []c.AgendaItem{{ID: "a", Title: strings.Repeat("é", MaxItemTitleRunes), Duration: 3 * time.Minute}, {ID: "b", OwnerID: "c-u2", Duration: 2 * time.Minute}}
	only := itemsPlan()
	noOpening := itemsPlan()
	noOpening.Opening = 0 // no turns: the opening need not cover Grace
	exact := itemsPlan()
	exact.Items[0].Duration = 10 * time.Minute // the plan fills the session exactly
	for name, p := range map[string]c.AgendaPlan{"mixed": mixed, "items only": only, "no opening": noOpening, "exact": exact} {
		if !validPlan(p, loc, nil, Grace) {
			t.Error(name)
		}
	}
	many := make([]c.AgendaItem, MaxItems+1)
	for i := range many {
		many[i] = c.AgendaItem{ID: fmt.Sprintf("i%d", i), Duration: time.Second}
	}
	for name, mod := range map[string]func(p *c.AgendaPlan){
		"too many":        func(p *c.AgendaPlan) { p.Items = many },
		"bad id":          func(p *c.AgendaPlan) { p.Items[0].ID = "a b" },
		"empty id":        func(p *c.AgendaPlan) { p.Items[0].ID = "" },
		"duplicate id":    func(p *c.AgendaPlan) { p.Items[1].ID = p.Items[0].ID },
		"long title":      func(p *c.AgendaPlan) { p.Items[0].Title = strings.Repeat("x", MaxItemTitleRunes+1) },
		"not NFC":         func(p *c.AgendaPlan) { p.Items[0].Title = "Café" },
		"control":         func(p *c.AgendaPlan) { p.Items[0].Title = "a\nb" },
		"bad utf-8":       func(p *c.AgendaPlan) { p.Items[0].Title = "a\xffb" },
		"stranger owner":  func(p *c.AgendaPlan) { p.Items[0].OwnerID = "c-stranger" },
		"zero duration":   func(p *c.AgendaPlan) { p.Items[0].Duration = 0 },
		"huge duration":   func(p *c.AgendaPlan) { p.Items[0].Duration = maxSlotDuration + time.Second },
		"too long":        func(p *c.AgendaPlan) { p.Items[0].Duration = 10*time.Minute + time.Second },
		"late turns only": func(p *c.AgendaPlan) { p.LateTurnDuration = time.Minute },
		"no items":        func(p *c.AgendaPlan) { p.Items = []c.AgendaItem{} },
	} {
		p := itemsPlan()
		p.Items = items()
		mod(&p)
		if validPlan(p, loc, nil, Grace) {
			t.Error(name)
		}
	}
	short := mixed
	short.Opening = Grace - time.Second // with turns the opening still covers Grace
	over := mixed
	over.Items = append(over.Items, c.AgendaItem{ID: "c", Duration: time.Second}) // the turns count for every roster member
	mentorOwner := mixed
	mentorOwner.Items = []c.AgendaItem{{ID: "a", OwnerID: "c-mentor1", Duration: time.Minute}} // not a listed voter here
	for name, p := range map[string]c.AgendaPlan{"short opening": short, "over the session": over, "unlisted mentor": mentorOwner} {
		if validPlan(p, loc, nil, Grace) {
			t.Error(name)
		}
	}
	if p := itemsPlan(); !validPlan(p, loc, nil, Grace) || p.Items[2].OwnerID != "c-mentor1" {
		t.Fatal("a listed voter (the mentor) may own an item")
	}
}

func TestBuildInputItems(t *testing.T) {
	conns := map[string][]agenda.Interval{"c-u1": {{Start: tStart.Add(-time.Minute)}}}
	mixed := basePlan(20 * time.Minute)
	mixed.Items = items()[:2]
	mixed.Items[1].Duration = time.Minute
	noOpening := itemsPlan()
	noOpening.Opening, noOpening.Closing = 0, 0
	for _, tc := range []struct {
		p    c.AgendaPlan
		want string
	}{
		{mixed, "opening/opening turn-c-u1/turn/c-u1 item-budget/topic/c-u1/Budget item-hiring/topic//Hiring closing/closing"},
		{itemsPlan(), "opening/opening item-budget/topic/c-u1/Budget item-hiring/topic//Hiring item-aob/topic/c-mentor1/Any other business closing/closing"},
		{noOpening, "item-budget/topic/c-u1/Budget item-hiring/topic//Hiring item-aob/topic/c-mentor1/Any other business"},
	} {
		in := buildInput(tc.p, conns, nil, Grace, tStart.Add(time.Minute))
		var got []string
		for _, s := range in.Plan.Slots {
			g := s.ID + "/" + string(s.Kind)
			if s.Kind == agenda.KindTurn || s.Kind == agenda.KindTopic {
				g += "/" + s.OwnerID
			}
			if s.Title != "" {
				g += "/" + s.Title
			}
			got = append(got, g)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("got  %s\nwant %s", strings.Join(got, " "), tc.want)
		}
		if _, err := agenda.Compute(in); err != nil {
			t.Error(err)
		}
	}
}

// itemsStarted: the items-only plan, everyone present, u1 master, the first
// item (u1's) running.
func itemsStarted(t *testing.T) *env {
	e := newEnv(t)
	e.plan.Set(itemsPlan(), nil)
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

// TestItemAdjustments: skip, extend_60 and done apply to topics through the
// endpoint; the core's rules and the budgets apply.
func TestItemAdjustments(t *testing.T) {
	e := itemsStarted(t)
	if v := e.view("u2"); curID(v) != "item-budget" || v.Timeline.Speaker != "c-u1" || v.Allowed.Done {
		t.Fatal(curID(v), v.Timeline.Speaker, v.Allowed)
	}
	if r := e.adjust("u2", KindDone); r.Outcome != OutcomeRefused || r.Reason != string(agenda.ErrNotSpeaker) {
		t.Fatal("only the owner (connected) closes their item", r)
	}
	e.applied("u1", KindExtend60)
	if r := e.adjust("u1", KindExtend60); r.Reason != string(agenda.ErrAlreadyExtended) {
		t.Fatal(r)
	}
	v := e.applied("u1", KindSkip)
	if curID(v) != "item-hiring" || v.Timeline.Speaker != "" {
		t.Fatal(curID(v), v.Timeline.Speaker)
	}
	if r := e.adjust("u2", KindDone); r.Reason != string(agenda.ErrNotMaster) {
		t.Fatal("an ownerless item is closed by the master", r)
	}
	v = e.applied("u1", KindDone)
	if curID(v) != "item-aob" || v.Timeline.Speaker != "c-mentor1" || !e.view("mentor1").Allowed.Done {
		t.Fatal(curID(v), v.Timeline.Speaker)
	}
	if n := len(e.logRecord().Entries); n != 4 { // master_set, extend, skip, done
		t.Fatal(n)
	}
}

func curID(v View) string { return v.Timeline.Slots[v.Timeline.CurrentIndex].ID }

// TestWireItemsGolden pins a timeline with agenda items (B1): topic slots
// "item-<id>" carry kind, title and owner; and topic adjustments.
func TestWireItemsGolden(t *testing.T) {
	e := itemsStarted(t)
	v := fresh(e, "u2")
	refused := e.adjust("u2", KindDone)
	skipped := e.adjust("u1", KindSkip)
	golden(t, "agenda-view-items-wire.json", struct {
		View    View       `json:"view"`
		Refused AdjustWire `json:"doneRefused"`
		Skipped AdjustWire `json:"skipApplied"`
	}{v, refused.Wire(), skipped.Wire()})
}
