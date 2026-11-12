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
	extUsed  bool
	attempt  int
	late     bool
	// confirmAt is when the start of a running turn is confirmed or revoked (start + Grace); zero = none pending.
	confirmAt time.Time
}

func (s *slot) duration() time.Duration {
	if s.extended {
		return s.planned + ExtensionDuration
	}
	return s.planned
}

// rec is a slot instance in the output; ran marks slots that took (or will
// take) agenda time; decided is the boundary at which the slot was decided.
type rec struct {
	SlotResult
	ran     bool
	decided time.Time
	// finalAt is the instant the decision becomes final (never rewritten by later evidence).
	finalAt time.Time
}

// conn is normalised evidence.
type conn struct {
	start, startRecv time.Time
	end              *time.Time
	endRecv          time.Time
}

type wakeKind int

const (
	wNone wakeKind = iota
	wMaster
	wVote
	wConfirm
	wSlot
	wMark
	wEnd
)

type sim struct {
	in  Input
	now time.Time
	g   time.Duration
	t   time.Time
	c   time.Time // closing anchor (scheduled end minus the closing duration)

	conns map[string][]conn
	ids   []string
	idSet map[string]bool
	marks []time.Time

	planned   map[string]time.Duration // plan turn owner -> planned duration
	scheduled map[string]bool          // participants who have (had) a slot
	queue     []*slot
	closing   *slot

	cur            *slot
	curRec         *rec
	rem            time.Duration
	paused         bool
	pausedAt       time.Time
	started, ended bool
	closingStarted bool
	proj           bool      // projecting past Now: pending confirmations are assumed to hold
	bt             time.Time // boundary of the current consideration episode (zero = none)
	endedBy        string
	structuredEnd  time.Time

	recs        []*rec
	master      string
	masterSince time.Time
	earlyEnds   []*EarlyEndRecord
	open        *EarlyEndRecord
}

// connectedView reports whether id was connected at provider instant x as far as
// the evidence received by v (capped at Now) shows.
func (s *sim) connectedView(id string, x, v time.Time) bool {
	if v.After(s.now) {
		v = s.now
	}
	for _, c := range s.conns[id] {
		if c.startRecv.After(v) || c.start.After(x) {
			continue
		}
		if c.end != nil && !c.endRecv.After(v) && !c.end.After(x) {
			continue
		}
		return true
	}
	return false
}

// connected is connectedView at the publication view: the evidence received by x itself.
// A decision never uses evidence that was not yet received at the instant it takes effect.
func (s *sim) connected(id string, x time.Time) bool { return s.connectedView(id, x, x) }

// connectedDuring reports whether id had a connection overlapping [a, b] in the view v.
func (s *sim) connectedDuring(id string, a, b, v time.Time) bool {
	for _, c := range s.conns[id] {
		if c.startRecv.After(v) || c.start.After(b) {
			continue
		}
		if c.end != nil && !c.endRecv.After(v) && !c.end.After(a) {
			continue
		}
		return true
	}
	return false
}

func (s *sim) firstJoin(id string, b time.Time) (time.Time, bool) {
	var best time.Time
	found := false
	for _, c := range s.conns[id] {
		if c.startRecv.After(b) || c.start.After(b) {
			continue
		}
		if !found || c.start.Before(best) {
			best, found = c.start, true
		}
	}
	return best, found
}

func (s *sim) connectedSet(t time.Time) []string {
	out := []string{}
	for _, id := range s.ids {
		if s.connected(id, t) {
			out = append(out, id)
		}
	}
	return out
}

func (s *sim) nextMark(after time.Time) (time.Time, bool) {
	i := sort.Search(len(s.marks), func(i int) bool { return s.marks[i].After(after) })
	if i == len(s.marks) {
		return time.Time{}, false
	}
	return s.marks[i], true
}

// vacancy returns the instant the current master loses the seat: the first
// instant a leave of the master (known by then) is older than Grace with no
// reconnection.
func (s *sim) vacancy() (time.Time, bool) {
	var best time.Time
	found := false
	for _, c := range s.conns[s.master] {
		if c.end == nil || c.end.Before(s.masterSince) {
			continue
		}
		v := c.end.Add(s.g)
		if c.endRecv.After(v) {
			v = c.endRecv
		}
		if v.Before(s.t) || (found && !v.Before(best)) {
			continue
		}
		if s.connectedDuring(s.master, *c.end, v, v) {
			continue
		}
		best, found = v, true
	}
	return best, found
}

