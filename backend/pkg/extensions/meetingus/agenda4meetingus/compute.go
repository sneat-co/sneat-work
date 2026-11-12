package agenda4meetingus

import (
	"sort"
	"time"
)

type slot struct {
	id       string
	kind     SlotKind
	owner    string
	planned  time.Duration
	extended bool
	attempt  int
	late     bool
}

func (s *slot) duration() time.Duration {
	if s.extended {
		return s.planned + ExtensionDuration
	}
	return s.planned
}

// rec is a slot instance in the output; ran marks slots that took (or will
// take) agenda time, as opposed to skipped, dropped and cut ones.
type rec struct {
	SlotResult
	ran bool
}

type sim struct {
	in  Input
	now time.Time
	t   time.Time

	queue          []*slot
	cur            *slot
	curRec         *rec
	rem            time.Duration
	paused         bool
	started, ended bool
	endedBy        string
	structuredEnd  time.Time
	closingStarted bool

	recs        []*rec
	master      string
	arrived     map[string]bool
	order       []string
	earlyEnds   []*EarlyEndRecord
	open        *EarlyEndRecord
	unscheduled []string
}

func (s *sim) connected(id string, t time.Time) bool {
	if s.in.Presence == nil {
		return true
	}
	for _, iv := range s.in.Presence[id] {
		if !t.Before(iv.Start) && (iv.End.IsZero() || t.Before(iv.End)) {
			return true
		}
	}
	return false
}

func (s *sim) insertPoint() int {
	last, closing := -1, -1
	for i, sl := range s.queue {
		if sl.kind == KindTurn {
			last = i
		}
		if sl.kind == KindClosing && closing < 0 {
			closing = i
		}
	}
	switch {
	case last >= 0:
		return last + 1
	case closing >= 0:
		return closing
	}
	return len(s.queue)
}

func (s *sim) insert(sl *slot) {
	i := s.insertPoint()
	s.queue = append(s.queue, nil)
	copy(s.queue[i+1:], s.queue[i:])
	s.queue[i] = sl
}

func (s *sim) begin() {
	if s.started {
		return
	}
	s.started = true
	s.t = s.in.Start
	s.startNext()
}

// requeue applies skip-once: the first skip of a turn moves it to the end of
// the speaking order, the second drops it.
func (s *sim) requeue(sl *slot, r *rec, reason string) {
	r.SkipReason = reason
	if sl.attempt == 1 && !s.closingStarted {
		r.Status = StatusSkipped
		again := *sl
		again.attempt = 2
		s.insert(&again)
		return
	}
	r.Status = StatusDropped
}

func (s *sim) newRec(sl *slot, start time.Time) *rec {
	r := &rec{SlotResult: SlotResult{ID: sl.id, Kind: sl.kind, OwnerID: sl.owner, Attempt: sl.attempt, Late: sl.late,
		Planned: sl.planned, Extended: sl.extended, Start: start, End: start}}
	s.recs = append(s.recs, r)
	return r
}

func (s *sim) startNext() {
	for {
		if !s.t.Before(s.in.End) {
			s.finish("scheduled_end")
			return
		}
		if len(s.queue) == 0 {
			s.finish("plan")
			return
		}
		sl := s.queue[0]
		s.queue = s.queue[1:]
		if sl.kind == KindTurn && !s.t.After(s.now) && !s.connected(sl.owner, s.t) {
			s.requeue(sl, s.newRec(sl, s.t), "absent")
			continue
		}
		s.cur, s.curRec, s.rem = sl, s.newRec(sl, s.t), sl.duration()
		s.curRec.ran = true
		if sl.kind == KindClosing {
			s.closingStarted = true
		}
		return
	}
}

func (s *sim) finish(by string) {
	s.ended, s.endedBy, s.structuredEnd = true, by, s.t
	if s.cur != nil {
		s.curRec.End, s.curRec.Truncated = s.t, true
		s.cur, s.curRec = nil, nil
	}
	for _, sl := range s.queue {
		r := s.newRec(sl, time.Time{})
		r.End, r.Status = time.Time{}, StatusCut
	}
	s.queue = nil
}

