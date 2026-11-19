package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// Lifecycle is the room's lifecycle as the UI shows it (room_state).
type Lifecycle string

const (
	LifecycleNotOpen   Lifecycle = "not_open"  // before OpensAt (T-5)
	LifecycleOpen      Lifecycle = "open"      // entries are admitted (during the extension: reconnects only)
	LifecycleClosing   Lifecycle = "closing"   // closed for entry; ejection and provider deletion pending confirmation
	LifecycleClosed    Lifecycle = "closed"    // closed for good: never entered again
	LifecycleCancelled Lifecycle = "cancelled" // the occurrence was cancelled
	LifecycleMoved     Lifecycle = "moved"     // the occurrence moved: the room opens again at OpensAt
)

const (
	retiredRoomClosed = "room_closed" // the epoch closed: its provider room is confirmed gone
	// cleanupBackoffMax caps the wait between two provider cleanup attempts.
	cleanupBackoffMax = 5 * time.Minute
)

// mayHaveProviderRoom: a provider room may exist under the epoch's name (a
// creation claim was ever taken). An epoch without one makes no provider call.
func (g *GateRecord) mayHaveProviderRoom() bool {
	return g.Provider.Attempts > 0 || g.Provider.State != ProviderNone
}

func (g *GateRecord) event(typ, reason, userID string, at time.Time) {
	g.Events = append(g.Events, LifecycleEvent{Type: typ, Reason: reason, UserID: userID, At: at})
}

// beginClose moves an open gate to closing; it reports false (and changes
// nothing) for a gate that is not open, so concurrent closers agree.
func (g *GateRecord) beginClose(r CloseReason, now time.Time) bool {
	if g.State != GateOpen {
		return false
	}
	at := now
	g.State, g.CloseReason, g.ClosingAt, g.EmptySince = GateClosing, r, &at, nil
	g.Cleanup = &CleanupRecord{NextAt: now}
	g.event(EventClosing, string(r), "", now)
	return true
}

// finishClose closes a closing gate for good once its provider room is
// confirmed gone (or never existed): every outstanding credential is retired
// (nothing can be admitted to a room that does not exist) and every pending
// ejection is confirmed.
//
// Each retired credential becomes a credentialLog write in the same
// transaction, so at most maxCloseRetires are retired per call (Firestore
// allows 500 writes per transaction; review minor 4): with more, the epoch
// stays closing and the next sweep (due a second later) retires the rest.
func (g *GateRecord) finishClose(now time.Time) bool {
	if g.State != GateClosing {
		return false
	}
	at := now
	n := 0
	for i := range g.Credentials {
		if g.Credentials[i].RetiredAt != nil {
			continue
		}
		if n == maxCloseRetires {
			return true // more next time; the close is not finished
		}
		g.Credentials[i].RetiredAt, g.Credentials[i].RetiredBy = &at, retiredRoomClosed
		n++
	}
	g.State, g.ClosedAt = GateClosed, &at
	for i := range g.Ejections {
		if g.Ejections[i].ConfirmedAt == nil {
			g.Ejections[i].ConfirmedAt = &at
		}
	}
	g.event(EventClosed, string(g.CloseReason), "", now)
	return true
}

// closedRefusal is the refusal of an entry into an epoch that is not open.
func (g *GateRecord) closedRefusal() c.Reason {
	switch g.CloseReason {
	case CloseCancelled:
		return c.ReasonCancelled
	case CloseMoved:
		return c.ReasonMoved
	case CloseProviderFailed:
		return c.ReasonProviderUnavailable
	}
	return c.ReasonEnded
}

// rollsOver is the close reason that sends an entry to a new epoch: the
// occurrence revision changed or the epoch was closed for a move (moved), or
// its provider room failed (provider_failed: a different room under its
// name, README decision 11). "" for none: a room that ended, emptied or was
// cancelled is never entered again.
//
// A new occurrence revision never rolls over a live epoch (open, before its
// ClosesAt): the move waits until the epoch closes (review M4); at or after
// the deadline the epoch closes ended and the next one opens.
func (g *GateRecord) rollsOver(sched c.Schedule, now time.Time) CloseReason {
	closed := g.State != GateOpen
	switch {
	case g.OccurrenceRevision != sched.OccurrenceRevision && !closed && !now.Before(g.ClosesAt):
		return CloseEnded
	case g.OccurrenceRevision != sched.OccurrenceRevision && closed, closed && g.CloseReason == CloseMoved:
		return CloseMoved
	case g.Provider.State == ProviderFailed, closed && g.CloseReason == CloseProviderFailed:
		return CloseProviderFailed
	}
	return ""
}

// liveAt: the epoch is open and before its deadline at now (a live call).
func (g *GateRecord) liveAt(now time.Time) bool {
	return g.State == GateOpen && now.Before(g.ClosesAt)
}

// entering reports an entry still under way at `at`: an open admission, or an
// unretired credential whose token could still admit a join a readback does
// not show yet (expiry plus the token skew plus F after at).
func (g *GateRecord) entering(at time.Time, freshness time.Duration) bool {
	for _, oa := range g.OpenAdmissions {
		if at.Before(oa.Deadline) {
			return true
		}
	}
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil && cr.expiry().Add(p.TokenSkew+freshness).After(at) {
			return true
		}
	}
	return false
}