func (s *sim) insertPoint() int {
	last := -1
	for i, sl := range s.queue {
		if sl.kind == KindTurn {
			last = i
		}
	}
	if last >= 0 {
		return last + 1
	}
	return len(s.queue)
}

func (s *sim) insert(sl *slot) {
	i := s.insertPoint()
	s.queue = append(s.queue, nil)
	copy(s.queue[i+1:], s.queue[i:])
	s.queue[i] = sl
}

func (s *sim) newRec(sl *slot, start time.Time) *rec {
	r := &rec{SlotResult: SlotResult{ID: sl.id, Kind: sl.kind, OwnerID: sl.owner, Attempt: sl.attempt, Late: sl.late,
		Planned: sl.planned, Extended: sl.extended, Start: start, End: start}, decided: s.t, finalAt: s.t}
	s.recs = append(s.recs, r)
	return r
}

// requeue applies skip-once: the first skip of a turn moves it to the end of
// the speaking order; the +60 s does not carry over. A second master skip drops
// it; an absent turn is never dropped for absence, it is re-queued again.
func (s *sim) requeue(sl *slot, r *rec, reason string) {
	r.SkipReason = reason
	if !s.closingStarted && (sl.attempt == 1 || reason == "absent") {
		r.Status = StatusSkipped
		again := *sl
		if again.attempt == 1 {
			again.attempt = 2
		}
		again.extended, again.confirmAt = false, time.Time{}
		s.insert(&again)
		return
	}
	r.Status = StatusDropped
}

func (s *sim) fits() bool {
	left := s.c.Sub(s.t)
	return left > 0 && left >= s.in.Plan.MinTurn
}

// discover appends a turn for every participant who has joined (as far as the
// view at t knows) and has no slot yet, in order of first join.
func (s *sim) discover(t time.Time) {
	type cand struct {
		id string
		at time.Time
	}
	var found []cand
	for _, id := range s.ids {
		if s.scheduled[id] {
			continue
		}
		if at, ok := s.firstJoin(id, t); ok {
			found = append(found, cand{id, at})
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if !found[i].at.Equal(found[j].at) {
			return found[i].at.Before(found[j].at)
		}
		return found[i].id < found[j].id
	})
	for _, f := range found {
		s.scheduled[f.id] = true
		d, ok := s.planned[f.id]
		if !ok {
			d = s.in.Plan.LateTurnDuration
		}
		s.insert(&slot{id: "late-" + f.id, kind: KindTurn, owner: f.id, planned: d, attempt: 1, late: true})
	}
}

func (s *sim) awaiting() bool {
	for id := range s.planned {
		if !s.scheduled[id] {
			return true
		}
	}
	return false
}

func (s *sim) begin() {
	if s.started {
		return
	}
	s.started = true
	s.t = s.in.Start
	for _, p := range s.in.Plan.Slots {
		sl := &slot{id: p.ID, kind: p.Kind, owner: p.OwnerID, planned: p.Duration, attempt: 1}
		switch p.Kind {
		case KindClosing:
			s.closing = sl
		case KindTurn:
			if s.connectedView(p.OwnerID, s.t, s.t.Add(s.g)) {
				s.scheduled[p.OwnerID] = true
				s.queue = append(s.queue, sl)
			}
		default:
			s.queue = append(s.queue, sl)
		}
	}
	s.startNext()
}

func (s *sim) endReason() string {
	if !s.t.Before(s.in.End) {
		return "scheduled_end"
	}
	return "plan"
}

// pick returns the index of the first runnable queue entry. A first-attempt
// turn whose owner is not connected blocks the queue until its boundary has
// aged Grace (the owner may still arrive); then it is skipped (restart is true).
func (s *sim) pick() (idx int, restart bool) {
	for i, sl := range s.queue {
		if sl.kind != KindTurn {
			return i, false
		}
		conn := s.connected(sl.owner, s.t)
		if sl.attempt == 1 && !conn {
			if s.t.Before(s.bt.Add(s.g)) {
				return -1, false
			}
			s.queue = append(s.queue[:i:i], s.queue[i+1:]...)
			s.requeue(sl, s.newRec(sl, s.t), "absent")
			s.bt = s.t
			return -1, true
		}
		if conn && s.fits() {
			return i, false
		}
	}
	return -1, false
}

