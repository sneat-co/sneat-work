package room4meetingus

import (
	"time"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// The decisions of an entry's first transaction (tx1) that do not depend on
// the room's current load (devices, gate capacity, the request budget). tx1
// and SettleIntentFailure both decide through these functions, so the two
// can never disagree about the same press (review of PR 85, M1).

// pressVerdict is the outcome of the authority, the window and the short
// horizon for a press at `at`: the refusal reason ("" admissible so far) and
// whether the attempt is excluded from session review, exactly as tx1 stores
// it (a product policy refusal; putAttempt adds every retry-class reason).
func pressVerdict(v verdict, at time.Time) (r c.Reason, excluded bool) {
	r = v.reason
	if r == "" {
		r = tooLate(v, at) // the final seconds before the edge (short horizon)
	}
	return r, v.byAuthority
}

// newRoomVerdict is the refusal of a press at `at` when the room does not
// exist: during the extension there is nobody to reconnect to.
func newRoomVerdict(v verdict) c.Reason {
	if v.extension {
		return c.ReasonEnded
	}
	return ""
}

// joinVerdict is the refusal of a press at `at` into the room's current
// epoch (gate g, number epoch), from the gate alone. roll is the close reason
// when the epoch rolls over (outside the extension a new epoch then opens);
// due reports that the epoch's own deadline has passed (tx1 begins the close).
func (s *Service) joinVerdict(g *GateRecord, epoch int, v verdict, userID string, at time.Time) (r c.Reason, roll CloseReason, due bool) {
	if roll = g.rollsOver(v.sched, at); roll != "" {
		switch {
		case v.extension:
			return c.ReasonEnded, roll, false // nobody entered the new epoch: nobody reconnects to it
		case epoch >= MaxEpochs:
			return c.ReasonProviderUnavailable, roll, false // fail closed: a room never rolls over without bound
		}
		return "", roll, false
	}
	_, known := g.participant(userID)
	switch {
	case g.State != GateOpen:
		return g.closedRefusal(), "", false
	case g.Account != s.cf.account || g.Mode != string(s.cf.mode):
		return c.ReasonProviderUnavailable, "", false // another account's room: no provider call, no token (review 2 minor 4)
	case !at.Before(g.ClosesAt):
		return c.ReasonEnded, "", true // the epoch's own deadline (read when it was created) has passed
	case !at.Before(g.EndsAt) && !known:
		return c.ReasonEnded, "", false // the extension admits reconnects only: this person never entered the epoch
	}
	return "", "", false
}

// asOf is the gate as it was at `at`, for the facts a later read can still
// tell: an epoch whose close began after `at` was open then. Participants
// only grow, and nobody new joins the extension, so "not a participant now"
// means "not one at `at`".
func (g GateRecord) asOf(at time.Time) *GateRecord {
	if g.State != GateOpen && g.ClosingAt != nil && at.Before(*g.ClosingAt) {
		g.State, g.CloseReason = GateOpen, ""
	}
	return &g
}
