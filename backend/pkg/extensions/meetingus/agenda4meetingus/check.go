package agenda4meetingus

import "time"

// controls is the adjustable state of the simulation at Now: exactly what
// apply consults, captured before the projection past Now.
type controls struct {
	now, start, end     time.Time
	grace               time.Duration
	known, connected    map[string]bool
	voterSet, masterSet map[string]bool
	master              string
	paused, ended       bool
	hasCur              bool
	curKind             SlotKind
	curOwner            string
	curOwnerHeld        bool // the current owner is connected, or gone for at most Grace (PR 80 m2)
	curExtUsed          bool
	queueTurns          []string
	open                bool
	approvals           []string
	lastLapsed          bool
}

func (s *sim) controls() controls {
	c := controls{now: s.now, start: s.in.Start, end: s.in.End, grace: s.g, known: s.idSet, connected: map[string]bool{},
		voterSet: s.voterSet, masterSet: s.masterSet, master: s.master, paused: s.paused, ended: s.ended, queueTurns: []string{}}
	for _, id := range s.ids {
		if s.connected(id, s.now) {
			c.connected[id] = true
		}
	}
	if s.cur != nil {
		c.hasCur, c.curKind, c.curOwner, c.curExtUsed = true, s.cur.kind, s.cur.owner, s.cur.extUsed
		c.curOwnerHeld = s.cur.owner != "" && s.connectedView(s.cur.owner, s.now, s.now, s.g)
	}
	for _, sl := range s.queue {
		if sl.kind == KindTurn {
			c.queueTurns = append(c.queueTurns, sl.owner)
		}
	}
	if s.open != nil {
		c.open, c.approvals = true, append([]string{}, s.open.Approvals...)
	}
	n := len(s.earlyEnds)
	c.lastLapsed = n > 0 && s.earlyEnds[n-1].Outcome == EarlyEndLapsed
	return c
}

// QueuedTurns are the owners of the turns waiting in the queue at Now, in
// queue order: the order a reorder must permute.
func (r Result) QueuedTurns() []string { return append([]string{}, r.ctl.queueTurns...) }

// Check reports the refusal an adjustment of kind by participant by, with
// order for a reorder, would get if it were the next adjustment at Now ("":
// it would be applied). It reads the result only (no second Compute) and
// agrees with appending the adjustment and computing again (property
// tested).
func (r Result) Check(kind AdjustmentKind, by string, order []string) Error {
	c := r.ctl
	master := kind == AdjMasterSet || kind == AdjMasterRelease
	power := kind == AdjPause || kind == AdjResume || kind == AdjSkip || kind == AdjExtend || kind == AdjReorder
	early := kind == AdjEndEarlyRequest || kind == AdjEndEarlyApprove || kind == AdjEndEarlyDecline
	switch {
	case !master && !power && !early && kind != AdjDone:
		return ErrUnknownAdjustment
	case c.now.Before(c.start) && !master:
		return ErrAdjustmentBeforeStart
	case !c.now.Before(c.end):
		return ErrAdjustmentAfterEnd
	case !c.known[by]:
		return ErrUnknownParticipant
	case kind == AdjMasterSet && !allowed(c.masterSet, by):
		return ErrNotEligible
	case early && !allowed(c.voterSet, by):
		return ErrNotVoter
	case !c.connected[by]:
		return ErrNotConnected
	case master && c.ended:
		return ErrStructuredEnded
	case kind == AdjMasterSet && c.master != "":
		return ErrMasterAlreadySet
	case kind == AdjMasterRelease && c.master != by:
		return ErrNotMaster
	case master:
		return ""
	case power && c.master != by:
		return ErrNotMaster
	case c.ended:
		return ErrStructuredEnded
	}
	return c.check(kind, by, order)
}

func (c controls) check(kind AdjustmentKind, by string, order []string) Error {
	turn := func() Error {
		switch {
		case !c.hasCur:
			return ErrNoCurrentSlot
		case !timed(c.curKind):
			return ErrNotATurn
		}
		return ""
	}
	switch kind {
	case AdjPause:
		if c.paused {
			return ErrAlreadyPaused
		}
		if !c.hasCur {
			return ErrNoCurrentSlot
		}
	case AdjResume:
		if !c.paused {
			return ErrNotPaused
		}
	case AdjSkip:
		return turn()
	case AdjExtend:
		if err := turn(); err != "" {
			return err
		}
		if c.curExtUsed {
			return ErrAlreadyExtended
		}
	case AdjReorder:
		return c.reorder(order)
	case AdjDone:
		if err := turn(); err != "" {
			return err
		}
		if c.curOwner != by {
			if c.curKind != KindTopic || c.curOwnerHeld {
				return ErrNotSpeaker
			}
			if c.master != by {
				return ErrNotMaster
			}
		}
	case AdjEndEarlyRequest:
		if c.open {
			return ErrEndEarlyInProgress
		}
		if c.end.Sub(c.now) < c.grace+EndEarlyMargin {
			return ErrEndEarlyTooLate
		}
	default: // approve or decline
		switch {
		case !c.open && c.lastLapsed:
			return ErrEndEarlyLapsed
		case !c.open:
			return ErrNoEndEarlyRequest
		case contains(c.approvals, by):
			return ErrAlreadyApproved
		}
	}
	return ""
}

func (c controls) reorder(order []string) Error {
	if len(order) != len(c.queueTurns) {
		return ErrReorderMismatch
	}
	seen := map[string]bool{}
	for _, o := range order {
		if !contains(c.queueTurns, o) || seen[o] {
			return ErrReorderMismatch
		}
		seen[o] = true
	}
	return ""
}