func (s *sim) startNext() {
	for {
		if s.closingStarted {
			s.finish(s.endReason())
			return
		}
		s.discover(s.t)
		if !s.t.Before(s.c) {
			s.startClosing()
			return
		}
		if s.bt.IsZero() {
			s.bt = s.t
		}
		idx, restart := s.pick()
		if restart {
			continue
		}
		if idx < 0 {
			if !s.awaiting() && len(s.queue) == 0 {
				s.startClosing()
			}
			return // waiting: no current slot
		}
		sl := s.queue[idx]
		s.queue = append(s.queue[:idx:idx], s.queue[idx+1:]...)
		s.cur, s.curRec, s.rem = sl, s.newRec(sl, s.t), sl.duration()
		s.curRec.ran, s.curRec.finalAt, s.bt = true, s.t.Add(s.g), time.Time{}
		if sl.kind == KindTurn {
			sl.confirmAt = s.t.Add(s.g)
		}
		if s.paused {
			s.pausedAt = s.t
		}
		return
	}
}

// startClosing drops the pending turns (no_time), cuts other pending slots and
// starts the closing slot (the pause is lifted: the closing always runs).
func (s *sim) startClosing() {
	for _, sl := range s.queue {
		r := s.newRec(sl, s.t)
		if sl.kind == KindTurn {
			r.Status, r.SkipReason = StatusDropped, "no_time"
		} else {
			r.Status, r.Start, r.End = StatusCut, time.Time{}, time.Time{}
		}
	}
	s.queue = nil
	if s.closing == nil || !s.t.Before(s.in.End) {
		s.finish(s.endReason())
		return
	}
	s.closingStarted, s.paused = true, false
	s.cur, s.curRec, s.rem = s.closing, s.newRec(s.closing, s.t), s.closing.duration()
	s.curRec.ran, s.curRec.finalAt = true, s.t.Add(s.g)
}

func (s *sim) finish(by string) {
	s.ended, s.endedBy, s.structuredEnd, s.paused = true, by, s.t, false
	if s.cur != nil {
		s.curRec.End, s.curRec.Truncated = s.t, true
		s.cur, s.curRec = nil, nil
	}
	cut := s.queue
	if s.closing != nil && !s.closingStarted {
		cut = append(cut, s.closing)
	}
	for _, sl := range cut {
		r := s.newRec(sl, time.Time{})
		r.Status, r.Start, r.End = StatusCut, time.Time{}, time.Time{}
	}
	s.queue = nil
}

func (s *sim) nextWake(to time.Time) (time.Time, wakeKind) {
	var best time.Time
	kind := wNone
	consider := func(w time.Time, k wakeKind) {
		if !w.Before(s.t) && !w.After(to) && (kind == wNone || w.Before(best)) {
			best, kind = w, k
		}
	}
	if s.master != "" {
		if v, ok := s.vacancy(); ok {
			consider(v, wMaster)
		}
	}
	if s.open != nil {
		if m, ok := s.nextMark(s.t); ok && !m.After(s.open.LapsesAt) {
			consider(m, wVote)
		}
		if s.open.LapsesAt.After(s.t) {
			consider(s.open.LapsesAt, wVote)
		}
	}
	if s.cur != nil && !s.cur.confirmAt.IsZero() {
		consider(s.cur.confirmAt, wConfirm)
	}
	if s.cur != nil && !s.paused {
		end := s.t.Add(s.rem)
		if s.cur.kind != KindClosing && end.After(s.c) {
			end = s.c
		}
		consider(end, wSlot)
	}
	if !s.closingStarted && !s.ended {
		consider(s.c, wSlot)
	}
	if s.cur == nil && !s.ended && !s.closingStarted {
		if m, ok := s.nextMark(s.t); ok {
			consider(m, wMark)
		}
		if d := s.bt.Add(s.g); !s.bt.IsZero() && d.After(s.t) {
			consider(d, wMark)
		}
	}
	if !s.ended {
		consider(s.in.End, wEnd)
	}
	return best, kind
}

