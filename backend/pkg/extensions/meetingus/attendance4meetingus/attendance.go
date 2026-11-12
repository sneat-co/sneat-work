// Package attendance4meetingus is a pure, dependency-free interval-maths
// package that turns raw per-participant connection evidence for one meeting
// into attendance FACTS.
//
// It emits facts only. It has no thresholds and no outcomes: whether a
// participant "attended" or "missed" is the product's decision. It never reads
// a clock or a database; every instant is supplied by the caller.
// See README.md for the semantics and the ambiguity decisions.
package attendance4meetingus

import (
	"sort"
	"time"

	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/meetingtime4meetingus"
)

// Error is a typed, comparable error code (use errors.Is).
type Error string

// Error implements the error interface.
func (e Error) Error() string { return string(e) }

const (
	// ErrInvalidWindow: the scheduled window is empty or inverted.
	ErrInvalidWindow Error = "invalid_window"
	// ErrEmptyParticipantID: a participant has an empty ID.
	ErrEmptyParticipantID Error = "empty_participant_id"
	// ErrEarlyEndOutsideWindow: the early-end instant is outside [Start, End).
	ErrEarlyEndOutsideWindow Error = "early_end_outside_window"
)

// ReviewReason explains why a fact needs human review.
type ReviewReason string

const (
	// ReasonEventsIncomplete: the signed provider event stream is not known to be complete.
	ReasonEventsIncomplete ReviewReason = "events_incomplete"
	// ReasonAnalyticsMissing: server-fetched provider analytics were not retrieved.
	ReasonAnalyticsMissing ReviewReason = "analytics_missing"
	// ReasonOpenEndedConnection: a connection interval has no leave instant.
	ReasonOpenEndedConnection ReviewReason = "open_ended_connection"
	// ReasonOpenEndedWaiting: a waiting interval has no end instant.
	ReasonOpenEndedWaiting ReviewReason = "open_ended_waiting"
	// ReasonInvalidInterval: an interval ends before it starts (corrupt evidence).
	ReasonInvalidInterval ReviewReason = "invalid_interval"
	// ReasonWaitingInWindow: authorised waiting time (recording-stop hold) falls inside the window.
	ReasonWaitingInWindow ReviewReason = "waiting_in_window"
	// ReasonSimultaneousJoin: another participant first connected at exactly the same instant, so
	// "was someone already there" cannot be decided from the evidence.
	ReasonSimultaneousJoin ReviewReason = "simultaneous_join"
	// ReasonNoEvidence: a roster member has no evidence row at all.
	ReasonNoEvidence ReviewReason = "no_evidence"
	// ReasonEarlyEndMismatch: the voters the agenda decided on differ from the voters derived from
	// this (complete) evidence, so the early end may have been decided on late or missing evidence.
	ReasonEarlyEndMismatch ReviewReason = "early_end_mismatch"
	// ReasonEarlyEndPopulationUnverified: some participant's evidence is incomplete, so the
	// set "connected at the early end" may be wrong.
	ReasonEarlyEndPopulationUnverified ReviewReason = "early_end_population_unverified"
)

// Interval is the shared connection-evidence type. Only its provider times
// (Start, End) are used here; End nil means open-ended.
type Interval = meetingtime4meetingus.Interval

// Completeness holds the per-participant evidence flags supplied by the caller.
// The zero value means "nothing is known to be complete" and yields review-required.
type Completeness struct {
	// EventsComplete: the signed provider events for this participant are complete.
	EventsComplete bool `json:"eventsComplete"`
	// AnalyticsComplete: server-fetched provider analytics were retrieved and reconciled.
	AnalyticsComplete bool `json:"analyticsComplete"`
}

// Participant is the raw evidence for one participant. Several entries with the
// same ID are merged (multi-device rows); their completeness flags are AND-ed.
type Participant struct {
	ID           string       `json:"id"`
	Connections  []Interval   `json:"connections"`
	Waiting      []Interval   `json:"waiting"`
	Completeness Completeness `json:"completeness"`
}