// enteringUntil is when entering stops being true (zero: it is not).
func (g *GateRecord) enteringUntil(at time.Time, freshness time.Duration) time.Time {
	var until time.Time
	later := func(t time.Time) {
		if t.After(at) && t.After(until) {
			until = t
		}
	}
	for _, oa := range g.OpenAdmissions {
		later(oa.Deadline)
	}
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil {
			later(cr.expiry().Add(p.TokenSkew + freshness))
		}
	}
	return until
}

// dueAt is when the epoch next needs a sweep; zero for a closed epoch.
func (g *GateRecord) dueAt(now time.Time, cf *config) time.Time {
	switch g.State {
	case GateClosed:
		return time.Time{}
	case GateClosing:
		at := now
		if g.Cleanup != nil {
			at = g.Cleanup.NextAt
		}
		if (g.Provider.State == ProviderCreating || g.Provider.State == ProviderUnknown) && g.Provider.ClaimUntil.After(at) {
			// an entrant may still be creating the room, or a create with an
			// unknown outcome may still apply: delete after the claim (minor 6)
			at = g.Provider.ClaimUntil
		}
		return at
	}
	due := now.Add(cf.sweep)
	sooner := func(t time.Time) {
		if t.Before(due) {
			due = t
		}
	}
	sooner(g.ClosesAt)
	if now.Before(g.EndsAt) {
		sooner(g.EndsAt)
	} else { // the extension: watch for emptiness
		switch {
		case g.EmptySince != nil:
			sooner(g.EmptySince.Add(cf.confirm))
		default:
			sooner(now.Add(max(cf.readback, cf.confirm/2)))
		}
		if until := g.enteringUntil(now, cf.freshness); !until.IsZero() {
			sooner(until)
		}
	}
	for _, ej := range g.Ejections {
		if ej.ConfirmedAt == nil {
			sooner(ej.NextAt)
		}
	}
	// credential retirement and lost-leave healing need readbacks
	// ConfirmInterval apart once a credential is past its expiry plus F
	for _, cr := range g.Credentials {
		if cr.RetiredAt == nil {
			if at := cr.expiry().Add(cf.freshness); at.After(now) {
				sooner(at)
			} else {
				sooner(now.Add(cf.confirm))
			}
		}
	}
	if len(g.LiveSuperseded) > 0 {
		sooner(now.Add(cf.confirm))
	}
	if due.Before(now) {
		return now
	}
	return due
}

// queueDue is when a swept epoch is due again: its dueAt, except that work
// already past due right after a sweep (waiting on a throttled or failed
// readback, a confirmation interval) is due a second (closing) or
// ReadbackInterval (open) later, never "now" again: the queue's head always
// advances (review M2).
func (s *Service) queueDue(g *GateRecord, now time.Time) time.Time {
	due := g.dueAt(now, &s.cf)
	switch {
	case due.IsZero(), due.After(now):
		return due
	case g.State == GateOpen:
		return now.Add(s.cf.readback)
	}
	return now.Add(time.Second)
}

// cleanupBackoff is the wait after the n-th failed cleanup attempt: 5 s doubling, capped.
func cleanupBackoff(n int) time.Duration {
	d := 5 * time.Second
	for i := 1; i < n && d < cleanupBackoffMax; i++ {
		d *= 2
	}
	return min(d, cleanupBackoffMax)
}

// dueKey orders sweep records by due time, then id (fixed-width UTC time).
// dueKey is a queue row's due key: the product, then the due time, then the
// row id. Each product's rows are one contiguous range of the single-field
// `due` index, so Tick reads only the products it is bound to (review N1:
// a service without a binding never sees, re-dates or parks another
// product's rows; no composite index). Product ids are [a-z0-9] and sort
// before '|'.
func dueKey(product string, at time.Time, id string) string {
	return product + "|" + at.UTC().Format("20060102T150405.000000000Z") + "~" + id
}

// dueRange is the range of a product's due keys: from its first key, up to
// (excluding) the keys due after `until` (zero: every key of the product).
func dueRange(product string, until time.Time) []dal.Condition {
	upper := product + "}"
	if !until.IsZero() {
		upper = dueKey(product, until, "~")
	}
	return []dal.Condition{dal.WhereField("due", dal.GreaterThen, product+"|"), dal.WhereField("due", dal.LessThen, upper)}
}

// boundProducts lists, sorted, the products this service has a binding for.
func (s *Service) boundProducts() []string {
	out := make([]string, 0, len(s.cf.products))
	for pr := range s.cf.products {
		out = append(out, string(pr))
	}
	slices.Sort(out)
	return out
}

// sweepRecord is the work-queue record of an epoch due at `at`.
func sweepRecord(loc Location, epoch int, at time.Time) record.Record {
	return record.NewRecordWithData(SweepKey(loc, epoch), &SweepRecord{Product: string(loc.Product), SpaceID: string(loc.SpaceID),
		MeetingID: loc.MeetingID, Epoch: epoch, DueAt: at, Due: dueKey(string(loc.Product), at, sweepID(loc, epoch))})
}

// SweepOutcome is what one sweep of an epoch did.
type SweepOutcome struct {
	// TurnsExpired counts committed product expiry plans. CleanupPending means
	// some product cleanup remains unresolved, with no durable retry target implied.
	TurnsExpired   int
	CleanupPending bool
	Epoch          int
	State          GateState
	CloseReason    CloseReason
	Transitions    int // lifecycle transitions made (open -> closing, closing -> closed)
	Ejected        int // revoked participants confirmed gone
	Retired        int // credentials retired by the sweep's readback
	Failed         bool
	// AccountMismatch: the epoch's room belongs to another provider account
	// or mode; no provider step ran (review minor 7, review 2 minor 4).
	AccountMismatch bool
	// NextDue is when the epoch needs its next sweep; zero: never (closed, or no room).
	NextDue time.Time
}

