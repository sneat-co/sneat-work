package roomagenda4meetingus

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/room4meetingus"
)

// Kind is a client adjustment kind (the wire names).
type Kind string

// Adjustment kinds. MasterRelease and Reorder are additive to the F16b list.
const (
	KindExtend60        Kind = "extend_60"
	KindDone            Kind = "done"
	KindSkip            Kind = "skip"
	KindPause           Kind = "pause"
	KindResume          Kind = "resume"
	KindMasterSet       Kind = "master_set"
	KindMasterRelease   Kind = "master_release"
	KindReorder         Kind = "reorder"
	KindEarlyEndPropose Kind = "early_end_propose"
	KindEarlyEndVote    Kind = "early_end_vote"
)

// Votes of KindEarlyEndVote.
const (
	VoteApprove = "approve"
	VoteDecline = "decline"
)

var coreKinds = map[Kind]agenda.AdjustmentKind{
	KindExtend60: agenda.AdjExtend, KindDone: agenda.AdjDone, KindSkip: agenda.AdjSkip, KindPause: agenda.AdjPause,
	KindResume: agenda.AdjResume, KindMasterSet: agenda.AdjMasterSet, KindMasterRelease: agenda.AdjMasterRelease,
	KindReorder: agenda.AdjReorder, KindEarlyEndPropose: agenda.AdjEndEarlyRequest,
}

// AdjustRequest is one client adjustment.
type AdjustRequest struct {
	UserID string
	room4meetingus.Location
	// RequestID is the client's idempotency key ([A-Za-z0-9_-]{16,64}): a
	// replay of an applied request is answered applied and writes nothing.
	RequestID string
	Kind      Kind
	// Vote is approve or decline, for KindEarlyEndVote only.
	Vote string
	// BasedOnVersion is the timelineVersion the client acted on (every kind
	// but a vote): a different current version is stale.
	BasedOnVersion int64
	// RequestedAt is the requestedAt of the early-end request voted on
	// (KindEarlyEndVote only): another open request is stale.
	RequestedAt time.Time
	// Order is the new order of the pending turn owners (KindReorder only).
	Order []string
}

// Outcome of an adjustment.
type Outcome string

// Outcomes.
const (
	OutcomeApplied Outcome = "applied"
	OutcomeRefused Outcome = "refused"
	OutcomeStale   Outcome = "stale"
)

// Refusal reasons of the room (the agenda core's refusals are its Error codes).
const (
	ReasonAdjustmentLimit = "adjustment_limit"
	// ReasonRetry: the server could not stamp the adjustment in time (a
	// clock behind the last stamped adjustment, or a transaction slower
	// than Grace); retry after RetryAfter.
	ReasonRetry = "retry"
)

// AdjustResult is the outcome and the viewer's fresh view (none for not_found).
type AdjustResult struct {
	Outcome Outcome
	// Reason: not_found, an agenda core Error code (not_master,
	// already_extended, ...), adjustment_limit, retry or
	// schedule_unavailable; "" when applied or stale.
	Reason     string
	RetryAfter time.Duration
	View       View
}

func (r AdjustRequest) valid() bool {
	if !room4meetingus.ValidID(r.UserID) || !r.Valid() || !room4meetingus.ValidRequestID(r.RequestID) {
		return false
	}
	if (r.Kind == KindEarlyEndVote) != (r.Vote != "") || (r.Kind == KindEarlyEndVote) != !r.RequestedAt.IsZero() ||
		(r.Kind == KindReorder) != (r.Order != nil) {
		return false
	}
	if r.Kind == KindEarlyEndVote {
		return r.Vote == VoteApprove || r.Vote == VoteDecline
	}
	if _, ok := coreKinds[r.Kind]; !ok {
		return false
	}
	return r.Order == nil || validIDs(r.Order, maxRoster, true) && len(r.Order) > 0
}

func (r AdjustRequest) core() agenda.AdjustmentKind {
	switch {
	case r.Kind != KindEarlyEndVote:
		return coreKinds[r.Kind]
	case r.Vote == VoteApprove:
		return agenda.AdjEndEarlyApprove
	}
	return agenda.AdjEndEarlyDecline
}

// stamp is the server instant of an adjustment: the clock rounded UP to the
// millisecond (the wire precision, so a client can echo requestedAt exactly;
// rounding up never backdates).
func stamp(t time.Time) time.Time {
	r := t.Truncate(time.Millisecond)
	if r.Before(t) {
		r = r.Add(time.Millisecond)
	}
	return r
}