// EarlyEnd is an approved (or claimed) early end of the structured session.
type EarlyEnd struct {
	// At is the instant the vote passed (the agenda's ApprovedAt), not the later instant it took effect.
	At        time.Time `json:"at"`
	Approvers []string  `json:"approvers"`
	// Grace is the same Grace the agenda used (zero means DefaultGrace): a participant who left less
	// than Grace before At still counts as a voter (D-155 option (a); a blip drops nobody).
	Grace time.Duration `json:"grace,omitempty"`
	// AgendaVoters, when set (non-nil), are the voters the agenda decided on from the evidence it had
	// at the time; a difference with the voters derived from this complete evidence flags
	// ReasonEarlyEndMismatch for review, never silently.
	AgendaVoters []string `json:"agendaVoters,omitempty"`
}

// Input is everything Compute needs.
type Input struct {
	// Roster, when set, lists every participant who must get a facts row; a
	// roster member with no evidence gets zero facts flagged ReasonNoEvidence.
	Roster []string `json:"roster,omitempty"`
	// Start and End are the scheduled window [Start, End). End is the ORIGINAL
	// scheduled end; an early end never shortens it.
	Start        time.Time     `json:"start"`
	End          time.Time     `json:"end"`
	Participants []Participant `json:"participants"`
	EarlyEnd     *EarlyEnd     `json:"earlyEnd,omitempty"`
}

// Join is the evidence for one join instant inside the window.
type Join struct {
	At time.Time `json:"at"`
	// OthersConnected are the IDs (sorted) of the other participants whose connection was
	// open strictly before At (started before At and still open at At).
	OthersConnected []string `json:"othersConnected"`
	// Simultaneous are the IDs (sorted) of other participants whose connection started at exactly At.
	Simultaneous []string `json:"simultaneous"`
	// RemainingToEnd is the original window end minus At.
	RemainingToEnd time.Duration `json:"remainingToEnd"`
}

// Facts are the computed facts for one participant.
type Facts struct {
	ID string `json:"id"`
	// Merged is the union of connection intervals clipped to the window, sorted, disjoint.
	Merged []Interval `json:"merged"`
	// Connected is the total length of Merged (open-ended connections count up to the window end).
	Connected time.Duration `json:"connected"`
	// ConnectedLowerBound counts closed connections only: a lost leave can never credit time here.
	ConnectedLowerBound time.Duration `json:"connectedLowerBound"`
	// FirstJoin / LastLeave are the earliest start / latest end of Merged (nil when none).
	// LastLeave is the window end when the last interval was open-ended.
	FirstJoin *time.Time `json:"firstJoin,omitempty"`
	LastLeave *time.Time `json:"lastLeave,omitempty"`
	// RawFirstJoin is the earliest valid connection start before clipping (nil when none).
	RawFirstJoin *time.Time `json:"rawFirstJoin,omitempty"`
	// RawLastLeave is the latest valid connection end before clipping; nil when none or when any is open-ended.
	RawLastLeave *time.Time `json:"rawLastLeave,omitempty"`
	// Joins is one entry per merged connection starting inside the window.
	Joins []Join `json:"joins"`
	// Waiting is the union of waiting intervals clipped to the window. Never part of Connected.
	Waiting      []Interval    `json:"waiting"`
	WaitingTotal time.Duration `json:"waitingTotal"`
	// ConnectedAfterEarlyEnd is the connected time in [EarlyEnd.At, End); zero when there is no early end.
	ConnectedAfterEarlyEnd time.Duration `json:"connectedAfterEarlyEnd"`
	// ConnectedAtEarlyEnd reports whether the participant was connected at the early-end instant.
	ConnectedAtEarlyEnd bool           `json:"connectedAtEarlyEnd"`
	NeedsReview         bool           `json:"needsReview"`
	ReviewReasons       []ReviewReason `json:"reviewReasons"`
}

// EarlyEndFact is the retained early-end record.
type EarlyEndFact struct {
	At        time.Time `json:"at"`
	Approvers []string  `json:"approvers"`
	// ConnectedAtEnd are the voters at At, sorted: connected at At or gone for less than Grace.
	ConnectedAtEnd []string `json:"connectedAtEnd"`
	// MissingApprovals are connected participants who did not approve, sorted.
	MissingApprovals []string `json:"missingApprovals"`
	// ApproversNotConnected are approvers not connected at At, sorted.
	ApproversNotConnected []string `json:"approversNotConnected"`
	// Unanimous: every participant connected at At approved.
	Unanimous     bool           `json:"unanimous"`
	NeedsReview   bool           `json:"needsReview"`
	ReviewReasons []ReviewReason `json:"reviewReasons"`
}