// providerWork is what a sweep's provider step found, applied by advance.
type providerWork struct {
	snap    *presenceSnapshot // a readback of an open epoch's room
	attempt bool              // closing: a cleanup attempt was made
	gone    bool              // closing: the provider room is confirmed gone, or never existed
	failure string            // closing: the kind of the failed step
	ejected int               // closing: sessions ejected
	failed  bool              // open: the readback failed
	noRoom  bool              // open: the epoch never had a provider room (nobody can be in it)
	// bannedAt is when the bans of banned completed; a readback taken after
	// it confirms them.
	bannedAt  time.Time
	banned    []string          // open: user ids whose alias ban was confirmed by the provider
	idle      []string          // open: user ids whose ban found no call in progress (nothing recorded)
	banFailed map[string]string // open: user id -> the kind of the failed ban
	// probed: the open provider step ran (bans and a readback attempt); the
	// first transaction of a sweep has no provider step and decides nothing
	// that waits on one.
	probed bool
	// throttled: the readback was not repeated (another one is younger than
	// ReadbackInterval); the next one is possible after this wait.
	throttled time.Duration
}

// SweepRoom sweeps the room's current epoch now: lifecycle transitions,
// revocation ejections, credential retirement by readback and, for a closing
// epoch, the provider cleanup. A room nobody entered is nothing to sweep
// (zero provider calls). Idempotent; safe under concurrent sweeps and entries.
func (s *Service) SweepRoom(ctx context.Context, loc Location) (SweepOutcome, error) {
	if !loc.valid() {
		return SweepOutcome{}, ErrInvalidRequest
	}
	if _, ok := s.cf.products[loc.Product]; !ok {
		return SweepOutcome{}, ErrInvalidRequest
	}
	var epoch int
	if err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		room := &RoomRecord{}
		rec := record.NewRecordWithData(RoomKey(loc), room)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if rec.Exists() {
			epoch = room.CurrentEpoch
		}
		return nil
	}); err != nil {
		return SweepOutcome{}, err
	}
	if epoch < 1 {
		return SweepOutcome{}, nil
	}
	return s.sweepEpoch(ctx, loc, epoch)
}

// sweepEpoch: advance (transitions that need no provider) -> for an open
// epoch the provider step (bans, readback) and advance again -> for a closing
// epoch whose cleanup is due the provider cleanup and advance again.
func (s *Service) sweepEpoch(ctx context.Context, loc Location, epoch int) (SweepOutcome, error) {
	b, ok := s.cf.products[loc.Product]
	if !ok {
		return SweepOutcome{}, ErrInvalidRequest
	}
	out := SweepOutcome{Epoch: epoch}
	g, err := s.advance(ctx, b, loc, epoch, providerWork{}, &out)
	if err != nil || g == nil {
		return out, err
	}
	if g.State == GateOpen {
		if g, err = s.advance(ctx, b, loc, epoch, s.maintainOpen(ctx, loc, epoch, g, &out), &out); err != nil || g == nil {
			return out, err
		}
	}
	if g.State == GateClosing && !g.dueAt(s.now(), &s.cf).After(s.now()) {
		work := s.cleanup(ctx, g)
		out.Failed = out.Failed || work.failure != ""
		out.AccountMismatch = out.AccountMismatch || work.failure == failureAccountMismatch
		if g, err = s.advance(ctx, b, loc, epoch, work, &out); err != nil || g == nil {
			return out, err
		}
	}
	out.State, out.CloseReason = g.State, g.CloseReason
	return out, nil
}