func (s *sim) advance(to time.Time) {
	if to.After(s.in.End) {
		to = s.in.End
	}
	if !s.started {
		return
	}
	for {
		w, k := s.nextWake(to)
		if k == wNone {
			break
		}
		if s.cur != nil && !s.paused {
			s.rem -= w.Sub(s.t)
		}
		s.t = w
		switch k {
		case wMaster:
			s.master, s.paused = "", false
		case wVote:
			if s.open != nil && !w.After(s.open.LapsesAt) {
				s.tryPass(w)
			}
		case wConfirm:
			sl, r := s.cur, s.curRec
			sl.confirmAt = time.Time{}
			if !s.proj && !s.connectedView(sl.owner, r.Start, w) {
				// the evidence that arrived within Grace shows the owner was not connected: the
				// turn ends now (never backdated) and the next turn starts now.
				r.Start, r.End, r.ran, r.finalAt = w, w, false, w
				s.cur, s.curRec = nil, nil
				s.requeue(sl, r, "absent")
				s.startNext()
			}
		case wSlot:
			if s.cur != nil {
				s.curRec.End, s.curRec.Truncated = w, s.rem > 0
				s.cur, s.curRec = nil, nil
			}
			s.startNext()
		case wMark:
			s.startNext()
		default: // wEnd
			s.finish("scheduled_end")
		}
	}
	if s.t.Before(to) {
		if s.cur != nil && !s.paused {
			s.rem -= to.Sub(s.t)
		}
		s.t = to
	}
	s.lapse(to)
}

func (s *sim) lapse(at time.Time) {
	if s.open != nil && at.After(s.open.LapsesAt) {
		s.open.Outcome = EarlyEndLapsed
		s.open = nil
	}
}

// tryPass applies D-155 (a): the request passes when everyone connected at t has approved.
func (s *sim) tryPass(t time.Time) {
	set := s.connectedSet(t)
	s.open.Voters = set
	if len(set) == 0 {
		return
	}
	for _, id := range set {
		if !contains(s.open.Approvals, id) {
			return
		}
	}
	s.open.Outcome, s.open.ApprovedAt = EarlyEndApproved, t
	s.open = nil
	s.finish("early_end")
}

func contains(list []string, id string) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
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
		Voters: []string{}, Approvals: []string{a.By}, Outcome: EarlyEndPending}
	s.earlyEnds = append(s.earlyEnds, rc)
	s.open = rc
	s.tryPass(a.At)
	return ""
}