// Result is the full set of facts.
type Result struct {
	Start        time.Time     `json:"start"`
	End          time.Time     `json:"end"`
	Participants []Facts       `json:"participants"`
	EarlyEnd     *EarlyEndFact `json:"earlyEnd,omitempty"`
	// NeedsReview is true when any participant or the early-end fact needs review.
	NeedsReview bool `json:"needsReview"`
}

// span is the internal form of an interval; open means no end.
type span struct {
	start, end time.Time
	open       bool
}

// normalise converts raw intervals: reversed ones are dropped and counted,
// zero-length ones are dropped silently.
func normalise(in []Interval) (spans []span, invalid bool) {
	for _, iv := range in {
		if iv.End == nil {
			spans = append(spans, span{start: iv.Start, open: true})
			continue
		}
		switch {
		case iv.End.Before(iv.Start):
			invalid = true
		case iv.End.Equal(iv.Start):
		default:
			spans = append(spans, span{start: iv.Start, end: *iv.End})
		}
	}
	return spans, invalid
}

// mergeSpans returns the sorted union of spans. Touching spans merge; an open
// span swallows everything after its start.
func mergeSpans(in []span) []span {
	if len(in) == 0 {
		return nil
	}
	s := append([]span(nil), in...)
	sort.Slice(s, func(i, j int) bool {
		if !s[i].start.Equal(s[j].start) {
			return s[i].start.Before(s[j].start)
		}
		if s[i].open != s[j].open {
			return s[i].open
		}
		return s[i].end.Before(s[j].end)
	})
	out := []span{s[0]}
	for _, x := range s[1:] {
		last := &out[len(out)-1]
		if last.open || !x.start.After(last.end) {
			if !last.open && (x.open || x.end.After(last.end)) {
				last.end, last.open = x.end, x.open
			}
			continue
		}
		out = append(out, x)
	}
	return out
}

// clip clips merged spans to [start, end); open spans end at end.
func clip(in []span, start, end time.Time) []span {
	var out []span
	for _, s := range in {
		if s.start.Before(start) {
			s.start = start
		}
		if s.open || s.end.After(end) {
			s.end, s.open = end, false
		}
		if s.start.Before(s.end) {
			out = append(out, s)
		}
	}
	return out
}

func contains(spans []span, t time.Time) bool {
	for _, s := range spans {
		if !t.Before(s.start) && (s.open || t.Before(s.end)) {
			return true
		}
	}
	return false
}

func total(spans []span) (d time.Duration) {
	for _, s := range spans {
		d += s.end.Sub(s.start)
	}
	return d
}

func export(spans []span) []Interval {
	out := make([]Interval, 0, len(spans))
	for _, s := range spans {
		e := s.end
		out = append(out, Interval{Start: s.start, End: &e})
	}
	return out
}

func hasOpen(spans []span) bool {
	for _, s := range spans {
		if s.open {
			return true
		}
	}
	return false
}

// MergeIntervals returns the sorted, disjoint union of the given intervals.
// Reversed and zero-length intervals are dropped; touching intervals merge;
// open-ended intervals stay open-ended. It is idempotent and order-independent.
func MergeIntervals(in []Interval) []Interval {
	spans, _ := normalise(in)
	merged := mergeSpans(spans)
	out := make([]Interval, 0, len(merged))
	for _, s := range merged {
		iv := Interval{Start: s.start}
		if !s.open {
			e := s.end
			iv.End = &e
		}
		out = append(out, iv)
	}
	return out
}

// ClipIntervals clips the union of the given intervals to [start, end);
// open-ended intervals are treated as ending at end.
func ClipIntervals(in []Interval, start, end time.Time) []Interval {
	spans, _ := normalise(in)
	return export(clip(mergeSpans(spans), start, end))
}