// advance is the lifecycle transaction of an epoch: it reads the work-queue
// record, the gate and (for an open gate) the product schedule and the
// room's revocations, applies the transitions due and what the provider step
// found, and writes the gate (if it changed) and the work-queue record (its
// next due time, or deletion once all obligations are consumed). An optional
// product expiry plan reads before every write. Closed/missing gates retain a
// matching current room turn obligation; a missing gate still returns nil.
func (s *Service) advance(ctx context.Context, b ProductBinding, loc Location, epoch int, work providerWork, out *SweepOutcome) (*GateRecord, error) {
	var res *GateRecord
	transitions, ejected := 0, 0
	var nextDue time.Time
	var expired, pending bool
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		res, transitions, ejected = nil, 0, 0
		nextDue, expired, pending = time.Time{}, false, false
		idx := &SweepRecord{}
		gate := &GateRecord{}
		idxRec, gateRec := record.NewRecordWithData(SweepKey(loc, epoch), idx), record.NewRecordWithData(EpochKey(loc, epoch), gate)
		if err := tx.GetMulti(ctx, []record.Record{idxRec, gateRec}); err != nil {
			return err
		}
		now := s.now()
		turnDue, plan, didExpire, err := s.prepareDueTurn(ctx, tx, b, loc, epoch, now)
		if err != nil {
			return err
		}
		expired, pending = didExpire, didExpire && plan.CleanupPending
		in := lifecycleInput{work: work}
		if gateRec.Exists() && gate.State == GateOpen {
			in.sched = s.lifecycleSchedule(ctx, tx, b, loc)
			var err error
			if in.revoked, err = readRevocations(ctx, tx, loc, gate); err != nil {
				return err
			}
		}
		before := gate.State
		changed := false
		if gateRec.Exists() {
			changed = s.applyLifecycle(gate, in, now, &ejected)
		}
		if gate.State != before {
			transitions++
		}
		var writes []record.Record
		if changed {
			w := &gateWrite{gate: gate, rec: gateRec}
			writes = append(writes, w.records(loc, now)...)
		}
		due := turnDue
		if gateRec.Exists() {
			g := *gate
			res = &g
			due = earlierDue(s.queueDue(gate, now), turnDue)
		}
		// A future trigger has not yet been consumed. Preserve it, but never
		// retain an already-consumed past due key and spin Tick forever.
		if b.TurnExpiry != nil && idxRec.Exists() && idx.DueAt.After(now) {
			due = earlierDue(due, idx.DueAt)
		}
		nextDue = due
		// All product, schedule and revocation reads are complete before Apply.
		if expired {
			if err := plan.Write.Apply(ctx); err != nil {
				return err
			}
		}
		switch {
		case due.IsZero() && idxRec.Exists():
			if err := tx.SetMulti(ctx, writes); err != nil {
				return err
			}
			return tx.Delete(ctx, idxRec.Key())
		case due.IsZero():
		case !idxRec.Exists() || !idx.DueAt.Equal(due) || idx.Attempts != 0:
			writes = append(writes, sweepRecord(loc, epoch, due))
		}
		return tx.SetMulti(ctx, writes)
	})
	if err != nil {
		return nil, err
	}
	out.Transitions += transitions
	out.Ejected += ejected
	out.NextDue = nextDue
	if expired {
		out.TurnsExpired++
		out.CleanupPending = out.CleanupPending || pending
		s.notifyStageInvalidation(ctx, c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	}
	return res, nil
}

// lifecycleInput is everything advance decides an open gate's transitions from.
type lifecycleInput struct {
	work    providerWork
	sched   *c.Schedule        // the product's schedule now; nil: unavailable or invalid (no schedule transition)
	revoked []RevocationRecord // revocations of the gate's participants without an ejection yet
}

