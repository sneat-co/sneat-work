package roomagenda4meetingus

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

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
	// MaxItems bounds a plan's agenda items (follow-up B1).
	MaxItems = 100
	// MaxItemTitleRunes bounds an item's title.
	MaxItemTitleRunes = 200
)

// Slot ids of a built plan. A turn's id is TurnSlotPrefix + the owner's
// contact id.
const (
	OpeningSlotID  = "opening"
	ClosingSlotID  = "closing"
	TurnSlotPrefix = "turn-"
	// ItemSlotPrefix + an item's id is the id of its topic slot (B1).
	ItemSlotPrefix = "item-"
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
	// Turns are optional when the plan has items (B1): TurnDuration 0 means no
	// turns at all, so no late turns either. The opening must cover Grace only
	// when there are turns (the population present at the start must be final
	// before the first one).
	turns := p.TurnDuration > 0
	switch {
	case p.MeetingID != loc.MeetingID, p.StartsAt.IsZero(), !p.EndsAt.After(p.StartsAt), p.EndsAt.Sub(p.StartsAt) > maxWindow,
		p.Extension < 0, p.Extension > maxExtension, turns && p.Opening < grace, !turns && (len(p.Items) == 0 || p.LateTurnDuration > 0),
		!validItems(p),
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

// validItems checks the plan's agenda items (B1): at most MaxItems; valid,
// unique ids; titles of at most MaxItemTitleRunes runes, valid UTF-8 in
// NFC, without control characters; an owner that is empty, on the roster
// or a listed voter (the mentor); durations > 0 and at most a slot's bound;
// and, with items, the whole plan (opening, a turn for every roster member,
// the items, the closing) no longer than the session (fail closed: the turn
// count is not known before the start, so every roster member counts).
func validItems(p c.AgendaPlan) bool {
	if len(p.Items) == 0 {
		return true
	}
	if len(p.Items) > MaxItems {
		return false
	}
	ids := map[string]bool{}
	total := p.Opening + p.Closing + time.Duration(len(p.Roster))*p.TurnDuration
	for _, it := range p.Items {
		switch {
		case !room4meetingus.ValidID(it.ID), ids[it.ID], !validTitle(it.Title), it.Duration <= 0, it.Duration > maxSlotDuration,
			it.OwnerID != "" && !slices.Contains(p.Roster, it.OwnerID) && !slices.Contains(p.Voters, it.OwnerID):
			return false
		}
		ids[it.ID] = true
		total += it.Duration
	}
	return total <= p.EndsAt.Sub(p.StartsAt)
}

func validTitle(s string) bool {
	if utf8.RuneCountInString(s) > MaxItemTitleRunes || !utf8.ValidString(s) || !norm.NFC.IsNormalString(s) {
		return false
	}
	return !strings.ContainsFunc(s, unicode.IsControl)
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
//   - Opening first (when Opening > 0), then the turns, then the plan's items
//     as topics (slot id ItemSlotPrefix + the item id, with its title and
//     owner), closing last (when Closing > 0).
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
	var slots []agenda.PlanSlot
	if p.Opening > 0 {
		slots = append(slots, agenda.PlanSlot{ID: OpeningSlotID, Kind: agenda.KindOpening, Duration: p.Opening})
	}
	if p.TurnDuration > 0 { // a plan without turns has items (validPlan)
		for _, id := range order {
			slots = append(slots, agenda.PlanSlot{ID: TurnSlotPrefix + id, Kind: agenda.KindTurn, Duration: p.TurnDuration, OwnerID: id})
		}
	}
	for _, it := range p.Items {
		slots = append(slots, agenda.PlanSlot{ID: ItemSlotPrefix + it.ID, Kind: agenda.KindTopic, Duration: it.Duration, OwnerID: it.OwnerID, Title: it.Title})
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