// Adjust applies one adjustment: the only write path of the agenda. One
// read-write transaction re-checks authority, reads the plan, the epoch's
// gate, adjustment log and connection facts (every read before the write),
// validates the adjustment against a fresh Compute at the server's stamp and
// appends it with the next Seq. Concurrent conflicting adjustments are
// serialised by the log document: exactly one wins, the others see a new
// version (stale) or the core's refusal.
func (s *Service) Adjust(ctx context.Context, req AdjustRequest) (AdjustResult, error) {
	if !req.valid() {
		return AdjustResult{}, room4meetingus.ErrInvalidRequest
	}
	if err := s.room.LimitUser(ctx, room4meetingus.OpAgendaAdjust, req.UserID); err != nil {
		return AdjustResult{}, err
	}
	b, ok := s.binding(req.Location)
	if !ok {
		return AdjustResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(c.ReasonNotFound)}, nil
	}
	var res AdjustResult
	wrote := false
	err := facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		res, wrote, err = s.adjust(ctx, tx, b, req)
		return err
	})
	if errors.Is(err, room4meetingus.ErrInvalidRequest) {
		return AdjustResult{}, err
	}
	if err != nil {
		return AdjustResult{}, unavailable(err)
	}
	if wrote {
		s.cache.invalidate(req.Location)
	}
	return res, nil
}

func (s *Service) adjust(ctx context.Context, tx dal.ReadwriteTransaction, b room4meetingus.ProductBinding, req AdjustRequest) (AdjustResult, bool, error) {
	loc := req.Location
	m, ok, err := s.room.AuthorizeMember(ctx, tx, b, req.UserID, loc, s.room.Now())
	if err != nil {
		return AdjustResult{}, false, err
	}
	if !ok {
		return AdjustResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(c.ReasonNotFound)}, false, nil
	}
	at := stamp(s.room.Now()) // the adjustment's server instant; the evidence is read as of it
	st, err := s.read(ctx, tx, b, loc, at)
	if err != nil {
		return AdjustResult{}, false, err
	}
	if s.afterReads != nil {
		s.afterReads()
	}
	refuse := func(reason string, in agenda.Input, base agenda.Result) AdjustResult {
		return AdjustResult{Outcome: OutcomeRefused, Reason: reason, View: view(in, base, m.ContactID)}
	}
	in, base, valid := st.compute(loc, at)
	if !valid {
		r := c.ReasonScheduleUnavailable
		return AdjustResult{Outcome: OutcomeRefused, Reason: string(r), View: reasonView(r)}, false, nil
	}
	if e, replay := st.log.find(req.UserID, req.RequestID); replay {
		if e.Kind != req.core() {
			return AdjustResult{}, false, room4meetingus.ErrInvalidRequest // one request id, two intents
		}
		return AdjustResult{Outcome: OutcomeApplied, View: view(in, base, m.ContactID)}, false, nil
	}
	if st.epoch < 1 {
		return refuse(string(agenda.ErrNotConnected), in, base), false, nil // nobody has entered the room
	}
	if len(st.log.Entries) >= MaxAdjustments {
		return refuse(ReasonAdjustmentLimit, in, base), false, nil
	}
	if last := st.log.lastAt(); last.After(at) {
		r := refuse(ReasonRetry, in, base)
		r.RetryAfter = last.Sub(at)
		return r, false, nil
	}
	if stale(req, base) {
		return AdjustResult{Outcome: OutcomeStale, View: view(in, base, m.ContactID)}, false, nil
	}
	entry := LogEntry{Seq: st.log.Seq + 1, Kind: req.core(), At: at, By: m.ContactID, UserID: req.UserID, RequestID: req.RequestID, Order: req.Order}
	adj := agenda.Adjustment{Seq: entry.Seq, Kind: entry.Kind, At: at, By: entry.By, Order: entry.Order}
	inAfter, after, valid := st.compute(loc, at, adj)
	if !valid {
		return refuse(string(agenda.ErrInvalidPlan), in, base), false, nil
	}
	for _, r := range after.Rejected {
		if r.Seq == entry.Seq {
			return refuse(string(r.Err), in, base), false, nil
		}
	}
	if at.Before(s.room.Now().Add(-Grace)) { // finding m4: never stamp older than now - Grace
		r := refuse(ReasonRetry, in, base)
		r.RetryAfter = time.Second
		return r, false, nil
	}
	st.log.Seq = entry.Seq
	st.log.Entries = append(slices.Clone(st.log.Entries), entry)
	if err := tx.Set(ctx, record.NewRecordWithData(LogKey(loc, st.epoch), &st.log)); err != nil {
		return AdjustResult{}, false, err
	}
	return AdjustResult{Outcome: OutcomeApplied, View: view(inAfter, after, m.ContactID)}, true, nil
}

// stale reports an adjustment made on an outdated view: any kind but a vote
// must be based on the current timelineVersion; a vote must name the open
// early-end request (a vote with no open request is the core's refusal).
func stale(req AdjustRequest, base agenda.Result) bool {
	if req.Kind != KindEarlyEndVote {
		return req.BasedOnVersion != base.Version
	}
	for _, e := range base.EarlyEnds {
		if e.Outcome == agenda.EarlyEndPending {
			return !e.RequestedAt.Equal(req.RequestedAt)
		}
	}
	return false
}