func (s *sim) advance(to time.Time) {
	if to.After(s.in.End) {
		to = s.in.End
	}
	if !s.started {
		return
	}
	for s.t.Before(to) {
		if s.cur == nil || s.paused {
			s.t = to
			break
		}
		end := s.t.Add(s.rem)
		if end.After(to) {
			s.rem -= to.Sub(s.t)
			s.t = to
			break
		}
		s.t = end
		s.curRec.End = end
		s.cur, s.curRec = nil, nil
		s.startNext()
	}
	if s.t.Equal(s.in.End) && !s.ended {
		s.finish("scheduled_end")
	}
}

func (s *sim) arrive(a Arrival) {
	s.arrived[a.ID] = true
	s.order = append(s.order, a.ID)
	if s.ended || s.closingStarted {
		s.unscheduled = append(s.unscheduled, a.ID)
		return
	}
	s.insert(&slot{id: "late-" + a.ID, kind: KindTurn, owner: a.ID, planned: s.in.Plan.LateTurnDuration, attempt: 1, late: true})
}

func (s *sim) lapse(at time.Time) {
	if s.open != nil && at.After(s.open.LapsesAt) {
		s.open.Outcome = EarlyEndLapsed
		s.open = nil
	}
}

func (s *sim) approveEarlyEnd(at time.Time) {
	s.open.Outcome, s.open.ApprovedAt = EarlyEndApproved, at
	s.open = nil
	s.finish("early_end")
}

func (s *sim) reorder(order []string) Error {
	var idx []int
	byOwner := map[string]*slot{}
	for i, sl := range s.queue {
		if sl.kind == KindTurn {
			idx = append(idx, i)
			byOwner[sl.owner] = sl
		}
	}
	if len(order) != len(idx) {
		return ErrReorderMismatch
	}
	seen := map[string]bool{}
	for _, o := range order {
		if byOwner[o] == nil || seen[o] {
			return ErrReorderMismatch
		}
		seen[o] = true
	}
	for k, o := range order {
		s.queue[idx[k]] = byOwner[o]
	}
	return ""
}

func (s *sim) skipCurrent() {
	sl, r := s.cur, s.curRec
	r.End, r.ran = s.t, false
	s.cur, s.curRec = nil, nil
	s.requeue(sl, r, "master")
	s.startNext()
}

func (s *sim) request(a Adjustment) Error {
	if s.open != nil {
		return ErrEndEarlyInProgress
	}
	rc := &EarlyEndRecord{RequestedAt: a.At, RequestedBy: a.By, LapsesAt: a.At.Add(EndEarlyLapse),
		Electorate: []string{}, Approvals: []string{a.By}, Outcome: EarlyEndPending}
	for _, id := range s.order {
		if s.connected(id, a.At) {
			rc.Electorate = append(rc.Electorate, id)
		}
	}
	s.earlyEnds = append(s.earlyEnds, rc)
	s.open = rc
	if len(rc.Electorate) == 1 {
		s.approveEarlyEnd(a.At)
	}
	return ""
}

func (s *sim) approve(a Adjustment) Error {
	if s.open == nil {
		if n := len(s.earlyEnds); n > 0 && s.earlyEnds[n-1].Outcome == EarlyEndLapsed {
			return ErrEndEarlyLapsed
		}
		return ErrNoEndEarlyRequest
	}
	in := false
	for _, id := range s.open.Electorate {
		in = in || id == a.By
	}
	if !in {
		return ErrNotInElectorate
	}
	for _, id := range s.open.Approvals {
		if id == a.By {
			return ErrAlreadyApproved
		}
	}
	s.open.Approvals = append(s.open.Approvals, a.By)
	if len(s.open.Approvals) == len(s.open.Electorate) {
		s.approveEarlyEnd(a.At)
	}
	return ""
}

