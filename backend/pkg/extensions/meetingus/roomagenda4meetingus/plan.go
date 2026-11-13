package roomagenda4meetingus

import (
	"slices"
	"time"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// Plan bounds (fail closed: a plan outside them is schedule_unavailable).
const (
	maxRoster       = 256
	maxVoters       = 512
	maxWindow       = 24 * time.Hour
	maxExtension    = 60 * time.Minute
	maxSlotDuration = 24 * time.Hour
)

// Slot ids of a built plan. A turn's id is TurnSlotPrefix + the owner's
// contact id.
const (
	OpeningSlotID  = "opening"
	ClosingSlotID  = "closing"
	TurnSlotPrefix = "turn-"
)

// validPlan checks the product's plan for the room at loc. gate is the
// current epoch's gate, nil before the first entry: when present its window
// must equal the plan's (the room and the agenda never disagree about when
// the meeting is).
func validPlan(p c.AgendaPlan, loc room4meetingus.Location, gate *room4meetingus.GateRecord, grace time.Duration) bool {
	durations := []time.Duration{p.Opening, p.Closing, p.TurnDuration, p.LateTurnDuration, p.MinTurn, p.MaxPause}
	for _, d := range durations {
		if d < 0 || d > maxSlotDuration {
			return false
		}
	}
	switch {
	case p.MeetingID != loc.MeetingID, p.StartsAt.IsZero(), !p.EndsAt.After(p.StartsAt), p.EndsAt.Sub(p.StartsAt) > maxWindow,
		p.Extension < 0, p.Extension > maxExtension, p.Opening < grace, p.TurnDuration <= 0,
		gate != nil && (!gate.StartsAt.Equal(p.StartsAt) || !gate.EndsAt.Equal(p.EndsAt)),
		!validIDs(p.Roster, maxRoster, true), !validIDs(p.SpeakingOrder, maxRoster, false),
		!validIDs(p.MasterEligible, maxRoster, true), !validIDs(p.Voters, maxVoters, true):
		return false
	}
	for _, id := range p.MasterEligible {
		if !slices.Contains(p.Roster, id) {
			return false // master eligibility is for roster members only (fail closed)
		}
	}
	for _, id := range p.Roster {
		if p.Voters != nil && !slices.Contains(p.Voters, id) {
			return false // Voters may only add to the roster, never drop a member (PR 79 m4)
		}
	}
	return true
}

func validIDs(ids []string, limit int, unique bool) bool {
	if len(ids) > limit {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !room4meetingus.ValidID(id) || (unique && seen[id]) {
			return false
		}
		seen[id] = true
	}
	return true
}

// buildInput turns a valid plan, the connection evidence (keyed by contact
// id) and the stored adjustments into the core's input at now.
//
//   - Turns: only roster members present at the scheduled start (PresentAtStart
//     on the evidence received by now) get a planned turn, in SpeakingOrder:
//     the product's saved order first, then the deterministic shuffle seeded by
//     the meeting id. Every other roster member is Expected (a late joiner
//     gets LateTurnDuration when they connect).
//   - Opening first, closing last (when Closing > 0).
//   - Voters and MasterEligible: the plan's lists, or the roster when nil, so
//     an observer (anyone connected who is not on the roster) never votes and
//     never holds the master seat unless the plan lists them as a voter.
func buildInput(p c.AgendaPlan, conns map[string][]agenda.Interval, adjs []agenda.Adjustment, grace time.Duration, now time.Time) agenda.Input {
	roster := map[string][]agenda.Interval{}
	for _, id := range p.Roster {
		if ivs, ok := conns[id]; ok {
			roster[id] = ivs
		}
	}
	present := agenda.PresentAtStart(agenda.EvidenceAt(roster, now), p.StartsAt, grace)
	order := agenda.SpeakingOrder(present, p.SpeakingOrder, p.MeetingID)
	slots := []agenda.PlanSlot{{ID: OpeningSlotID, Kind: agenda.KindOpening, Duration: p.Opening}}
	for _, id := range order {
		slots = append(slots, agenda.PlanSlot{ID: TurnSlotPrefix + id, Kind: agenda.KindTurn, Duration: p.TurnDuration, OwnerID: id})
	}
	if p.Closing > 0 {
		slots = append(slots, agenda.PlanSlot{ID: ClosingSlotID, Kind: agenda.KindClosing, Duration: p.Closing})
	}
	expected := []string{}
	for _, id := range p.Roster {
		if !slices.Contains(present, id) {
			expected = append(expected, id)
		}
	}
	voters, masters := p.Voters, p.MasterEligible
	if voters == nil {
		voters = slices.Clone(p.Roster)
	}
	if masters == nil {
		masters = slices.Clone(p.Roster)
	}
	return agenda.Input{Start: p.StartsAt, End: p.EndsAt, Extension: p.Extension, Grace: grace,
		Plan:     agenda.Plan{Slots: slots, LateTurnDuration: p.LateTurnDuration, MaxPause: p.MaxPause, MinTurn: p.MinTurn},
		Expected: expected, Connections: conns, Adjustments: adjs, Voters: voters, MasterEligible: masters, Now: now}
}
