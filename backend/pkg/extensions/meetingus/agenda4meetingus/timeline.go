package agenda4meetingus

import "time"

// wireTime is the fixed RFC 3339 UTC layout of every instant on the wire
// (millisecond precision, always UTC "Z").
const wireTime = "2006-01-02T15:04:05.000Z"

// Timeline is the JSON wire shape of a Result for a thin client: instants are
// RFC 3339 UTC strings (null when absent), durations are integer milliseconds
// with an "Ms" suffix, ordering is stable (slots in start order, rejections
// and not-yet-effective adjustments by input index). The client can run its own
// currentStep(timeline, now): while paused, evaluate at EffectiveNow (= PausedAt):
// every slot time is frozen there (projected as if resumed at PausedAt) and shifts
// once, on resume. SlotRemainingMs already accounts for the anchored closing.
type Timeline struct {
	ServerNow          string   `json:"serverNow"`
	EffectiveNow       string   `json:"effectiveNow"`
	Phase              Phase    `json:"phase"`
	Provisional        bool     `json:"provisional"`
	TimelineVersion    int64    `json:"timelineVersion"`
	NeedsReview        bool     `json:"needsReview"`
	ReviewReasons      []string `json:"reviewReasons"`
	Paused             bool     `json:"paused"`
	PausedAt           *string  `json:"pausedAt"`
	PauseEndsAt        *string  `json:"pauseEndsAt"`
	Master             string   `json:"master"`
	CurrentIndex       int      `json:"currentIndex"`
	Speaker            string   `json:"speaker"`
	SlotElapsedMs      int64    `json:"slotElapsedMs"`
	SlotRemainingMs    int64    `json:"slotRemainingMs"`
	MeetingElapsedMs   int64    `json:"meetingElapsedMs"`
	MeetingRemainingMs int64    `json:"meetingRemainingMs"`
	Informal           bool     `json:"informal"`
	StructuredEnd      *string  `json:"structuredEnd"`
	StructuredEndedBy  string   `json:"structuredEndedBy"`
	ExtensionEnd       string   `json:"extensionEnd"`
	// ScheduledEnd is the plan's end (the structured part never runs past it).
	ScheduledEnd string `json:"scheduledEnd"`
	// Next is the first pending turn or topic (the next speaker or item), null
	// when none; kind and title are set for a topic only.
	Next            *PendingTurnDTO    `json:"next"`
	Slots           []TimelineSlot     `json:"slots"`
	Pending         []PendingTurnDTO   `json:"pending"`
	EarlyEnds       []TimelineEarlyEnd `json:"earlyEnds"`
	Unscheduled     []string           `json:"unscheduled"`
	Rejected        []RejectionDTO     `json:"rejected"`
	NotYetEffective []int              `json:"notYetEffective"`
	WaitingFor      []string           `json:"waitingFor"`
	WaitingUntil    *string            `json:"waitingUntil"`
	WaitingReason   WaitReason         `json:"waitingReason"`
	Expected        []TimelineExpected `json:"expected"`
	Observers       []string           `json:"observers"`
}

// TimelineExpected is an expected member and their state on the wire.
type TimelineExpected struct {
	ID    string        `json:"id"`
	State ExpectedState `json:"state"`
}

// TimelineSlot is one slot instance on the wire.
type TimelineSlot struct {
	ID      string   `json:"id"`
	Kind    SlotKind `json:"kind"`
	OwnerID string   `json:"ownerId"`
	// Title is the plan slot's title, omitted when empty.
	Title       string     `json:"title,omitempty"`
	Attempt     int        `json:"attempt"`
	Late        bool       `json:"late"`
	PlannedMs   int64      `json:"plannedMs"`
	Extended    bool       `json:"extended"`
	Status      SlotStatus `json:"status"`
	Start       *string    `json:"start"`
	End         *string    `json:"end"`
	Truncated   bool       `json:"truncated"`
	SkipReason  string     `json:"skipReason"`
	Provisional bool       `json:"provisional"`
	// ProvisionalUntil is when a provisional slot becomes final (null otherwise).
	ProvisionalUntil *string `json:"provisionalUntil"`
	Final            bool    `json:"final"`
}

// PendingTurnDTO is a pending turn on the wire, or (in Timeline.Next only) a
// pending topic: Kind is set for a non-turn only, Title when non-empty, so a
// turn's bytes are unchanged.
type PendingTurnDTO struct {
	SlotID  string   `json:"slotId"`
	OwnerID string   `json:"ownerId"`
	Kind    SlotKind `json:"kind,omitempty"`
	Title   string   `json:"title,omitempty"`
}

// TimelineEarlyEnd is an end-early request on the wire.
type TimelineEarlyEnd struct {
	RequestedAt string          `json:"requestedAt"`
	RequestedBy string          `json:"requestedBy"`
	LapsesAt    string          `json:"lapsesAt"`
	Voters      []string        `json:"voters"`
	Approvals   []string        `json:"approvals"`
	Outcome     EarlyEndOutcome `json:"outcome"`
	ApprovedAt  *string         `json:"approvedAt"`
	EffectiveAt *string         `json:"effectiveAt"`
	DeclinedBy  string          `json:"declinedBy"`
	DeclinedAt  *string         `json:"declinedAt"`
}