// apply applies one adjustment; "" means success.
func (s *sim) apply(a Adjustment) Error {
	master := a.Kind == AdjMasterSet || a.Kind == AdjMasterRelease
	power := a.Kind == AdjPause || a.Kind == AdjResume || a.Kind == AdjSkip || a.Kind == AdjExtend || a.Kind == AdjReorder
	early := a.Kind == AdjEndEarlyRequest || a.Kind == AdjEndEarlyApprove
	switch {
	case !master && !power && !early:
		return ErrUnknownAdjustment
	case a.At.Before(s.in.Start) && !master:
		return ErrAdjustmentBeforeStart
	case !a.At.Before(s.in.End):
		return ErrAdjustmentAfterEnd
	}
	s.advance(a.At)
	s.lapse(a.At)
	if !s.arrived[a.By] {
		return ErrUnknownParticipant
	}
	if !s.connected(a.By, a.At) {
		return ErrNotConnected
	}
	if a.Kind == AdjMasterSet {
		if s.master != "" {
			return ErrMasterAlreadySet
		}
		s.master = a.By
		return ""
	}
	if a.Kind == AdjMasterRelease {
		if s.master != a.By {
			return ErrNotMaster
		}
		s.master, s.paused = "", false
		return ""
	}
	if power && s.master != a.By {
		return ErrNotMaster
	}
	if s.ended {
		return ErrStructuredEnded
	}
	switch a.Kind {
	case AdjPause:
		if s.paused {
			return ErrAlreadyPaused
		}
		s.paused = true
	case AdjResume:
		if !s.paused {
			return ErrNotPaused
		}
		s.paused = false
	case AdjSkip:
		if s.cur.kind != KindTurn {
			return ErrNotATurn
		}
		s.skipCurrent()
	case AdjExtend:
		if s.cur.kind != KindTurn {
			return ErrNotATurn
		}
		if s.cur.extended {
			return ErrAlreadyExtended
		}
		s.cur.extended, s.curRec.Extended = true, true
		s.rem += ExtensionDuration
	case AdjReorder:
		return s.reorder(a.Order)
	case AdjEndEarlyRequest:
		return s.request(a)
	default: // AdjEndEarlyApprove
		return s.approve(a)
	}
	return ""
}

func validate(in *Input) error {
	if !in.Start.Before(in.End) {
		return ErrInvalidWindow
	}
	if in.Extension < 0 {
		return ErrInvalidExtension
	}
	start := map[string]bool{}
	for _, id := range in.Population.AtStart {
		if id == "" {
			return ErrEmptyParticipantID
		}
		if start[id] {
			return ErrDuplicateParticipant
		}
		start[id] = true
	}
	ids, owners := map[string]bool{}, map[string]bool{}
	for _, sl := range in.Plan.Slots {
		if sl.ID == "" || sl.Kind == "" || sl.Duration <= 0 {
			return ErrInvalidPlan
		}
		if ids[sl.ID] {
			return ErrDuplicateSlotID
		}
		ids[sl.ID] = true
		if sl.Kind == KindTurn {
			if !start[sl.OwnerID] {
				return ErrUnknownTurnOwner
			}
			if owners[sl.OwnerID] {
				return ErrDuplicateTurnOwner
			}
			owners[sl.OwnerID] = true
		}
	}
	late := map[string]bool{}
	for _, a := range in.Population.Late {
		if a.ID == "" {
			return ErrEmptyParticipantID
		}
		if start[a.ID] || late[a.ID] {
			return ErrDuplicateParticipant
		}
		late[a.ID] = true
		if !a.At.After(in.Start) {
			return ErrInvalidArrival
		}
		if ids["late-"+a.ID] {
			return ErrDuplicateSlotID
		}
	}
	if len(late) > 0 && in.Plan.LateTurnDuration <= 0 {
		return ErrLateTurnDurationRequired
	}
	return nil
}

type event struct {
	at      time.Time
	arrival bool
	idx     int
}