// lifecycleSchedule reads the product's schedule through the read-only view
// of tx. A failed read or an invalid schedule changes nothing (the next sweep
// reads again): a schedule outage never closes a room.
func (s *Service) lifecycleSchedule(ctx context.Context, tx dal.ReadTransaction, b ProductBinding, loc Location) *c.Schedule {
	sched, err := b.Schedule.Schedule(ctx, readOnly{tx: tx}, c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	if err != nil || !validSchedule(sched, loc, b.Room) {
		logus.Warningf(ctx, "meetingus room: sweep schedule unavailable: session=%s", loc.MeetingID)
		return nil
	}
	return &sched
}

// scheduleClose is the close a schedule change requires of an open gate:
// cancelled; "" for none. A move never closes an open epoch (review M4): it
// is recorded as PendingRevision (see pendMove) and applies after the close.
func (g *GateRecord) scheduleClose(sched c.Schedule) CloseReason {
	if sched.Cancelled {
		return CloseCancelled
	}
	return ""
}

// pendMove records a move of the open epoch's occurrence; it reports a change.
func (g *GateRecord) pendMove(sched c.Schedule) bool {
	rev := sched.OccurrenceRevision
	if rev == g.OccurrenceRevision {
		rev = "" // moved back: nothing pending
	}
	if g.PendingRevision == rev {
		return false
	}
	g.PendingRevision = rev
	return true
}

// applyLifecycle applies the transitions due at now to gate and reports
// whether it changed.
func (s *Service) applyLifecycle(g *GateRecord, in lifecycleInput, now time.Time, ejected *int) bool {
	changed := false
	if g.State == GateOpen {
		changed = s.applyEjections(g, in, now, ejected)
		if in.sched != nil && !in.sched.Cancelled {
			changed = g.pendMove(*in.sched) || changed
		}
		switch {
		case in.sched != nil && g.scheduleClose(*in.sched) != "":
			changed = g.beginClose(g.scheduleClose(*in.sched), now) || changed
		case g.Provider.State == ProviderFailed:
			changed = g.beginClose(CloseProviderFailed, now) || changed
		case !now.Before(g.ClosesAt):
			changed = g.beginClose(CloseEnded, now) || changed
		case in.work.snap != nil && !now.Before(g.EndsAt):
			changed = s.applyEmptiness(g, *in.work.snap) || changed
		}
	}
	if g.State == GateClosing && in.work.attempt {
		if g.Cleanup == nil {
			g.Cleanup = &CleanupRecord{}
		}
		cl := g.Cleanup
		cl.Ejected += in.work.ejected
		if in.work.gone {
			if cl.GoneAt == nil {
				at := now
				cl.GoneAt = &at
			}
			g.finishClose(now)
		} else {
			cl.Attempts++
			cl.NextAt, cl.LastFailure = now.Add(cleanupBackoff(cl.Attempts)), in.work.failure
		}
		changed = true
	}
	return changed
}

// applyEmptiness applies a readback taken during the extension: two
// readbacks at least ConfirmInterval apart that show nobody, while no entry
// is under way, close the epoch (emptied); any readback showing someone
// resets the run.
func (s *Service) applyEmptiness(g *GateRecord, sn presenceSnapshot) bool {
	if sn.At.Before(g.EndsAt) {
		return false
	}
	if len(sn.Present) > 0 || sn.Truncated || g.entering(sn.At, s.cf.freshness) {
		if g.EmptySince == nil {
			return false
		}
		g.EmptySince = nil
		return true
	}
	if g.EmptySince == nil {
		at := sn.At
		g.EmptySince = &at
		return true
	}
	if sn.At.Sub(*g.EmptySince) < s.cf.confirm {
		return false
	}
	return g.beginClose(CloseEmptied, sn.At)
}

// maintainOpen is the provider step of an open epoch: bans of revoked
// participants that are due, then a readback of the room when one is useful
// (a ban to confirm, the extension's emptiness, a credential to retire or a
// lost leave to heal), applied to the connection facts as RetireCredentials
// does. A room that was never created needs no provider call: nobody is in it.
func (s *Service) maintainOpen(ctx context.Context, loc Location, epoch int, g *GateRecord, out *SweepOutcome) providerWork {
	now := s.now()
	bans, confirming := g.ejectionsDue(now)
	if now.Before(g.EndsAt) && !g.retirable(now, s.cf.freshness) && len(bans) == 0 && !confirming {
		return providerWork{}
	}
	if !g.mayHaveProviderRoom() {
		return providerWork{snap: &presenceSnapshot{At: now}, noRoom: true}
	}
	if !s.sameAccount(ctx, g) {
		out.Failed, out.AccountMismatch = true, true
		return providerWork{probed: true, failed: true}
	}
	work := s.ban(ctx, g.RoomName, bans)
	work.probed = true
	if work.banFailed != nil {
		out.Failed = true
	}
	sn, err := s.snapshot(ctx, loc, epoch, g.RoomName)
	switch {
	case errors.Is(err, errReadbackThrottled):
		work.throttled = max(s.readbacks.wait(roomReadbackKey(loc, epoch), s.now(), s.cf.readback), time.Second)
		return work
	case errors.Is(err, p.ErrNotFound): // the provider has no such room: nobody is in it
		sn = presenceSnapshot{At: s.now()}
	case err != nil:
		logus.Warningf(ctx, "meetingus room: sweep readback failed: session=%s epoch=%d", loc.MeetingID, epoch)
		out.Failed, work.failed = true, true
		return work
	}
	n, err := s.applyReadback(ctx, loc, epoch, sn, "")
	if err != nil {
		out.Failed, work.failed = true, true
		return work
	}
	out.Retired += n
	work.snap = &sn
	return work
}

// cleanup is the provider step of a closing epoch: eject whoever a readback
// shows (best effort), delete the room, and read it back. Only a readback
// that finds no room confirms it gone. An epoch whose room was never claimed
// makes no provider call.
func (s *Service) cleanup(ctx context.Context, g *GateRecord) providerWork {
	if !g.mayHaveProviderRoom() {
		return providerWork{attempt: true, gone: true}
	}
	if !s.sameAccount(ctx, g) {
		return providerWork{attempt: true, failure: failureAccountMismatch}
	}
	if g.Cleanup != nil && g.Cleanup.GoneAt != nil {
		// a readback already found no room (a close finishing in batches,
		// review 2 minor 5): no provider call again
		return providerWork{attempt: true, gone: true}
	}
	t := s.cf.transport
	work := providerWork{attempt: true}
	// The eject is best effort: deleting the room ends every connection
	// (Daily, 2026-11-13: "no-room" within 1.3-1.7 s), and only the readback
	// that finds no room finishes the close. Presence lists departed
	// sessions for ~30 s, so a KindNotLive answer is expected (review minor 3).
	if present, err := t.Presence(ctx, g.RoomName); err == nil && len(present) > 0 {
		ids := make([]string, 0, len(present))
		for _, pp := range present {
			ids = append(ids, pp.SessionID)
		}
		// a full show room with churn lists more than one eject call takes
		for batch := range slices.Chunk(ids, p.MaxEjectIDs) {
			switch err := t.Eject(ctx, g.RoomName, batch...); {
			case err == nil:
				work.ejected += len(batch)
			case !errors.Is(err, p.ErrNotLive):
				logus.Warningf(ctx, "meetingus room: eject before delete failed (the delete ends the connections): kind=%s", p.KindOf(err))
			}
		}
	}
	if err := t.CloseRoom(ctx, g.RoomName); err != nil {
		work.failure = string(p.KindOf(err))
		return work
	}
	switch _, err := t.GetRoom(ctx, g.RoomName); {
	case errors.Is(err, p.ErrNotFound):
		work.gone = true
	case err == nil:
		work.failure = "still_present"
	default:
		work.failure = string(p.KindOf(err))
	}
	return work
}

// sameAccount: the epoch's room was created under this service's provider
// account and mode. Otherwise a 404 from this account would "confirm gone" a
// room that still exists in the other one, so no provider step runs: the
// epoch stays as it is, logged at ERROR, until the configuration is fixed
// (review minor 7).
func (s *Service) sameAccount(ctx context.Context, g *GateRecord) bool {
	if g.Account == s.cf.account && g.Mode == string(s.cf.mode) {
		return true
	}
	logus.Errorf(ctx, "meetingus room: epoch room belongs to another provider account or mode; no provider step: session=%s epoch=%d", g.MeetingID, g.Epoch)
	return false
}

const (
	failureAccountMismatch = "account_mismatch"
	lastErrorInvalid       = "invalid" // SweepRecord.LastError of a row no service can sweep
)

// TickResult is what one Tick did.
type TickResult struct {
	TurnsExpired int
	// CleanupPending counts committed safety cleanups with unresolved product
	// cleanup; the queue does not durably correlate those pending targets.
	CleanupPending int
	Swept          int
	Transitions    int
	Closed         int
	Ejected        int
	Retired        int
	Failures       int
	// Deferred counts rows whose sweep failed and were re-dated with backoff.
	Deferred int
	// Parked counts rows dead-lettered by this Tick (invalid, or past
	// MaxSweepAttempts); ParkedSweeps counts all of them.
	Parked int
	// Restored counts parked rows this Tick put back in the queue after
	// ParkedRetryAfter (they are swept like any other row).
	Restored int
	// AccountMismatch counts epochs swept whose room belongs to another
	// provider account or mode (no provider step; a configuration error).
	AccountMismatch int
	// NextDueAt is the earliest due time of the epochs still queued (zero:
	// none); the host schedules its next Tick for it.
	NextDueAt time.Time
	// More: rows are already due (a full batch, or the time budget ran
	// out); call Tick again at once.
	More bool
}

// Tick is the host's lifecycle entry point: it sweeps the epochs whose
// lifecycle work is due by the room clock, in order of due time, up to
// TickBatch sweeps (failed sweeps count apart, up to another TickBatch, so
// failing rows cannot take a real room's place) and TickBudget, and reports when the next one is due. No
// timers, no goroutines: the host calls it (a cron or delayed task) at
// NextDueAt, at once while More, and at least every SweepInterval.
//
// Tick reads only the rows of the products this service is bound to (their
// due-key ranges): a service without a product's binding (an old revision
// during a rolling deploy, a flag, a second host) never touches that
// product's rows (review N1). A row that cannot be swept never blocks the
// queue: an invalid row is parked at once; a failed sweep re-dates the row
// with backoff and, after MaxSweepAttempts, parks it (ERROR log,
// ParkedSweeps). A row parked after its attempts is restored for one more
// sweep every ParkedRetryAfter (up to parkedRestoreBatch per Tick), and
// RequeueParked restores them all at once. Every row a
// Tick swept is due again no earlier than a second later, so NextDueAt
// is never in the past when More is false. Idempotent and safe to run
// concurrently with other Ticks and with entries.
func (s *Service) Tick(ctx context.Context) (TickResult, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return TickResult{}, err
	}
	var res TickResult
	start := s.now()
	products := s.boundProducts()
	if res.Restored, err = s.restoreParked(ctx, db, products, parkedRestoreBatch, false); err != nil {
		return res, err
	}
	rowsSeen := 0
	full := func() bool { return res.Swept-res.Deferred >= TickBatch || rowsSeen >= 2*TickBatch }
	after, budget := map[string]string{}, false // per product: the due key of the last row seen
	for round := 0; round < tickRounds && !full() && !budget; round++ {
		var rows []sweepRow
		more := false
		for _, pr := range products {
			where := dueRange(pr, s.now())
			if a := after[pr]; a != "" {
				where[0] = dal.WhereField("due", dal.GreaterThen, a)
			}
			got, err := querySweeps(ctx, db, where, TickBatch)
			if err != nil {
				return res, err
			}
			rows, more = append(rows, got...), more || len(got) == TickBatch
		}
		slices.SortStableFunc(rows, func(a, b sweepRow) int { return strings.Compare(dueTime(a.Due), dueTime(b.Due)) })
		for _, r := range rows {
			if full() {
				break
			}
			if s.now().Sub(start) >= TickBudget {
				budget = true
				break
			}
			after[r.Product], rowsSeen = r.Due, rowsSeen+1
			s.tickRow(ctx, r, &res)
		}
		if !more {
			break
		}
	}
	for _, pr := range products {
		next, err := querySweeps(ctx, db, dueRange(pr, time.Time{}), 1)
		if err != nil {
			return res, err
		}
		if len(next) == 1 && (res.NextDueAt.IsZero() || next[0].DueAt.Before(res.NextDueAt)) {
			res.NextDueAt = next[0].DueAt
		}
	}
	res.More = !res.NextDueAt.IsZero() && !res.NextDueAt.After(s.now())
	return res, nil
}

