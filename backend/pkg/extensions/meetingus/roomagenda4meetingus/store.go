package roomagenda4meetingus

import (
	"time"

	"github.com/dal-go/record"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

const (
	adjustmentsCollection = "agendaAdjustments"
	logDocID              = "log"
	// MaxAdjustments bounds the adjustment log of one epoch (about 300 bytes
	// an entry: well under the 1 MiB document limit). A full log refuses
	// further adjustments with adjustment_limit; the timeline keeps working.
	MaxAdjustments = 256
	// ReservedAdjustments of the log are kept for done and early-end
	// approvals ONLY: no other kind may fill the log beyond MaxAdjustments -
	// ReservedAdjustments (PR 79 R2-M2).
	ReservedAdjustments = 32
	// PersonalAdjustments is how many adjustments other than votes and done
	// one person may store per epoch (M1). Votes and done never count.
	PersonalAdjustments = 40
	// PersonalVotes is how many votes (approve or decline) one person may
	// store per epoch, on their own counter (R2-M2).
	PersonalVotes = 20
	// PersonalProposals is how many early-end proposals one person may make
	// per epoch (R2-M2).
	PersonalProposals = 3
	// ProposalCooldown follows a person's declined, lapsed or moot proposal
	// before they may propose again (R2-M2).
	ProposalCooldown = 60 * time.Second
	// MasterSetCooldown is how often one person may take the master seat.
	MasterSetCooldown = 30 * time.Second
)

// Done by the current speaker is ALWAYS accepted, even with the log full
// (R2-M2): it bypasses every budget and may take the log past
// MaxAdjustments. It stays bounded without a counter: the core applies a
// done only by the owner of the current turn, once per turn attempt (the
// turn ends), and a turn has at most two attempts, so at most 2 * maxRoster
// = 512 dones are ever stored (about 150 KB, far inside the 1 MiB limit).

func vote(k agenda.AdjustmentKind) bool {
	return k == agenda.AdjEndEarlyApprove || k == agenda.AdjEndEarlyDecline
}

// budget is the room's refusal of kind by "by" at now given the stored
// adjustments and the result they compute to: adjustment_limit, with the
// wait for a cooldown. One person's limit refuses only that person.
func budget(adjs []agenda.Adjustment, res agenda.Result, by string, kind agenda.AdjustmentKind, now time.Time) (string, time.Duration) {
	if kind == agenda.AdjDone {
		return "", 0
	}
	var actions, votes, proposals int
	var lastSet time.Time
	for _, a := range adjs {
		if a.By != by {
			continue
		}
		switch {
		case vote(a.Kind):
			votes++
		case a.Kind != agenda.AdjDone:
			actions++
		}
		if a.Kind == agenda.AdjEndEarlyRequest {
			proposals++
		}
		if a.Kind == agenda.AdjMasterSet && a.At.After(lastSet) {
			lastSet = a.At
		}
	}
	reserved := kind == agenda.AdjEndEarlyApprove
	switch {
	case len(adjs) >= MaxAdjustments,
		!reserved && len(adjs) >= MaxAdjustments-ReservedAdjustments,
		vote(kind) && votes >= PersonalVotes,
		!vote(kind) && actions >= PersonalAdjustments,
		kind == agenda.AdjEndEarlyRequest && proposals >= PersonalProposals:
		return ReasonAdjustmentLimit, 0
	case kind == agenda.AdjMasterSet && !lastSet.IsZero() && now.Sub(lastSet) < MasterSetCooldown:
		return ReasonAdjustmentLimit, MasterSetCooldown - now.Sub(lastSet)
	case kind == agenda.AdjEndEarlyRequest:
		if until := proposalCooldown(res, by); now.Before(until) {
			return ReasonAdjustmentLimit, until.Sub(now)
		}
	}
	return "", 0
}

// proposalCooldown is when by may propose again after their last proposal
// ended without an early end (declined at DeclinedAt; lapsed or moot by
// LapsesAt): 60 s later. Zero when none.
func proposalCooldown(res agenda.Result, by string) time.Time {
	var until time.Time
	for _, e := range res.EarlyEnds {
		if e.RequestedBy != by || e.Outcome == agenda.EarlyEndPending || e.Outcome == agenda.EarlyEndApproved {
			continue
		}
		end := e.LapsesAt
		if e.Outcome == agenda.EarlyEndDeclined {
			end = e.DeclinedAt
		}
		until = end.Add(ProposalCooldown)
	}
	return until
}

// LogKey is .../rooms/{product~meetingID}/epochs/{e}/agendaAdjustments/log:
// the one append-only adjustment log of an epoch. Every adjustment reads and
// writes this one document, so the database's transaction conflict detection
// serialises concurrent writers.
func LogKey(loc room4meetingus.Location, epoch int) *record.Key {
	return record.NewKeyWithParentAndID(room4meetingus.EpochKey(loc, epoch), adjustmentsCollection, logDocID)
}

// LogRecord is the adjustment log of an epoch. Entries are append-only, in
// Seq order; Seq is the last sequence number issued.
type LogRecord struct {
	Seq     int        `json:"seq" firestore:"seq"`
	Entries []LogEntry `json:"entries" firestore:"entries"`
}

// LogEntry is one applied adjustment. By is the actor's contact id (what the
// agenda core sees); UserID and RequestID identify the client request for
// idempotency.
type LogEntry struct {
	Seq       int                   `json:"seq" firestore:"seq"`
	Kind      agenda.AdjustmentKind `json:"kind" firestore:"kind"`
	At        time.Time             `json:"at" firestore:"at"`
	By        string                `json:"by" firestore:"by"`
	UserID    string                `json:"userID" firestore:"userID"`
	RequestID string                `json:"requestID" firestore:"requestID"`
	Order     []string              `json:"order,omitempty" firestore:"order,omitempty"`
	// Digest is the request body's digest: a replay with another body is
	// invalid_request (PR 79 m2).
	Digest string `json:"digest" firestore:"digest"`
}

func (l LogRecord) adjustments() []agenda.Adjustment {
	out := make([]agenda.Adjustment, len(l.Entries))
	for i, e := range l.Entries {
		out[i] = agenda.Adjustment{Seq: e.Seq, Kind: e.Kind, At: e.At, By: e.By, Order: e.Order}
	}
	return out
}

func (l LogRecord) find(userID, requestID string) (LogEntry, bool) {
	for _, e := range l.Entries {
		if e.UserID == userID && e.RequestID == requestID {
			return e, true
		}
	}
	return LogEntry{}, false
}

func (l LogRecord) lastAt() time.Time {
	if len(l.Entries) == 0 {
		return time.Time{}
	}
	return l.Entries[len(l.Entries)-1].At
}