// Compute computes the agenda. See the package documentation.
func Compute(in Input) (Result, error) {
	if err := validate(&in); err != nil {
		return Result{}, err
	}
	s := &sim{in: in, now: in.Now, t: in.Start, arrived: map[string]bool{}}
	for _, id := range in.Population.AtStart {
		s.arrived[id] = true
		s.order = append(s.order, id)
	}
	for _, p := range in.Plan.Slots {
		s.queue = append(s.queue, &slot{id: p.ID, kind: p.Kind, owner: p.OwnerID, planned: p.Duration, attempt: 1})
	}

	res := Result{CurrentIndex: -1, Pending: []PendingTurn{}, Slots: []SlotResult{}, EarlyEnds: []EarlyEndRecord{},
		Unscheduled: []string{}, Rejected: []Rejection{}, NotYetEffective: []int{}}

	var evs []event
	for i, a := range in.Population.Late {
		if !a.At.After(in.Now) {
			evs = append(evs, event{at: a.At, arrival: true, idx: i})
		}
	}
	for i, a := range in.Adjustments {
		if a.At.After(in.Now) {
			res.NotYetEffective = append(res.NotYetEffective, i)
			continue
		}
		evs = append(evs, event{at: a.At, idx: i})
	}
	sort.SliceStable(evs, func(i, j int) bool {
		if !evs[i].at.Equal(evs[j].at) {
			return evs[i].at.Before(evs[j].at)
		}
		return evs[i].arrival && !evs[j].arrival
	})
	for _, e := range evs {
		if !e.at.Before(in.Start) {
			s.begin()
		}
		if e.arrival {
			s.advance(e.at)
			s.arrive(in.Population.Late[e.idx])
			continue
		}
		a := in.Adjustments[e.idx]
		if err := s.apply(a); err != "" {
			res.Rejected = append(res.Rejected, Rejection{Index: e.idx, Kind: a.Kind, Err: err})
		}
	}
	s.begin()
	s.advance(in.Now)
	sort.Slice(res.Rejected, func(i, j int) bool { return res.Rejected[i].Index < res.Rejected[j].Index })
	s.lapse(in.Now)

	// Snapshot at Now, before projecting the rest of the meeting.
	phase := PhaseStructured
	switch {
	case in.Now.Before(in.Start):
		phase = PhaseNotStarted
	case !in.Now.Before(in.End.Add(in.Extension)):
		phase = PhaseClosed
	case !in.Now.Before(in.End):
		phase = PhaseExtension
	case s.ended:
		phase = PhaseInformal
	}
	curRec := s.curRec
	if phase != PhaseStructured {
		curRec = nil
	}
	if curRec != nil {
		res.SlotElapsed, res.SlotRemaining = s.cur.duration()-s.rem, s.rem
		res.Paused = s.paused
		res.Speaker = curRec.OwnerID
	}
	res.Phase, res.Informal = phase, phase == PhaseInformal || phase == PhaseExtension
	res.Master = s.master

	// Projection: assume no further adjustment (a paused slot resumes at Now).
	s.paused = false
	s.advance(in.End)

	for i, r := range s.recs {
		if r.ran {
			switch {
			case in.Now.Before(r.Start):
				r.Status = StatusPending
			case in.Now.Before(r.End):
				r.Status = StatusCurrent
			default:
				r.Status = StatusDone
			}
		}
		if r == curRec {
			res.CurrentIndex = i
		}
		if r.Status == StatusPending && r.Kind == KindTurn {
			res.Pending = append(res.Pending, PendingTurn{SlotID: r.ID, OwnerID: r.OwnerID})
		}
		res.Slots = append(res.Slots, r.SlotResult)
	}
	elapsed := in.Now.Sub(in.Start)
	if total := in.End.Sub(in.Start); elapsed > total {
		elapsed = total
	}
	if elapsed < 0 {
		elapsed = 0
	}
	res.MeetingElapsed = elapsed
	res.MeetingRemaining = in.End.Sub(in.Start) - elapsed
	res.StructuredEnd, res.StructuredEndedBy = s.structuredEnd, s.endedBy
	res.ExtensionEnd = in.End.Add(in.Extension)
	for _, e := range s.earlyEnds {
		res.EarlyEnds = append(res.EarlyEnds, *e)
	}
	res.Unscheduled = append(res.Unscheduled, s.unscheduled...)
	return res, nil
}