func (s *sim) approve(a Adjustment) Error {
	if s.open == nil {
		if n := len(s.earlyEnds); n > 0 && s.earlyEnds[n-1].Outcome == EarlyEndLapsed {
			return ErrEndEarlyLapsed
		}
		return ErrNoEndEarlyRequest
	}
	if contains(s.open.Approvals, a.By) {
		return ErrAlreadyApproved
	}
	s.open.Approvals = append(s.open.Approvals, a.By)
	s.tryPass(a.At)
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
	if !s.idSet[a.By] {
		return ErrUnknownParticipant
	}
	if !s.connected(a.By, a.At) {
		return ErrNotConnected
	}
	if a.Kind == AdjMasterSet {
		if s.master != "" {
			return ErrMasterAlreadySet
		}
		s.master, s.masterSince = a.By, a.At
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
		if s.cur == nil {
			return ErrNoCurrentSlot
		}
		s.paused, s.pausedAt = true, a.At
	case AdjResume:
		if !s.paused {
			return ErrNotPaused
		}
		s.paused = false
	case AdjSkip:
		if s.cur == nil {
			return ErrNoCurrentSlot
		}
		if s.cur.kind != KindTurn {
			return ErrNotATurn
		}
		s.skipCurrent()
	case AdjExtend:
		if s.cur == nil {
			return ErrNoCurrentSlot
		}
		if s.cur.kind != KindTurn {
			return ErrNotATurn
		}
		if s.cur.extUsed {
			return ErrAlreadyExtended
		}
		s.cur.extended, s.cur.extUsed, s.curRec.Extended = true, true, true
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
	if in.Grace < 0 {
		return ErrInvalidGrace
	}
	ids, owners := map[string]bool{}, map[string]bool{}
	closings := 0
	for _, sl := range in.Plan.Slots {
		if sl.ID == "" || sl.Kind == "" || sl.Duration <= 0 {
			return ErrInvalidPlan
		}
		if ids[sl.ID] {
			return ErrDuplicateSlotID
		}
		ids[sl.ID] = true
		if sl.Kind == KindClosing {
			closings++
		}
		if sl.Kind == KindTurn {
			if sl.OwnerID == "" {
				return ErrEmptyParticipantID
			}
			if owners[sl.OwnerID] {
				return ErrDuplicateTurnOwner
			}
			owners[sl.OwnerID] = true
		}
	}
	if closings > 1 || in.Plan.MinTurn < 0 || in.Plan.LateTurnDuration < 0 {
		return ErrInvalidPlan
	}
	for id := range in.Connections {
		if id == "" {
			return ErrEmptyParticipantID
		}
		if ids["late-"+id] {
			return ErrDuplicateSlotID
		}
		if !owners[id] && in.Plan.LateTurnDuration <= 0 {
			return ErrLateTurnDurationRequired
		}
	}
	seqs := map[int]bool{}
	for _, a := range in.Adjustments {
		if a.Seq < 1 {
			return ErrInvalidSeq
		}
		if seqs[a.Seq] {
			return ErrDuplicateSeq
		}
		seqs[a.Seq] = true
	}
	return nil
}

// Compute computes the agenda. See the package documentation.
func Compute(in Input) (Result, error) {
	if err := validate(&in); err != nil {
		return Result{}, err
	}
	s := &sim{in: in, now: in.Now.UTC(), g: in.Grace, idSet: map[string]bool{}, scheduled: map[string]bool{},
		planned: map[string]time.Duration{}, conns: map[string][]conn{}}
	s.in.Start, s.in.End = in.Start.UTC(), in.End.UTC()
	if s.g == 0 {
		s.g = DefaultGrace
	}
	for _, p := range in.Plan.Slots {
		if p.Kind == KindTurn {
			s.planned[p.OwnerID] = p.Duration
			s.ids = append(s.ids, p.OwnerID)
		}
	}
	var extra []string
	for id := range in.Connections {
		if _, ok := s.planned[id]; !ok {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	s.ids = append(s.ids, extra...)
	for _, id := range s.ids {
		s.idSet[id] = true
	}
	res := Result{Now: s.now, CurrentIndex: -1, Pending: []PendingTurn{}, Slots: []SlotResult{}, EarlyEnds: []EarlyEndRecord{},
		Unscheduled: []string{}, Rejected: []Rejection{}, NotYetEffective: []int{}, ReviewReasons: []string{}}
	s.normalise(&res)
	closeDur := time.Duration(0)
	for _, p := range in.Plan.Slots {
		if p.Kind == KindClosing {
			closeDur = p.Duration
		}
	}
	s.c = s.in.End.Add(-closeDur)
	if s.c.Before(s.in.Start) {
		s.c = s.in.Start
	}

	type event struct {
		at  time.Time
		idx int
	}
	var evs []event
	for i, a := range in.Adjustments {
		if a.At.After(s.now) {
			res.NotYetEffective = append(res.NotYetEffective, i)
			continue
		}
		evs = append(evs, event{at: a.At.UTC(), idx: i})
		if int64(a.Seq) > res.Version {
			res.Version = int64(a.Seq)
		}
	}
	sort.SliceStable(evs, func(i, j int) bool {
		if !evs[i].at.Equal(evs[j].at) {
			return evs[i].at.Before(evs[j].at)
		}
		return in.Adjustments[evs[i].idx].Seq < in.Adjustments[evs[j].idx].Seq
	})
	for _, e := range evs {
		if !e.at.Before(s.in.Start) {
			s.begin()
		}
		a := in.Adjustments[e.idx]
		a.At = e.at
		if err := s.apply(a); err != "" {
			res.Rejected = append(res.Rejected, Rejection{Index: e.idx, Seq: a.Seq, Kind: a.Kind, Err: err})
		}
	}
	s.begin()
	s.advance(s.now)
	sort.Slice(res.Rejected, func(i, j int) bool { return res.Rejected[i].Index < res.Rejected[j].Index })

	// Snapshot at Now, before projecting the rest of the meeting.
	phase := PhaseStructured
	switch {
	case s.now.Before(s.in.Start):
		phase = PhaseNotStarted
	case !s.now.Before(s.in.End.Add(in.Extension)):
		phase = PhaseClosed
	case !s.now.Before(s.in.End):
		phase = PhaseExtension
	case s.ended:
		phase = PhaseInformal
	case s.cur == nil:
		phase = PhaseWaiting
	}
	curRec := s.curRec
	if phase != PhaseStructured {
		curRec = nil
	}
	if curRec != nil {
		res.SlotElapsed, res.SlotRemaining, res.Speaker = s.cur.duration()-s.rem, s.rem, curRec.OwnerID
	}
	if phase == PhaseStructured || phase == PhaseWaiting {
		res.Paused = s.paused
		if s.paused {
			res.PausedAt = s.pausedAt
		}
	}
	res.Phase, res.Informal = phase, phase == PhaseInformal || phase == PhaseExtension
	res.Master = s.master
	voters := s.connectedSet(s.now)
	for _, e := range s.earlyEnds { // snapshot at Now: the projection below must not lapse a request
		c := *e
		if c.Outcome == EarlyEndPending {
			c.Voters = voters
		}
		res.EarlyEnds = append(res.EarlyEnds, c)
	}

	waitingProvisional := phase == PhaseWaiting && !s.bt.IsZero() && s.bt.Add(s.g).After(s.now)
	s.proj = true
	// Projection: assume no further adjustment (a paused slot resumes at PausedAt, so times stay frozen).
	if s.paused {
		s.t, s.paused = s.pausedAt, false
	}
	s.advance(s.in.End)

	curIdx := -1
	for i, r := range s.recs {
		if r == curRec {
			curIdx = i
		}
	}
	for i, r := range s.recs {
		if r.ran {
			switch {
			case curRec != nil && i == curIdx:
				r.Status = StatusCurrent
			case curRec != nil && i < curIdx, curRec == nil && !s.now.Before(r.Start):
				r.Status = StatusDone
			default:
				r.Status = StatusPending
			}
		}
		r.Provisional = !r.decided.After(s.now) && r.finalAt.After(s.now)
		r.Final = !r.decided.After(s.now) && !r.finalAt.After(s.now)
		if r.Final {
			res.Version++
		}
		res.Provisional = res.Provisional || r.Provisional
		if i == curIdx && curRec != nil {
			res.CurrentIndex = i
		}
		if r.Status == StatusPending && r.Kind == KindTurn {
			res.Pending = append(res.Pending, PendingTurn{SlotID: r.ID, OwnerID: r.OwnerID})
		}
		res.Slots = append(res.Slots, r.SlotResult)
	}
	res.Provisional = res.Provisional || waitingProvisional
	elapsed := s.now.Sub(s.in.Start)
	if total := s.in.End.Sub(s.in.Start); elapsed > total {
		elapsed = total
	}
	if elapsed < 0 {
		elapsed = 0
	}
	res.MeetingElapsed = elapsed
	res.MeetingRemaining = s.in.End.Sub(s.in.Start) - elapsed
	res.StructuredEnd, res.StructuredEndedBy = s.structuredEnd, s.endedBy
	res.ExtensionEnd = s.in.End.Add(in.Extension)
	type cand struct {
		id string
		at time.Time
	}
	var un []cand
	for _, id := range s.ids {
		if !s.scheduled[id] {
			if at, ok := s.firstJoin(id, s.now); ok {
				un = append(un, cand{id, at})
			}
		}
	}
	sort.SliceStable(un, func(i, j int) bool {
		if !un[i].at.Equal(un[j].at) {
			return un[i].at.Before(un[j].at)
		}
		return un[i].id < un[j].id
	})
	for _, u := range un {
		res.Unscheduled = append(res.Unscheduled, u.id)
	}
	return res, nil
}

// normalise converts the raw evidence: UTC instants, evidence received after
// Now dropped, a leave received after Now ignored, reversed intervals dropped
// (and flagged), and the wake marks collected.
func (s *sim) normalise(res *Result) {
	invalid, usable := false, false
	marks := map[time.Time]bool{}
	ids := make([]string, 0, len(s.in.Connections))
	for id := range s.in.Connections {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, iv := range s.in.Connections[id] {
			c := conn{start: iv.Start.UTC(), startRecv: iv.JoinReceived().UTC()}
			if iv.End != nil {
				e := iv.End.UTC()
				if e.Before(c.start) {
					invalid = true
					continue
				}
				if e.Equal(c.start) {
					continue
				}
				c.end = &e
				lr, _ := iv.LeaveReceived()
				c.endRecv = lr.UTC()
			}
			if c.startRecv.After(s.now) {
				continue
			}
			if c.end != nil && c.endRecv.After(s.now) {
				c.end = nil
			}
			usable = true
			s.conns[id] = append(s.conns[id], c)
			marks[c.start], marks[c.startRecv], marks[c.start.Add(s.g)] = true, true, true
			if c.end != nil {
				marks[*c.end], marks[c.endRecv], marks[c.end.Add(s.g)] = true, true, true
			}
		}
	}
	for m := range marks {
		s.marks = append(s.marks, m)
	}
	sort.Slice(s.marks, func(i, j int) bool { return s.marks[i].Before(s.marks[j]) })
	if !usable {
		res.NeedsReview = true
		res.ReviewReasons = append(res.ReviewReasons, "no_connection_evidence")
	}
	if invalid {
		res.NeedsReview = true
		res.ReviewReasons = append(res.ReviewReasons, "invalid_interval")
	}
}