// RejectionDTO is a rejected adjustment on the wire. Kind is the client
// vocabulary (WireKind); Vote is approve or decline for an early_end_vote.
type RejectionDTO struct {
	Index int    `json:"index"`
	Seq   int    `json:"seq"`
	Kind  string `json:"kind"`
	Vote  string `json:"vote,omitempty"`
	Err   Error  `json:"err"`
}

// Client vocabulary of the adjustments that differ from the core's kinds
// (M2, 2026-11-13: request kinds, allowed keys and rejected kinds are one
// vocabulary). Approve and decline are one client kind with a vote.
const (
	WireExtend60        = "extend_60"
	WireEarlyEndPropose = "early_end_propose"
	WireEarlyEndVote    = "early_end_vote"
	VoteApprove         = "approve"
	VoteDecline         = "decline"
)

// WireKind is the client kind (and vote) of a core adjustment kind.
func WireKind(k AdjustmentKind) (kind, vote string) {
	switch k {
	case AdjExtend:
		return WireExtend60, ""
	case AdjEndEarlyRequest:
		return WireEarlyEndPropose, ""
	case AdjEndEarlyApprove:
		return WireEarlyEndVote, VoteApprove
	case AdjEndEarlyDecline:
		return WireEarlyEndVote, VoteDecline
	}
	return string(k), ""
}

func wire(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := t.UTC().Format(wireTime)
	return &s
}

func ms(d time.Duration) int64 { return d.Milliseconds() }

// Timeline converts the result to its JSON wire shape.
func (r Result) Timeline() Timeline {
	t := Timeline{ServerNow: *wire(r.Now), EffectiveNow: *wire(r.EffectiveNow), Phase: r.Phase, Provisional: r.Provisional, TimelineVersion: r.Version, NeedsReview: r.NeedsReview,
		ReviewReasons: r.ReviewReasons, Paused: r.Paused, PausedAt: wire(r.PausedAt), PauseEndsAt: wire(r.PauseEndsAt), Master: r.Master,
		CurrentIndex: r.CurrentIndex, Speaker: r.Speaker, SlotElapsedMs: ms(r.SlotElapsed), SlotRemainingMs: ms(r.SlotRemaining),
		MeetingElapsedMs: ms(r.MeetingElapsed), MeetingRemainingMs: ms(r.MeetingRemaining), Informal: r.Informal,
		StructuredEnd: wire(r.StructuredEnd), StructuredEndedBy: r.StructuredEndedBy, ExtensionEnd: *wire(r.ExtensionEnd), ScheduledEnd: *wire(r.ScheduledEnd),
		Slots: []TimelineSlot{}, Pending: []PendingTurnDTO{}, EarlyEnds: []TimelineEarlyEnd{}, Unscheduled: r.Unscheduled,
		Rejected: []RejectionDTO{}, NotYetEffective: r.NotYetEffective}
	for _, s := range r.Slots {
		t.Slots = append(t.Slots, TimelineSlot{ID: s.ID, Kind: s.Kind, OwnerID: s.OwnerID, Title: s.Title, Attempt: s.Attempt, Late: s.Late,
			PlannedMs: ms(s.Planned), Extended: s.Extended, Status: s.Status, Start: wire(s.Start), End: wire(s.End),
			Truncated: s.Truncated, SkipReason: s.SkipReason, Provisional: s.Provisional, ProvisionalUntil: wire(s.ProvisionalUntil), Final: s.Final})
	}
	for _, p := range r.Pending {
		t.Pending = append(t.Pending, PendingTurnDTO{SlotID: p.SlotID, OwnerID: p.OwnerID})
	}
	if r.Next != nil {
		n := PendingTurnDTO{SlotID: r.Next.SlotID, OwnerID: r.Next.OwnerID, Title: r.Next.Title}
		if r.Next.Kind != KindTurn {
			n.Kind = r.Next.Kind
		}
		t.Next = &n
	}
	for _, e := range r.EarlyEnds {
		t.EarlyEnds = append(t.EarlyEnds, TimelineEarlyEnd{RequestedAt: *wire(e.RequestedAt), RequestedBy: e.RequestedBy,
			LapsesAt: *wire(e.LapsesAt), Voters: e.Voters, Approvals: e.Approvals, Outcome: e.Outcome, ApprovedAt: wire(e.ApprovedAt), EffectiveAt: wire(e.EffectiveAt),
			DeclinedBy: e.DeclinedBy, DeclinedAt: wire(e.DeclinedAt)})
	}
	for _, x := range r.Rejected {
		k, v := WireKind(x.Kind)
		t.Rejected = append(t.Rejected, RejectionDTO{Index: x.Index, Seq: x.Seq, Kind: k, Vote: v, Err: x.Err})
	}
	t.WaitingFor, t.Observers = []string{}, r.Observers
	if r.Waiting != nil {
		t.WaitingFor, t.WaitingUntil, t.WaitingReason = r.Waiting.For, wire(r.Waiting.Until), r.Waiting.Reason
	}
	t.Expected = []TimelineExpected{}
	for _, e := range r.Expected {
		t.Expected = append(t.Expected, TimelineExpected(e))
	}
	return t
}
