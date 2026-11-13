package agenda4meetingus

import (
	"sort"
	"time"
)

type slot struct {
	id       string
	kind     SlotKind
	owner    string
	title    string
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
	// projected marks a record created while projecting past Now: never final or provisional.
	projected bool
	// finalAt is the instant the decision becomes final (never rewritten by later evidence).
	finalAt time.Time
}

// conn is normalised evidence.
type conn struct {
	start, startRecv time.Time
	end              *time.Time
	endRecv          time.Time
}

type sim struct {
	in  Input
	now time.Time
	g   time.Duration
	t   time.Time
	c   time.Time // closing anchor (scheduled end minus the closing duration)

	conns map[string][]conn
	ids   []string // expected members (plan owners, then Input.Expected) then observers
	nExp  int      // number of expected members at the front of ids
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
	proj           bool      // projecting past Now
	bt             time.Time // boundary of the current consideration episode (zero = none)
	endedBy        string
	structuredEnd  time.Time

	recs        []*rec
	master      string
	masterSince time.Time
	earlyEnds   []*EarlyEndRecord
	open        *EarlyEndRecord
	pauseSince  time.Time
	maxPause    time.Duration
	expected    map[string]bool
	receipts    int64
	// voterSet / masterSet restrict voting and the master seat (nil: everyone known).
	voterSet, masterSet map[string]bool
	// events counts the state changes the simulation made by itself before Now (Version).
	events int64
	// agedBt is the waiting boundary whose Grace expiry was last counted as an event.
	agedBt time.Time
}

// event counts one state change of the simulation at or before Now (never while projecting).
func (s *sim) event() {
	if !s.proj {
		s.events++
	}
}

