package roomagenda4meetingus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"

	agenda "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/agenda4meetingus"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/feed4meetingus"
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
	VoteApprove = agenda.VoteApprove
	VoteDecline = agenda.VoteDecline
)

var coreKinds = map[Kind]agenda.AdjustmentKind{
	KindExtend60: agenda.AdjExtend, KindDone: agenda.AdjDone, KindSkip: agenda.AdjSkip, KindPause: agenda.AdjPause,
	KindResume: agenda.AdjResume, KindMasterSet: agenda.AdjMasterSet, KindMasterRelease: agenda.AdjMasterRelease,
	KindReorder: agenda.AdjReorder, KindEarlyEndPropose: agenda.AdjEndEarlyRequest,
}

// SlotRef names a slot attempt of the timeline (slots[].id, .attempt).
type SlotRef struct {
	ID      string
	Attempt int
}

// AdjustRequest is one client adjustment.
type AdjustRequest struct {
	UserID string
	room4meetingus.Location
	// RequestID is the client's idempotency key ([A-Za-z0-9_-]{16,64}): a
	// replay of an applied request with the same body is answered applied
	// and writes nothing; with another body it is invalid_request (m2).
	RequestID string
	Kind      Kind
	// Vote is approve or decline, for KindEarlyEndVote only.
	Vote string
	// What the client acted on (m1: staleness is scoped to what the kind
	// touches, so unrelated evidence never makes an action stale):
	//   - BasedOnSlot (required for extend_60, done and skip, absent
	//     otherwise): the current slot's id and attempt;
	//   - BasedOnVersion (reorder only): the timelineVersion;
	//   - early_end_propose: no open proposal and the structured part
	//     running (R2-m3; a disconnected proposer is the core's refusal);
	//   - RequestedAt (required for early_end_vote, absent otherwise): the
	//     requestedAt of the open early-end request;
	//   - pause / resume: the paused flag the kind implies (pause on a paused
	//     agenda, resume on a running one, is stale);
	//   - master_set / master_release: the master the kind implies (none for
	//     master_set, the viewer for master_release).
	BasedOnSlot    *SlotRef
	BasedOnVersion int64
	RequestedAt    time.Time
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
	// ReasonAdjustmentLimit: the person's or the log's adjustment budget,
	// or the master_set cooldown (with RetryAfter) (M1).
	ReasonAdjustmentLimit = "adjustment_limit"
	// ReasonRetry: the server could not stamp the adjustment in time (a
	// clock behind the last stamped adjustment, or a transaction slower
	// than Grace); retry after RetryAfter.
	ReasonRetry = "retry"
)

// Why a stale adjustment is stale (R2-m3): what changed since the view the
// client acted on.
const (
	StaleSpeakerChanged  = "speaker_changed"
	StaleMasterChanged   = "master_changed"
	StalePausedChanged   = "paused_changed"
	StaleProposalChanged = "proposal_changed"
	StaleTimelineChanged = "timeline_changed"
)

// AdjustResult is the outcome and the viewer's fresh view (none for not_found).
type AdjustResult struct {
	Outcome Outcome
	// StaleBecause is set for OutcomeStale.
	StaleBecause string
	// Reason: not_found, an agenda core Error code (not_master,
	// already_extended, ...), adjustment_limit, retry or
	// schedule_unavailable; "" when applied or stale.
	Reason     string
	RetryAfter time.Duration
	View       View
}

// AdjustWire is the room_agenda_adjust response body (README wire table).
type AdjustWire struct {
	Outcome      Outcome `json:"outcome"`
	StaleBecause string  `json:"staleBecause,omitempty"`
	Reason       string  `json:"reason,omitempty"`
	// RetryAfter is whole seconds (at least 1) whenever the server asks the
	// client to wait (retry, the master_set cooldown); also the Retry-After
	// header.
	RetryAfter *int64 `json:"retryAfter,omitempty"`
	View       View   `json:"view"`
}

// Wire is the response body of the result.
func (r AdjustResult) Wire() AdjustWire {
	w := AdjustWire{Outcome: r.Outcome, StaleBecause: r.StaleBecause, Reason: r.Reason, View: r.View}
	if r.RetryAfter > 0 {
		secs := max(int64(math.Ceil(r.RetryAfter.Seconds())), 1)
		w.RetryAfter = &secs
	}
	return w
}

// slotKinds act on the current slot (BasedOnSlot).
func slotKind(k Kind) bool { return k == KindExtend60 || k == KindDone || k == KindSkip }