// dueTime is the time-and-id part of a due key (rows of all products sort by it).
func dueTime(due string) string {
	_, t, _ := strings.Cut(due, "|")
	return t
}

// tickRow sweeps one queue row, or parks or re-dates it.
func (s *Service) tickRow(ctx context.Context, r sweepRow, res *TickResult) {
	loc := Location{Product: coretypes.ExtID(r.Product), SpaceID: coretypes.SpaceID(r.SpaceID), MeetingID: r.MeetingID}
	_, bound := s.cf.products[loc.Product]
	switch {
	case !loc.valid() || r.Epoch < 1 || !bound: // !bound: its product field disagrees with its due key
		res.Failures++
		res.Parked += s.park(ctx, r, lastErrorInvalid)
		return
	}
	out, err := s.sweepEpoch(ctx, loc, r.Epoch)
	res.Swept++
	res.TurnsExpired += out.TurnsExpired
	if out.CleanupPending {
		res.CleanupPending++
	}
	res.Transitions, res.Ejected, res.Retired = res.Transitions+out.Transitions, res.Ejected+out.Ejected, res.Retired+out.Retired
	if out.State == GateClosed && out.Transitions > 0 {
		res.Closed++
	}
	if out.AccountMismatch {
		res.AccountMismatch++
	}
	switch {
	case err != nil:
		res.Failures++
		logus.Errorf(ctx, "meetingus room: sweep failed: session=%s epoch=%d: %v", loc.MeetingID, r.Epoch, err)
		parked, deferred := s.deferSweep(ctx, r)
		res.Parked, res.Deferred = res.Parked+parked, res.Deferred+deferred
	case out.Failed:
		res.Failures++
	}
}