func set(ids []string) map[string]bool {
	if ids == nil {
		return nil
	}
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// allowed: id is in the restriction set, or there is none.
func allowed(m map[string]bool, id string) bool { return m == nil || m[id] }

// connectedView reports whether id was connected at provider instant x as far as the evidence
// received by v (capped at Now) shows. A leave counts once it is older than hold at x.
func (s *sim) connectedView(id string, x, v time.Time, hold time.Duration) bool {
	if v.After(s.now) {
		v = s.now
	}
	for _, c := range s.conns[id] {
		if c.startRecv.After(v) || c.start.After(x) {
			continue
		}
		if c.end != nil && !c.endRecv.After(v) && !c.end.Add(hold).After(x) {
			continue
		}
		return true
	}
	return false
}

// connected is connectedView at the publication view: the evidence received by x itself.
// A decision never uses evidence that was not yet received at the instant it takes effect.
func (s *sim) connected(id string, x time.Time) bool { return s.connectedView(id, x, x, 0) }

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

// voters is the early-end voter set at check instant t with the evidence received by v: members
// connected at t, plus members who left less than Grace before t (a blip drops nobody).
func (s *sim) voters(t, v time.Time) []string {
	out := []string{}
	for _, id := range s.ids {
		if allowed(s.voterSet, id) && s.connectedView(id, t, v, s.g) {
			out = append(out, id)
		}
	}
	return out
}

// vacancies returns the instants the current master loses the seat: a leave (known by then)
// older than Grace with no reconnection.
func (s *sim) vacancies() []time.Time {
	var out []time.Time
	for _, c := range s.conns[s.master] {
		if c.end == nil || c.end.Before(s.masterSince) {
			continue
		}
		v := c.end.Add(s.g)
		if c.endRecv.After(v) {
			v = c.endRecv
		}
		if s.connectedDuring(s.master, *c.end, v, v) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// timed reports whether a slot kind is a turn or a topic: the kinds a master can skip or extend, that
// can be marked done and that follow the MinTurn / no_time rules.
func timed(k SlotKind) bool { return k == KindTurn || k == KindTopic }

// insertPoint is after the last turn or topic still queued: a re-queued turn and a late joiner's turn
// come after every plan turn and topic (before any trailing other kind and the closing).
func (s *sim) insertPoint() int {
	last := -1
	for i, sl := range s.queue {
		if timed(sl.kind) {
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
	r := &rec{SlotResult: SlotResult{ID: sl.id, Kind: sl.kind, OwnerID: sl.owner, Title: sl.title, Attempt: sl.attempt, Late: sl.late,
		Planned: sl.planned, Extended: sl.extended, Start: start, End: start}, decided: s.t, finalAt: s.t, projected: s.proj}
	s.recs = append(s.recs, r)
	s.event()
	return r
}

// requeue applies skip-once: the first skip of a turn moves it to the end of the speaking order
// (each re-queue is a new attempt, so (slot, attempt) is unique); the +60 s does not carry over.
// A second master skip drops it; an absent turn is never dropped for absence, it is re-queued.
func (s *sim) requeue(sl *slot, r *rec, reason string) {
	r.SkipReason = reason
	if !s.closingStarted && (sl.attempt == 1 || reason == "absent") {
		r.Status = StatusSkipped
		again := *sl
		again.attempt++
		again.extended, again.confirmAt = false, time.Time{}
		s.insert(&again)
		return
	}
	r.Status = StatusDropped
}

func (s *sim) fits() bool { return s.fitsMin(s.in.Plan.MinTurn) }

// fitsMin: something remains before the closing anchor, at least least.
func (s *sim) fitsMin(least time.Duration) bool {
	left := s.c.Sub(s.t)
	return left > 0 && left >= least
}

// topicFits: a topic starts when at least min(MinTurn, its planned duration)
// remains before the closing anchor (PR 80 m1: a short topic that fits whole
// is never dropped for MinTurn).
func (s *sim) topicFits(sl *slot) bool { return s.fitsMin(min(s.in.Plan.MinTurn, sl.planned)) }

// discover appends a turn for every expected member without a plan turn who has joined (as far as
// the view at t knows), in order of first join. Without a LateTurnDuration they get no turn.
func (s *sim) discover(t time.Time) {
	if s.in.Plan.LateTurnDuration <= 0 {
		return
	}
	type cand struct {
		id string
		at time.Time
	}
	var found []cand
	for _, id := range s.ids[:s.nExp] {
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
		s.event()
		s.scheduled[f.id] = true
		s.insert(&slot{id: "late-" + f.id, kind: KindTurn, owner: f.id, planned: s.in.Plan.LateTurnDuration, attempt: 1, late: true})
	}
}

func (s *sim) begin() {
	if s.started {
		return
	}
	s.started = true
	s.t = s.in.Start
	for _, p := range s.in.Plan.Slots {
		sl := &slot{id: p.ID, kind: p.Kind, owner: p.OwnerID, title: p.Title, planned: p.Duration, attempt: 1}
		switch p.Kind {
		case KindClosing:
			s.closing = sl
		case KindTurn:
			s.scheduled[p.OwnerID] = true
			s.queue = append(s.queue, sl)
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
// A topic never looks at its owner: it runs when it fits (topicFits).
func (s *sim) pick() (idx int, restart bool) {
	for i, sl := range s.queue {
		if sl.kind == KindTopic {
			if s.topicFits(sl) {
				return i, false
			}
			continue
		}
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
			if len(s.queue) == 0 {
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

// startClosing drops the pending turns and topics (no_time), cuts other pending slots and
// starts the closing slot (the pause is lifted: the closing always runs).
func (s *sim) startClosing() {
	for _, sl := range s.queue {
		r := s.newRec(sl, s.t)
		if timed(sl.kind) {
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
	if s.open != nil { // the structured agenda ended first: the request is moot (never an early end)
		s.open.Outcome, s.open.ApprovedAt = EarlyEndMoot, time.Time{}
		s.open = nil
	}
	s.ended, s.endedBy, s.structuredEnd, s.paused = true, by, s.t, false
	s.event()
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

// nextWake returns the next instant strictly after s.t, up to "to", at which something may change.
// Every candidate is strictly later than s.t, so the loop always advances, and step handles all of
// them at the instant (two coinciding wake-ups are never merged into one).
func (s *sim) nextWake(to time.Time) (time.Time, bool) {
	var best time.Time
	found := false
	consider := func(w time.Time) {
		if w.After(s.t) && !w.After(to) && (!found || w.Before(best)) {
			best, found = w, true
		}
	}
	if s.master != "" {
		for _, v := range s.vacancies() {
			consider(v)
		}
	}
	if s.paused {
		consider(s.pauseSince.Add(s.maxPause))
	}
	if s.open != nil {
		consider(s.open.LapsesAt)
		if !s.open.ApprovedAt.IsZero() {
			consider(s.open.ApprovedAt.Add(s.g))
		}
	}
	if s.cur != nil && !s.cur.confirmAt.IsZero() {
		consider(s.cur.confirmAt)
	}
	if s.cur != nil && !s.paused {
		consider(s.t.Add(s.rem))
	}
	if !s.closingStarted {
		consider(s.c)
	}
	if s.cur == nil && !s.bt.IsZero() {
		consider(s.bt.Add(s.g))
	}
	if i := sort.Search(len(s.marks), func(i int) bool { return s.marks[i].After(s.t) }); i < len(s.marks) {
		consider(s.marks[i])
	}
	consider(s.in.End)
	return best, found
}

// moveTo moves the clock to w, running the slot clock unless paused.
func (s *sim) moveTo(w time.Time) {
	if s.cur != nil && !s.paused {
		s.rem -= w.Sub(s.t)
	}
	s.t = w
}

// step processes everything due at s.t, in a fixed order. It is idempotent.
func (s *sim) step() {
	if s.ended {
		return
	}
	for _, v := range s.vacancies() {
		if s.master != "" && !v.After(s.t) {
			s.master, s.paused = "", false
			s.event()
		}
	}
	if s.paused && !s.pauseSince.Add(s.maxPause).After(s.t) {
		s.paused = false
		s.event()
	}
	s.stepVote()
	if s.ended {
		return
	}
	if s.cur != nil && !s.cur.confirmAt.IsZero() && !s.t.Before(s.cur.confirmAt) {
		sl, r := s.cur, s.curRec
		sl.confirmAt = time.Time{}
		if !s.proj && !s.connectedView(sl.owner, r.Start, s.t, 0) {
			// The evidence that arrived within Grace shows the owner was not connected at the
			// boundary: the turn is replaced now (never backdated) and the next one starts now.
			r.Start, r.End, r.ran, r.finalAt = s.t, s.t, false, s.t
			s.event()
			s.cur, s.curRec = nil, nil
			s.requeue(sl, r, "absent")
			s.bt = time.Time{}
		}
	}
	if s.cur != nil {
		switch {
		case s.cur.kind != KindClosing && !s.closingStarted && !s.t.Before(s.c):
			s.curRec.End, s.curRec.Truncated = s.t, s.rem > 0
			s.cur, s.curRec = nil, nil
			s.event()
		case !s.paused && s.rem <= 0:
			s.curRec.End, s.curRec.Truncated = s.t, false
			s.cur, s.curRec = nil, nil
			s.event()
		}
	}
	if s.cur == nil {
		s.startNext()
	}
	if !s.ended && !s.t.Before(s.in.End) {
		s.finish("scheduled_end")
	}
	if s.cur == nil && !s.bt.IsZero() && !s.t.Before(s.bt.Add(s.g)) && !s.agedBt.Equal(s.bt) {
		s.agedBt = s.bt // a waiting boundary aged Grace: the wait is no longer provisional
		s.event()
	}
}

func (s *sim) advance(to time.Time) {
	if to.After(s.in.End) {
		to = s.in.End
	}
	if !s.started {
		return
	}
	s.step()
	for {
		w, ok := s.nextWake(to)
		if !ok {
			break
		}
		s.moveTo(w)
		s.step()
	}
	if s.t.Before(to) {
		s.moveTo(to)
		s.step()
	}
}

// tryPass applies D-155 (a) at check instant t: the request passes (provisionally, effective at
// t+Grace) when everyone connected at t has approved. Voters are by the evidence received by t.
func (s *sim) tryPass(t time.Time) {
	if !s.open.ApprovedAt.IsZero() {
		return
	}
	set := s.voters(t, t)
	s.open.Voters = set
	if s.allApproved(set) {
		s.open.ApprovedAt = t
		s.event()
	}
}

func (s *sim) allApproved(set []string) bool {
	if len(set) == 0 {
		return false
	}
	for _, id := range set {
		if !contains(s.open.Approvals, id) {
			return false
		}
	}
	return true
}

// stepVote evaluates the open end-early request at s.t: a provisional pass becomes effective at
// ApprovedAt+Grace if, with the evidence received by then, everyone who was connected at ApprovedAt
// has approved; otherwise the request goes on until it lapses.
func (s *sim) stepVote() {
	o := s.open
	if o == nil {
		return
	}
	if !o.ApprovedAt.IsZero() {
		if s.t.Before(o.ApprovedAt.Add(s.g)) {
			return
		}
		if !s.t.Before(s.in.End) { // it would take effect at or after the scheduled end: moot (m3)
			o.Outcome, o.ApprovedAt = EarlyEndMoot, time.Time{}
			s.open = nil
			s.event()
			return
		}
		set := s.voters(o.ApprovedAt, s.t)
		if s.allApproved(set) {
			o.Voters, o.Outcome, o.EffectiveAt = set, EarlyEndApproved, s.t
			s.open = nil
			s.finish("early_end")
			return
		}
		o.ApprovedAt = time.Time{}
		s.event()
	}
	if s.t.After(o.LapsesAt) {
		o.Outcome = EarlyEndLapsed
		s.open = nil
		s.event()
		return
	}
	s.tryPass(s.t)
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
	s.bt = time.Time{}
	s.startNext()
}

func (s *sim) request(a Adjustment) Error {
	if s.open != nil {
		return ErrEndEarlyInProgress
	}
	if s.in.End.Sub(a.At) < s.g+EndEarlyMargin {
		return ErrEndEarlyTooLate
	}
	rc := &EarlyEndRecord{RequestedAt: a.At, RequestedBy: a.By, LapsesAt: a.At.Add(EndEarlyLapse),
		Voters: []string{}, Approvals: []string{a.By}, Outcome: EarlyEndPending}
	s.earlyEnds = append(s.earlyEnds, rc)
	s.open = rc
	s.tryPass(a.At)
	return ""
}

// openFor returns the error for a vote when no request is open ("" when one is).
func (s *sim) openFor(by string) Error {
	if s.open == nil {
		if n := len(s.earlyEnds); n > 0 && s.earlyEnds[n-1].Outcome == EarlyEndLapsed {
			return ErrEndEarlyLapsed
		}
		return ErrNoEndEarlyRequest
	}
	if contains(s.open.Approvals, by) {
		return ErrAlreadyApproved
	}
	return ""
}

func (s *sim) approve(a Adjustment) Error {
	if err := s.openFor(a.By); err != "" {
		return err
	}
	s.open.Approvals = append(s.open.Approvals, a.By)
	s.tryPass(a.At)
	return ""
}

// decline ends the open request at once: it can no longer pass (every voter must approve).
func (s *sim) decline(a Adjustment) Error {
	if err := s.openFor(a.By); err != "" {
		return err
	}
	s.open.Outcome, s.open.ApprovedAt, s.open.DeclinedBy, s.open.DeclinedAt = EarlyEndDeclined, time.Time{}, a.By, a.At
	s.open = nil
	return ""
}

// doneCurrent ends the current turn at s.t as done (the owner finished early) and starts the next slot.
func (s *sim) doneCurrent() {
	s.curRec.End, s.curRec.Truncated = s.t, true
	s.cur, s.curRec = nil, nil
	s.bt = time.Time{}
	s.startNext()
}

// apply applies one adjustment; "" means success.
func (s *sim) apply(a Adjustment) Error {
	master := a.Kind == AdjMasterSet || a.Kind == AdjMasterRelease
	power := a.Kind == AdjPause || a.Kind == AdjResume || a.Kind == AdjSkip || a.Kind == AdjExtend || a.Kind == AdjReorder
	early := a.Kind == AdjEndEarlyRequest || a.Kind == AdjEndEarlyApprove || a.Kind == AdjEndEarlyDecline
	switch {
	case !master && !power && !early && a.Kind != AdjDone:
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
	if a.Kind == AdjMasterSet && !allowed(s.masterSet, a.By) {
		return ErrNotEligible
	}
	if early && !allowed(s.voterSet, a.By) {
		return ErrNotVoter
	}
	if !s.connected(a.By, a.At) {
		return ErrNotConnected
	}
	if master && s.ended {
		return ErrStructuredEnded // the seat is the structured part's only (M1, 2026-11-13)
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
		s.paused, s.pausedAt, s.pauseSince = true, a.At, a.At
	case AdjResume:
		if !s.paused {
			return ErrNotPaused
		}
		s.paused = false
	case AdjSkip:
		if s.cur == nil {
			return ErrNoCurrentSlot
		}
		if !timed(s.cur.kind) {
			return ErrNotATurn
		}
		s.skipCurrent()
	case AdjExtend:
		if s.cur == nil {
			return ErrNoCurrentSlot
		}
		if !timed(s.cur.kind) {
			return ErrNotATurn
		}
		if s.cur.extUsed {
			return ErrAlreadyExtended
		}
		s.cur.extended, s.cur.extUsed, s.curRec.Extended = true, true, true
		s.rem += ExtensionDuration
	case AdjReorder:
		return s.reorder(a.Order)
	case AdjDone:
		if s.cur == nil {
			return ErrNoCurrentSlot
		}
		if !timed(s.cur.kind) {
			return ErrNotATurn
		}
		if s.cur.owner != a.By {
			// a topic without an owner, or whose owner has been gone longer than
			// Grace (a blip keeps it theirs, PR 80 m2), is closed by the master (T1)
			if s.cur.kind != KindTopic || s.cur.owner != "" && s.connectedView(s.cur.owner, a.At, a.At, s.g) {
				return ErrNotSpeaker
			}
			if s.master != a.By {
				return ErrNotMaster
			}
		}
		s.doneCurrent()
	case AdjEndEarlyRequest:
		return s.request(a)
	case AdjEndEarlyDecline:
		return s.decline(a)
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
	if closings > 1 || in.Plan.MinTurn < 0 || in.Plan.LateTurnDuration < 0 || in.Plan.MaxPause < 0 {
		return ErrInvalidPlan
	}
	for _, id := range in.Expected {
		if id == "" {
			return ErrEmptyParticipantID
		}
		if ids["late-"+id] {
			return ErrDuplicateSlotID
		}
	}
	for id := range in.Connections {
		if id == "" {
			return ErrEmptyParticipantID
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
		planned: map[string]time.Duration{}, conns: map[string][]conn{}, expected: map[string]bool{}, maxPause: in.Plan.MaxPause,
		voterSet: set(in.Voters), masterSet: set(in.MasterEligible)}
	if s.maxPause == 0 {
		s.maxPause = DefaultMaxPause
	}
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
	for _, id := range in.Expected {
		if _, ok := s.planned[id]; !ok && !contains(extra, id) {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	s.ids = append(s.ids, extra...)
	s.nExp = len(s.ids)
	for _, id := range s.ids {
		s.expected[id] = true
	}
	var obs []string
	for id := range in.Connections {
		if !s.expected[id] {
			obs = append(obs, id)
		}
	}
	sort.Strings(obs)
	s.ids = append(s.ids, obs...)
	for _, id := range s.ids {
		s.idSet[id] = true
	}
	res := Result{Now: s.now, CurrentIndex: -1, Observers: []string{}, Expected: []ExpectedMember{}, Pending: []PendingTurn{}, Slots: []SlotResult{}, EarlyEnds: []EarlyEndRecord{},
		Unscheduled: []string{}, Rejected: []Rejection{}, NotYetEffective: []int{}, ReviewReasons: []string{}}
	s.normalise(&res)
	for _, m := range s.marks { // instants at which evidence took effect, up to Now
		if !m.After(s.now) {
			res.Version++
		}
	}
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
		res.Version++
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
	if s.now.Before(s.in.Start) {
		s.proj = true // nothing has happened yet: every slot is a projection
	}
	s.begin()
	s.advance(s.now)
	res.Version += s.receipts + s.events
	for _, b := range []time.Time{s.in.Start, s.in.End, s.in.End.Add(in.Extension)} { // wall-clock phase boundaries
		if !s.now.Before(b) {
			res.Version++
		}
	}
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
		rem := s.rem
		if s.cur.kind != KindClosing && s.c.Sub(s.now) < rem {
			rem = s.c.Sub(s.now)
		}
		res.SlotElapsed, res.SlotRemaining, res.Speaker = s.cur.duration()-s.rem, rem, curRec.OwnerID
	}
	res.EffectiveNow = s.now
	if phase == PhaseWaiting {
		res.Waiting = s.waiting()
	}
	if phase == PhaseStructured || phase == PhaseWaiting {
		res.Paused = s.paused
		if s.paused {
			res.PausedAt, res.EffectiveNow = s.pausedAt, s.pausedAt
			res.PauseEndsAt = s.pauseSince.Add(s.maxPause)
			if !s.closingStarted && s.c.Before(res.PauseEndsAt) {
				res.PauseEndsAt = s.c
			}
		}
	}
	res.Phase, res.Informal = phase, phase == PhaseInformal || phase == PhaseExtension
	res.Master = s.master
	voters := s.voters(s.now, s.now)
	for _, e := range s.earlyEnds { // snapshot at Now: the projection below must not lapse a request
		c := *e
		if c.Outcome == EarlyEndPending {
			c.Voters = voters
		}
		res.EarlyEnds = append(res.EarlyEnds, c)
	}
	res.Provisional = s.open != nil && !s.open.ApprovedAt.IsZero()
	waitingProvisional := phase == PhaseWaiting && !s.bt.IsZero() && s.bt.Add(s.g).After(s.now)
	res.ctl = s.controls()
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
			case r.projected:
				r.Status = StatusPending
			case curRec != nil && i == curIdx:
				r.Status = StatusCurrent
			default:
				r.Status = StatusDone
			}
		}
		if !r.projected {
			r.Provisional = r.finalAt.After(s.now)
			r.Final = !r.Provisional
			if r.Provisional {
				r.ProvisionalUntil = r.finalAt
			} else {
				res.Version++
			}
			res.Provisional = res.Provisional || r.Provisional
		}
		if i == curIdx && curRec != nil {
			res.CurrentIndex = i
		}
		if r.Status == StatusPending && r.Kind == KindTurn {
			res.Pending = append(res.Pending, PendingTurn{SlotID: r.ID, OwnerID: r.OwnerID})
		}
		if r.Status == StatusPending && timed(r.Kind) && res.Next == nil {
			res.Next = &NextSlot{SlotID: r.ID, OwnerID: r.OwnerID, Kind: r.Kind, Title: r.Title}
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
	res.ExtensionEnd, res.ScheduledEnd = s.in.End.Add(in.Extension), s.in.End
	type cand struct {
		id string
		at time.Time
	}
	var un []cand
	for _, id := range s.ids[:s.nExp] {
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
	for i, id := range s.ids {
		if i >= s.nExp {
			res.Observers = append(res.Observers, id)
			continue
		}
		st := StateAbsent
		switch {
		case s.connected(id, s.now):
			st = StateConnected
		case len(s.conns[id]) > 0:
			st = StateLeft
		}
		res.Expected = append(res.Expected, ExpectedMember{ID: id, State: st})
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
			// Wake marks are the instants this evidence takes effect: never a provider instant earlier
			// than the evidence was received.
			s.receipts++
			eff := later(c.start, c.startRecv)
			marks[eff], marks[eff.Add(s.g)] = true, true
			if c.end != nil {
				s.receipts++
				eff = later(*c.end, c.endRecv)
				marks[eff], marks[eff.Add(s.g)], marks[later(c.end.Add(s.g), c.endRecv)] = true, true, true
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

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// waiting says who the room is waiting for (PhaseWaiting only).
func (s *sim) waiting() *Waiting {
	w := &Waiting{Until: s.c, Reason: WaitAbsent, For: []string{}}
	connected, topic := []string{}, false
	for _, sl := range s.queue { // only turns and topics can be unrunnable; a blocked first attempt returns at once
		if sl.kind == KindTopic { // a topic never waits for its owner: it is queued only because it does not fit
			topic = true
			continue
		}
		if sl.attempt == 1 && !s.connected(sl.owner, s.now) {
			return &Waiting{For: []string{sl.owner}, Until: s.bt.Add(s.g), Reason: WaitGrace}
		}
		if s.connected(sl.owner, s.now) {
			connected = append(connected, sl.owner)
		} else if !contains(w.For, sl.owner) {
			w.For = append(w.For, sl.owner)
		}
	}
	if len(connected) > 0 || topic {
		w.Reason, w.For = WaitNoFit, connected
	}
	return w
}