type grouped struct {
	id           string
	conn, wait   []span
	invalid      bool
	noEvidence   bool
	completeness Completeness
}

func uniq(ids []string) []string {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func reasons(set map[ReviewReason]bool) []ReviewReason {
	order := []ReviewReason{ReasonEventsIncomplete, ReasonAnalyticsMissing, ReasonOpenEndedConnection,
		ReasonOpenEndedWaiting, ReasonInvalidInterval, ReasonWaitingInWindow, ReasonSimultaneousJoin, ReasonNoEvidence,
		ReasonEarlyEndPopulationUnverified, ReasonEarlyEndMismatch}
	out := []ReviewReason{}
	for _, r := range order {
		if set[r] {
			out = append(out, r)
		}
	}
	return out
}

// Compute derives the attendance facts. It is deterministic and never panics.
// Participants are returned in order of first appearance in the input.
func Compute(in Input) (Result, error) {
	if !in.Start.Before(in.End) {
		return Result{}, ErrInvalidWindow
	}
	if e := in.EarlyEnd; e != nil && (e.At.Before(in.Start) || !e.At.Before(in.End)) {
		return Result{}, ErrEarlyEndOutsideWindow
	}
	var groups []*grouped
	byID := map[string]*grouped{}
	for _, p := range in.Participants {
		if p.ID == "" {
			return Result{}, ErrEmptyParticipantID
		}
		g := byID[p.ID]
		if g == nil {
			g = &grouped{id: p.ID, completeness: p.Completeness}
			byID[p.ID] = g
			groups = append(groups, g)
		} else {
			g.completeness.EventsComplete = g.completeness.EventsComplete && p.Completeness.EventsComplete
			g.completeness.AnalyticsComplete = g.completeness.AnalyticsComplete && p.Completeness.AnalyticsComplete
		}
		c, bad1 := normalise(p.Connections)
		w, bad2 := normalise(p.Waiting)
		g.conn = append(g.conn, c...)
		g.wait = append(g.wait, w...)
		g.invalid = g.invalid || bad1 || bad2
	}

	for _, id := range in.Roster {
		if id == "" {
			return Result{}, ErrEmptyParticipantID
		}
		if byID[id] == nil {
			g := &grouped{id: id, noEvidence: true}
			byID[id] = g
			groups = append(groups, g)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].id < groups[j].id })

	// merged (unclipped) connection spans per participant, used for "others connected".
	rawMerged := map[string][]span{}
	for _, g := range groups {
		rawMerged[g.id] = mergeSpans(g.conn)
	}
	// connectedBefore splits the other participants into those whose connection was open strictly
	// before t and those whose connection started at exactly t.
	connectedBefore := func(t time.Time, exclude string) (before, same []string) {
		before, same = []string{}, []string{}
		for _, g := range groups {
			if g.id == exclude {
				continue
			}
			for _, sp := range rawMerged[g.id] {
				switch {
				case sp.start.Equal(t):
					same = append(same, g.id)
				case sp.start.Before(t) && (sp.open || t.Before(sp.end)):
					before = append(before, g.id)
				}
			}
		}
		sort.Strings(before)
		sort.Strings(same)
		return before, same
	}

	res := Result{Start: in.Start, End: in.End, Participants: []Facts{}}
	allComplete := true
	for _, g := range groups {
		raw := rawMerged[g.id]
		f := Facts{ID: g.id, Joins: []Join{}}
		rs := map[ReviewReason]bool{}
		if !g.completeness.EventsComplete {
			rs[ReasonEventsIncomplete] = true
		}
		if !g.completeness.AnalyticsComplete {
			rs[ReasonAnalyticsMissing] = true
		}
		if rs[ReasonEventsIncomplete] || rs[ReasonAnalyticsMissing] {
			allComplete = false
		}
		if g.invalid {
			rs[ReasonInvalidInterval] = true
		}
		if g.noEvidence {
			rs[ReasonNoEvidence] = true
		}
		for _, sp := range raw {
			// An open connection that starts at or after the window end cannot affect the window.
			if sp.open && sp.start.Before(in.End) {
				rs[ReasonOpenEndedConnection] = true
			}
		}
		waitMerged := mergeSpans(g.wait)
		if hasOpen(waitMerged) {
			rs[ReasonOpenEndedWaiting] = true
		}

		clipped := clip(raw, in.Start, in.End)
		f.Merged = export(clipped)
		f.Connected = total(clipped)
		var closed []span
		for _, sp := range raw {
			if !sp.open {
				closed = append(closed, sp)
			}
		}
		f.ConnectedLowerBound = total(clip(closed, in.Start, in.End))
		if len(clipped) > 0 {
			first, last := clipped[0].start, clipped[len(clipped)-1].end
			f.FirstJoin, f.LastLeave = &first, &last
		}
		if len(raw) > 0 {
			rf := raw[0].start
			f.RawFirstJoin = &rf
			if l := raw[len(raw)-1]; !hasOpen(raw) {
				rl := l.end
				f.RawLastLeave = &rl
			}
		}
		for _, s := range raw {
			if !s.start.Before(in.Start) && s.start.Before(in.End) {
				before, same := connectedBefore(s.start, g.id)
				f.Joins = append(f.Joins, Join{At: s.start, OthersConnected: before, Simultaneous: same, RemainingToEnd: in.End.Sub(s.start)})
				if len(same) > 0 && s.start.After(in.Start) {
					rs[ReasonSimultaneousJoin] = true
				}
			}
		}
		waitClipped := clip(waitMerged, in.Start, in.End)
		f.Waiting = export(waitClipped)
		f.WaitingTotal = total(waitClipped)
		if f.WaitingTotal > 0 {
			rs[ReasonWaitingInWindow] = true
		}
		if e := in.EarlyEnd; e != nil {
			f.ConnectedAtEarlyEnd = contains(raw, e.At)
			f.ConnectedAfterEarlyEnd = total(clip(raw, e.At, in.End))
		}
		f.ReviewReasons = reasons(rs)
		f.NeedsReview = len(f.ReviewReasons) > 0
		res.NeedsReview = res.NeedsReview || f.NeedsReview
		res.Participants = append(res.Participants, f)
	}

	if e := in.EarlyEnd; e != nil {
		ef := &EarlyEndFact{At: e.At, Approvers: uniq(e.Approvers)}
		grace := e.Grace
		if grace == 0 {
			grace = meetingtime4meetingus.DefaultGrace
		}
		ef.ConnectedAtEnd = []string{}
		for _, g := range groups {
			for _, sp := range rawMerged[g.id] {
				if !e.At.Before(sp.start) && (sp.open || e.At.Before(sp.end.Add(grace))) {
					ef.ConnectedAtEnd = append(ef.ConnectedAtEnd, g.id)
					break
				}
			}
		}
		sort.Strings(ef.ConnectedAtEnd)
		approved := map[string]bool{}
		for _, a := range ef.Approvers {
			approved[a] = true
		}
		connected := map[string]bool{}
		ef.MissingApprovals = []string{}
		for _, id := range ef.ConnectedAtEnd {
			connected[id] = true
			if !approved[id] {
				ef.MissingApprovals = append(ef.MissingApprovals, id)
			}
		}
		ef.ApproversNotConnected = []string{}
		for _, a := range ef.Approvers {
			if !connected[a] {
				ef.ApproversNotConnected = append(ef.ApproversNotConnected, a)
			}
		}
		ef.Unanimous = len(ef.MissingApprovals) == 0
		rs := map[ReviewReason]bool{}
		if !allComplete {
			rs[ReasonEarlyEndPopulationUnverified] = true
		}
		if e.AgendaVoters != nil {
			agenda := uniq(e.AgendaVoters)
			if len(agenda) != len(ef.ConnectedAtEnd) {
				rs[ReasonEarlyEndMismatch] = true
			}
			for i := 0; i < len(agenda) && !rs[ReasonEarlyEndMismatch]; i++ {
				rs[ReasonEarlyEndMismatch] = agenda[i] != ef.ConnectedAtEnd[i]
			}
		}
		ef.ReviewReasons = reasons(rs)
		ef.NeedsReview = len(ef.ReviewReasons) > 0
		res.NeedsReview = res.NeedsReview || ef.NeedsReview
		res.EarlyEnd = ef
	}
	return res, nil
}
