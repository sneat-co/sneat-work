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
	// PersonalReorders is how many reorders one person may store per epoch
	// (they count toward PersonalAdjustments as well) (PR 79 R3-m1).
	PersonalReorders = 5
	// MaxLogBytes is the log's byte budget (Firestore's size rules,
	// logBytes) for every kind but done: an adjustment that could take the
	// log past it is refused adjustment_limit, far below the 1 MiB document
	// limit (PR 79 R3-m1).
	MaxLogBytes = 512 << 10
	// HardLogBytes is the budget done is held to. Every other kind stops at
	// MaxLogBytes and the at most 2 * (maxRoster + MaxItems) dones ever
	// stored add well under 384 KiB (128-character ids), so done never
	// reaches it; it only keeps the document write from ever failing.
	HardLogBytes = 900 << 10
	// entryReserve bounds the stored size of one log entry (128-character
	// ids, 256 order indices): a budget is checked before the write against
	// the log's size plus this.
	entryReserve = 4 << 10
)

// Done by the current speaker is accepted even with the log full (R2-M2):
// it bypasses every budget but HardLogBytes and may take the log past
// MaxAdjustments. It stays bounded without a counter: the core applies a
// done only to the current turn or topic (by its owner, or for a topic by
// the master), once per attempt (the slot ends), and a slot has at most two
// attempts, so at most 2 * (maxRoster + MaxItems) = 712 dones are ever
// stored (about 210 KB, far inside the 1 MiB limit).

func vote(k agenda.AdjustmentKind) bool {
	return k == agenda.AdjEndEarlyApprove || k == agenda.AdjEndEarlyDecline
}

// budget is the room's refusal of kind by "by" at now given the stored
// adjustments and the result they compute to: adjustment_limit, with the
// wait for a cooldown. One person's limit refuses only that person.
//
// size is the stored log's byte size (logBytes): the byte budget is checked
// before the write, MaxLogBytes for every kind and HardLogBytes for done.
func budget(adjs []agenda.Adjustment, res agenda.Result, by string, kind agenda.AdjustmentKind, now time.Time, size int) (string, time.Duration) {
	if kind == agenda.AdjDone {
		if size+entryReserve > HardLogBytes {
			return ReasonAdjustmentLimit, 0
		}
		return "", 0
	}
	var actions, votes, proposals, reorders int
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
		if a.Kind == agenda.AdjReorder {
			reorders++
		}
		if a.Kind == agenda.AdjMasterSet && a.At.After(lastSet) {
			lastSet = a.At
		}
	}
	reserved := kind == agenda.AdjEndEarlyApprove
	switch {
	case len(adjs) >= MaxAdjustments, size+entryReserve > MaxLogBytes,
		kind == agenda.AdjReorder && reorders >= PersonalReorders,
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
	// Order is the reorder as contact ids (entries stored before R3-m1);
	// OrderIdx is the reorder as indices into the plan's Roster (R3-m1: a
	// reorder over 256 long ids no longer costs tens of KB). A reorder is
	// only ever applied after StartsAt, when the plan (and so the roster) is
	// pinned, so the indices always refer to the roster it was made on.
	Order    []string `json:"order,omitempty" firestore:"order,omitempty"`
	OrderIdx []int    `json:"orderIdx,omitempty" firestore:"orderIdx,omitempty"`
	// Digest is the request body's digest: a replay with another body is
	// invalid_request (PR 79 m2).
	Digest string `json:"digest" firestore:"digest"`
}

func (l LogRecord) adjustments(roster []string) []agenda.Adjustment {
	out := make([]agenda.Adjustment, len(l.Entries))
	for i, e := range l.Entries {
		order := e.Order
		if e.OrderIdx != nil {
			order = decodeOrder(e.OrderIdx, roster)
		}
		out[i] = agenda.Adjustment{Seq: e.Seq, Kind: e.Kind, At: e.At, By: e.By, Order: order}
	}
	return out
}

// encodeOrder stores a reorder as indices into roster (-1 for an id not on
// it, which decodes to "" and so is refused by the core).
func encodeOrder(order, roster []string) []int {
	if order == nil {
		return nil
	}
	at := make(map[string]int, len(roster))
	for i, id := range roster {
		at[id] = i
	}
	out := make([]int, len(order))
	for i, id := range order {
		out[i] = -1
		if j, ok := at[id]; ok {
			out[i] = j
		}
	}
	return out
}

// decodeOrder is encodeOrder's inverse; an index off the roster is "" (the
// core refuses such a reorder: fail closed).
func decodeOrder(idx []int, roster []string) []string {
	out := make([]string, len(idx))
	for i, j := range idx {
		if j >= 0 && j < len(roster) {
			out[i] = roster[j]
		}
	}
	return out
}

// logBytes is the stored size of the log by Firestore's document size rules:
// the document name and 32 bytes, a field's name plus one byte, a string
// its length plus one byte, an integer or a timestamp 8 bytes, an array or
// map the sum of its values.
func logBytes(loc room4meetingus.Location, epoch int, l LogRecord) int {
	n := len(LogKey(loc, epoch).String()) + 1 + 32 + fieldBytes("seq") + 8 + fieldBytes("entries")
	for _, e := range l.Entries {
		n += entryBytes(e)
	}
	return n
}

func fieldBytes(name string) int { return len(name) + 1 }

func strBytes(name, v string) int { return fieldBytes(name) + len(v) + 1 }

func entryBytes(e LogEntry) int {
	n := fieldBytes("seq") + 8 + strBytes("kind", string(e.Kind)) + fieldBytes("at") + 8 + strBytes("by", e.By) +
		strBytes("userID", e.UserID) + strBytes("requestID", e.RequestID) + strBytes("digest", e.Digest)
	if e.Order != nil {
		n += fieldBytes("order")
		for _, id := range e.Order {
			n += len(id) + 1
		}
	}
	if e.OrderIdx != nil {
		n += fieldBytes("orderIdx") + 8*len(e.OrderIdx)
	}
	return n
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