// deferSweep re-dates a row whose sweep failed (backoff by its attempts), or
// parks it after MaxSweepAttempts. A row someone else re-dated meanwhile is
// left alone. It reports (parked, deferred) as 0/1.
func (s *Service) deferSweep(ctx context.Context, r sweepRow) (parked, deferred int) {
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		parked, deferred = 0, 0
		row := &SweepRecord{}
		rec := record.NewRecordWithData(record.NewKeyWithParentAndID(extKey(), sweepsCollection, r.id), row)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if !rec.Exists() || row.Due != r.Due {
			return nil
		}
		now := s.now()
		row.Attempts++
		row.LastError = "sweep_failed"
		if row.Attempts >= MaxSweepAttempts {
			parked = 1
			return parkInTx(ctx, tx, rec.Key(), r.id, *row, now)
		}
		row.DueAt = now.Add(cleanupBackoff(row.Attempts))
		row.Due = dueKey(row.Product, row.DueAt, r.id)
		deferred = 1
		return tx.Set(ctx, rec)
	})
	if err != nil {
		logus.Errorf(ctx, "meetingus room: failed sweep not re-dated: session=%s epoch=%d", r.MeetingID, r.Epoch)
		return 0, 0
	}
	if parked == 1 {
		logus.Errorf(ctx, "meetingus room: sweep row parked after %d failed sweeps: session=%s epoch=%d", MaxSweepAttempts, r.MeetingID, r.Epoch)
	}
	return parked, deferred
}

// park dead-letters a row Tick cannot sweep at all (invalid: no service can).
func (s *Service) park(ctx context.Context, r sweepRow, why string) int {
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		row := &SweepRecord{}
		rec := record.NewRecordWithData(record.NewKeyWithParentAndID(extKey(), sweepsCollection, r.id), row)
		if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		if !rec.Exists() {
			return nil
		}
		row.LastError = why
		return parkInTx(ctx, tx, rec.Key(), r.id, *row, s.now())
	})
	if err != nil {
		logus.Errorf(ctx, "meetingus room: sweep row not parked (%s): %v", why, err)
		return 0
	}
	logus.Errorf(ctx, "meetingus room: sweep row parked (%s): product=%s session=%s epoch=%d", why, r.Product, r.MeetingID, r.Epoch)
	return 1
}

// parkInTx moves a row to the parked collection. Its Due there is when Tick
// restores it (ParkedRetryAfter later); an invalid row, which no service can
// sweep, is never restored automatically (a Due past every time key).
func parkInTx(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, id string, row SweepRecord, now time.Time) error {
	at := now
	row.ParkedAt = &at
	row.DueAt = now.Add(ParkedRetryAfter)
	row.Due = dueKey(row.Product, row.DueAt, id)
	if row.LastError == lastErrorInvalid {
		row.Due = row.Product + "|~" + id // after every time key of the product
	}
	if err := tx.Delete(ctx, key); err != nil {
		return err
	}
	return tx.Set(ctx, record.NewRecordWithData(ParkedSweepKey(id), &row))
}

// RequeueParked puts every parked row (up to 1000) back in the queue, due
// at once with its attempts reset: the host's (operator's) action once the
// cause of ParkedSweeps > 0 is fixed. Tick also restores them on its own,
// one sweep per row every ParkedRetryAfter. A row that still fails is
// parked again; a row already re-queued by a trigger keeps its own. It
// returns how many it put back.
func (s *Service) RequeueParked(ctx context.Context) (int, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return 0, err
	}
	return s.restoreParked(ctx, db, s.boundProducts(), 1000, true)
}

// restoreParked moves up to limit parked rows back to the queue, due now:
// all of them (reset: attempts 0), or only those whose rest is over
// (Due passed; attempts MaxSweepAttempts-1, so one failure parks them again).
func (s *Service) restoreParked(ctx context.Context, rs dal.ReadSession, products []string, limit int, reset bool) (int, error) {
	until := s.now()
	if reset {
		until = time.Time{}
	}
	n := 0
	for _, pr := range products {
		rows, err := queryRows(ctx, rs, parkedSweepsCollection, dueRange(pr, until), limit)
		if err != nil {
			return n, err
		}
		for _, r := range rows {
			if r.LastError != lastErrorInvalid { // never requeued: it would be parked again at once
				n += s.restoreRow(ctx, r, reset)
			}
		}
	}
	return n, nil
}