func (r AdjustRequest) valid() bool {
	if !room4meetingus.ValidID(r.UserID) || !r.Valid() || !room4meetingus.ValidRequestID(r.RequestID) {
		return false
	}
	if (r.Kind == KindEarlyEndVote) != (r.Vote != "") || (r.Kind == KindEarlyEndVote) != !r.RequestedAt.IsZero() ||
		(r.Kind == KindReorder) != (r.Order != nil) || slotKind(r.Kind) != (r.BasedOnSlot != nil) {
		return false
	}
	if r.BasedOnSlot != nil && (!room4meetingus.ValidID(r.BasedOnSlot.ID) || r.BasedOnSlot.Attempt < 1) {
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

// digest identifies the request body (everything but the user, room and id).
func (r AdjustRequest) digest() string {
	b, _ := json.Marshal(struct {
		K  Kind      `json:"k"`
		V  string    `json:"v"`
		S  *SlotRef  `json:"s"`
		BV int64     `json:"bv"`
		RA time.Time `json:"ra"`
		O  []string  `json:"o"`
	}{r.Kind, r.Vote, r.BasedOnSlot, r.BasedOnVersion, r.RequestedAt.UTC(), r.Order})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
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

// Adjust applies one adjustment: the only write path of the agenda.
//
// It validates against the agenda snapshot's connection facts (at most
// CacheTTL old, m6) and, in one read-write transaction, re-checks
// authority and reads only the epoch's gate (the pinned plan; the live plan
// only while none is frozen) and the adjustment log: every read before the
// write. It computes at the server's stamp and appends the adjustment with
// the next Seq. Concurrent adjustments are serialised by the log document:
// exactly one wins, the others see a stale view or the core's refusal. The
// transaction never reads connection documents, so webhook and entry writes
// never make it retry (the trade-off: evidence received less than CacheTTL
// before the stamp is not yet seen; a later Compute with it may reject the
// adjustment, which then shows in rejected[]).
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
	snap, err := s.cache.get(ctx, req.Location, s.room.Now, CacheTTL, loadBound, func(ctx context.Context) (*snapshot, error) {
		return s.load(ctx, b, req.Location)
	})
	if err != nil {
		return AdjustResult{}, unavailable(err)
	}
	var res AdjustResult
	wrote := false
	err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		res, wrote, err = s.adjust(ctx, tx, b, req, snap)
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

func scheduleUnavailable() AdjustResult {
	r := c.ReasonScheduleUnavailable
	return AdjustResult{Outcome: OutcomeRefused, Reason: string(r), View: reasonView(r)}
}

func (s *Service) adjust(ctx context.Context, tx dal.ReadwriteTransaction, b room4meetingus.ProductBinding, req AdjustRequest, snap *snapshot) (AdjustResult, bool, error) {
	loc := req.Location
	m, ok, err := s.room.AuthorizeMember(ctx, tx, b, req.UserID, loc, s.room.Now())
	if err != nil {
		return AdjustResult{}, false, err
	}
	if !ok {
		return AdjustResult{Outcome: OutcomeRefused, Reason: string(c.ReasonNotFound), View: reasonView(c.ReasonNotFound)}, false, nil
	}
	if snap.reason == ReasonPlanUnavailable || snap.cp.unavailable { // R2-M1: nothing is adjustable
		v := reasonView(ReasonPlanUnavailable)
		if snap.reason == "" {
			v = snap.view(m.ContactID)
		}
		return AdjustResult{Outcome: OutcomeRefused, Reason: string(ReasonPlanUnavailable), View: v}, false, nil
	}
	if snap.epoch < 1 { // nobody had entered the room at the snapshot: nobody is connected
		if snap.reason != "" {
			return scheduleUnavailable(), false, nil
		}
		return AdjustResult{Outcome: OutcomeRefused, Reason: string(agenda.ErrNotConnected), View: snap.view(m.ContactID)}, false, nil
	}
	at := stamp(s.room.Now()) // the adjustment's server instant
	st := state{epoch: snap.epoch, conns: maps.Clone(snap.conns)}
	if err := readEpoch(ctx, tx, loc, &st); err != nil {
		return AdjustResult{}, false, err
	}
	// R2-m2: the actor's own connection is read fresh, so an actor who has
	// just left is refused at commit (never applied, then dropped).
	mine, err := feed4meetingus.ContactIntervals(ctx, tx, loc, st.epoch, *st.gate, m.ContactID)
	if err != nil {
		return AdjustResult{}, false, err
	}
	delete(st.conns, m.ContactID)
	if len(mine) > 0 {
		st.conns[m.ContactID] = mine
	}
	if err := s.resolvePlan(ctx, tx, b, loc, &st, at); err != nil {
		return AdjustResult{}, false, err
	}
	if s.afterReads != nil {
		s.afterReads()
	}
	// No pin is frozen after the start: this adjustment pins the live plan
	// (written with it, B1).
	pinNow := !st.pinned && !at.Before(st.gate.StartsAt)
	base, valid := st.compute(loc, at)
	if !valid {
		return scheduleUnavailable(), false, nil
	}
	refuse := func(reason string, wait time.Duration) AdjustResult {
		return AdjustResult{Outcome: OutcomeRefused, Reason: reason, RetryAfter: wait, View: base.view(m.ContactID)}
	}
	if e, replay := st.log.find(req.UserID, req.RequestID); replay {
		if e.Digest != req.digest() {
			return AdjustResult{}, false, room4meetingus.ErrInvalidRequest // one request id, two bodies (m2)
		}
		return AdjustResult{Outcome: OutcomeApplied, View: base.view(m.ContactID)}, false, nil
	}
	if reason, wait := budget(base.in.Adjustments, base.res, m.ContactID, req.core(), at, base.logBytes); reason != "" {
		return refuse(reason, wait), false, nil
	}
	if last := st.log.lastAt(); last.After(at) {
		return refuse(ReasonRetry, last.Sub(at)), false, nil
	}
	if why := stale(req, base.res, m.ContactID); why != "" {
		return AdjustResult{Outcome: OutcomeStale, StaleBecause: why, View: base.view(m.ContactID)}, false, nil
	}
	entry := LogEntry{Seq: st.log.Seq + 1, Kind: req.core(), At: at, By: m.ContactID, UserID: req.UserID, RequestID: req.RequestID,
		OrderIdx: encodeOrder(req.Order, st.plan.Roster), Digest: req.digest()}
	adj := agenda.Adjustment{Seq: entry.Seq, Kind: entry.Kind, At: at, By: entry.By, Order: req.Order}
	st.pinned = st.pinned || pinNow
	after, valid := st.compute(loc, at, adj)
	if !valid {
		return refuse(string(agenda.ErrInvalidPlan), 0), false, nil // fail closed: the core refused the input
	}
	for _, r := range after.res.Rejected {
		if r.Seq == entry.Seq {
			return refuse(string(r.Err), 0), false, nil
		}
	}
	if at.Before(s.room.Now().Add(-Grace)) { // finding m4: never stamp older than now - Grace
		return refuse(ReasonRetry, time.Second), false, nil
	}
	st.log.Seq = entry.Seq
	st.log.Entries = append(slices.Clone(st.log.Entries), entry)
	writes := []record.Record{record.NewRecordWithData(LogKey(loc, st.epoch), &st.log)}
	if pinNow {
		st.gate.AgendaPlan = room4meetingus.PinPlan(st.plan, at)
		writes = append(writes, st.gateRec)
	}
	if err := tx.SetMulti(ctx, writes); err != nil {
		return AdjustResult{}, false, err
	}
	return AdjustResult{Outcome: OutcomeApplied, View: after.view(m.ContactID)}, true, nil
}

// stale reports why an adjustment was made on an outdated view of what it
// touches ("": it is not) (m1, R2-m3): the current slot attempt, the paused
// flag, the master seat, the open early-end request, or the structured part
// running (propose) and the version (reorder only).
func stale(req AdjustRequest, base agenda.Result, viewer string) string {
	pending := func() (agenda.EarlyEndRecord, bool) {
		for _, e := range base.EarlyEnds {
			if e.Outcome == agenda.EarlyEndPending {
				return e, true
			}
		}
		return agenda.EarlyEndRecord{}, false
	}
	is := func(stale bool, why string) string {
		if stale {
			return why
		}
		return ""
	}
	switch req.Kind {
	case KindExtend60, KindDone, KindSkip:
		if base.CurrentIndex < 0 {
			return StaleSpeakerChanged
		}
		cur := base.Slots[base.CurrentIndex]
		return is(cur.ID != req.BasedOnSlot.ID || cur.Attempt != req.BasedOnSlot.Attempt, StaleSpeakerChanged)
	case KindPause:
		return is(base.Paused, StalePausedChanged)
	case KindResume:
		return is(!base.Paused, StalePausedChanged)
	case KindMasterSet:
		return is(base.Master != "", StaleMasterChanged)
	case KindMasterRelease:
		return is(base.Master != viewer, StaleMasterChanged)
	case KindEarlyEndVote:
		e, open := pending()
		return is(open && !e.RequestedAt.Equal(req.RequestedAt), StaleProposalChanged)
	case KindEarlyEndPropose:
		if _, open := pending(); open {
			return StaleProposalChanged
		}
		return is(base.Phase != agenda.PhaseStructured && base.Phase != agenda.PhaseWaiting, StaleTimelineChanged)
	}
	return is(req.BasedOnVersion != base.Version, StaleTimelineChanged) // reorder
}