// restoreRow moves one parked row back to the queue (1), unless it is gone
// or changed meanwhile (0).
func (s *Service) restoreRow(ctx context.Context, r sweepRow, reset bool) int {
	n := 0
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		n = 0
		parked, live := &SweepRecord{}, &SweepRecord{}
		parkedRec := record.NewRecordWithData(ParkedSweepKey(r.id), parked)
		liveRec := record.NewRecordWithData(record.NewKeyWithParentAndID(extKey(), sweepsCollection, r.id), live)
		if err := tx.GetMulti(ctx, []record.Record{parkedRec, liveRec}); err != nil {
			return err
		}
		if !parkedRec.Exists() || parked.Due != r.Due {
			return nil
		}
		if err := tx.Delete(ctx, parkedRec.Key()); err != nil {
			return err
		}
		n = 1
		if liveRec.Exists() {
			// A restored overdue obligation must not be postponed by a newer turn.
			if s.cf.products[coretypes.ExtID(live.Product)].TurnExpiry != nil && live.DueAt.After(s.now()) {
				live.DueAt = s.now()
				live.Due = dueKey(live.Product, live.DueAt, r.id)
				return tx.Set(ctx, liveRec)
			}
			return nil // a trigger re-queued the epoch meanwhile: its row stands
		}
		row := *parked
		row.ParkedAt, row.Attempts = nil, MaxSweepAttempts-1
		if reset {
			row.Attempts = 0
		}
		row.DueAt = s.now()
		row.Due = dueKey(row.Product, row.DueAt, r.id)
		return tx.Set(ctx, record.NewRecordWithData(liveRec.Key(), &row))
	})
	if err != nil {
		logus.Errorf(ctx, "meetingus room: parked sweep row not restored: session=%s epoch=%d", r.MeetingID, r.Epoch)
		return 0
	}
	return n
}

// ParkedSweeps counts the rows resting after MaxSweepAttempts failed
// sweeps (up to 1000), for the host's monitoring: any is an operational
// problem (a gate whose sweep keeps failing). Fix the cause, then call
// RequeueParked (Tick also retries each about every ParkedRetryAfter); the
// count then returns to 0. Invalid rows are counted by InvalidSweeps.
func (s *Service) ParkedSweeps(ctx context.Context) (int, error) {
	n, _, err := s.countParked(ctx)
	return n, err
}

// InvalidSweeps counts parked rows that no service can ever sweep (a
// malformed location, or a product field that disagrees with its due key):
// a bug or a hand-written row, never retried. Inspect them (ERROR log at
// parking), then PurgeInvalidSweeps clears the alert.
func (s *Service) InvalidSweeps(ctx context.Context) (int, error) {
	_, n, err := s.countParked(ctx)
	return n, err
}

// PurgeInvalidSweeps deletes the invalid parked rows (up to 1000) and
// returns how many.
func (s *Service) PurgeInvalidSweeps(ctx context.Context) (int, error) {
	rows, err := s.parkedRows(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		if r.LastError != lastErrorInvalid {
			continue
		}
		if err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, ParkedSweepKey(r.id))
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// countParked counts the parked rows: (retryable, invalid).
func (s *Service) countParked(ctx context.Context) (retryable, invalid int, err error) {
	rows, err := s.parkedRows(ctx)
	for _, r := range rows {
		if r.LastError == lastErrorInvalid {
			invalid++
		} else {
			retryable++
		}
	}
	return retryable, invalid, err
}

// parkedRows reads the parked rows of every product (up to 1000).
func (s *Service) parkedRows(ctx context.Context) ([]sweepRow, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	return queryRows(ctx, db, parkedSweepsCollection, nil, 1000)
}

// StaleAfter is how far past due a queue row must be for StaleSweeps.
const StaleAfter = time.Hour

// StaleSweeps counts queue rows (up to 100) more than StaleAfter past due,
// of any product (one query on the single-field dueAt index). Any is an
// operational problem the host should alert on: rows of a product no
// running service is bound to (a binding removed, or never deployed, with
// rooms still queued), rows written before the product-prefixed due key,
// or Tick not running at all (review 3 minor 1).
func (s *Service) StaleSweeps(ctx context.Context) (int, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return 0, err
	}
	q := dal.From(dal.NewCollectionRef(sweepsCollection, "", extKey())).NewQuery().
		WhereField("dueAt", dal.LessThen, s.now().Add(-StaleAfter)).Limit(100).
		SelectIntoRecord(func() record.Record { return record.NewRecordWithData(SweepKey(Location{}, 0), &SweepRecord{}) })
	reader, err := db.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return 0, err
	}
	defer func() { _ = reader.Close() }()
	n := 0
	for {
		if _, err := reader.Next(); err != nil {
			if errors.Is(err, dal.ErrNoMoreRecords) {
				return n, nil
			}
			return n, err
		}
		n++
	}
}

// sweepRow is a queue row with its document id.
type sweepRow struct {
	id string
	SweepRecord
}

// querySweeps reads up to limit work-queue records in due order, optionally filtered.
func querySweeps(ctx context.Context, rs dal.ReadSession, where []dal.Condition, limit int) ([]sweepRow, error) {
	return queryRows(ctx, rs, sweepsCollection, where, limit)
}

// queryRows queries a queue collection (live or parked) in due order.
func queryRows(ctx context.Context, rs dal.ReadSession, collection string, where []dal.Condition, limit int) ([]sweepRow, error) {
	var qb dal.IQueryBuilder = dal.From(dal.NewCollectionRef(collection, "", extKey())).NewQuery()
	if len(where) > 0 {
		qb = qb.Where(where...)
	}
	q := qb.OrderBy(dal.AscendingField("due")).Limit(limit).
		SelectIntoRecord(func() record.Record { return record.NewRecordWithData(SweepKey(Location{}, 0), &SweepRecord{}) })
	reader, err := rs.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	var out []sweepRow
	for len(out) < limit {
		r, err := reader.Next()
		if errors.Is(err, dal.ErrNoMoreRecords) {
			break
		}
		if err != nil {
			return nil, err
		}
		id, _ := r.Key().ID.(string)
		out = append(out, sweepRow{id: id, SweepRecord: *r.Data().(*SweepRecord)}) // SelectIntoRecord above makes every row one
	}
	return out, nil
}
