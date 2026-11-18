package room4meetingus

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

var _ c.RoomLifecycle = (*Service)(nil)

// retiredRevoked: the person was revoked; their alias ban was confirmed by a
// readback taken after it that no longer shows them (C3).
const retiredRevoked = "revoked"

func subjectLocation(sub c.Subject) Location {
	return Location{Product: sub.Product, SpaceID: sub.SpaceID, MeetingID: sub.MeetingID}
}

// bound validates loc and its product binding.
func (s *Service) bound(loc Location) error {
	if !loc.valid() {
		return ErrInvalidRequest
	}
	if _, ok := s.cf.products[loc.Product]; !ok {
		return ErrInvalidRequest
	}
	return nil
}

// ScheduleChangedInTx implements c.RoomLifecycle: for a cancellation, or a
// move of a room that is not open, it queues the room's current epoch for an
// immediate sweep through the caller's transaction; a move (a Revision other
// than the open epoch's) of an open epoch is refused with *c.RoomOpenError
// and writes nothing. Call it BEFORE any write in tx: it reads the room
// record and the current gate. A room nobody entered is nothing to poke.
func (s *Service) ScheduleChangedInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.ScheduleChange) error {
	loc := subjectLocation(ch.Subject)
	if err := s.bound(loc); err != nil {
		return err
	}
	if !ch.Cancelled && (ch.Revision == "" || len(ch.Revision) > 128) {
		return ErrInvalidRequest
	}
	room := &RoomRecord{}
	rec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return err
	}
	if !rec.Exists() || room.CurrentEpoch < 1 {
		return nil
	}
	gate := &GateRecord{}
	gateRec := record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), gate)
	if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return err
	}
	if gateRec.Exists() && !ch.Cancelled && gate.liveAt(s.now()) && ch.Revision != gate.OccurrenceRevision {
		return &c.RoomOpenError{ClosesAt: gate.ClosesAt}
	}
	queued, err := s.prepareSweepTrigger(ctx, tx, loc, room.CurrentEpoch, s.now())
	if err != nil {
		return err
	}
	return tx.Set(ctx, queued)
}

// ScheduleChanged implements c.RoomLifecycle: it sweeps the room now.
func (s *Service) ScheduleChanged(ctx context.Context, sub c.Subject) error {
	_, err := s.SweepRoom(ctx, subjectLocation(sub))
	return err
}

// RevokeInTx implements c.RoomLifecycle: it writes the revocation document
// (rooms/{id}/revocations/{userID}) and, for a room that exists, queues its
// current epoch due now. Call it BEFORE any write in tx: it reads the room
// and the revocation. A person already revoked keeps the first revocation.
func (s *Service) RevokeInTx(ctx context.Context, tx dal.ReadwriteTransaction, r c.Revocation) error {
	_, err := s.revokeInTx(ctx, tx, r)
	return err
}

func (s *Service) revokeInTx(ctx context.Context, tx dal.ReadwriteTransaction, r c.Revocation) (bool, error) {
	loc := Location{Product: r.Product, SpaceID: r.SpaceID, MeetingID: r.MeetingID}
	if err := s.bound(loc); err != nil {
		return false, err
	}
	reason, ok := c.RevocationReason(r.Reason)
	if !ok || !idPattern.MatchString(r.UserID) {
		return false, ErrInvalidRequest
	}
	room, rev := &RoomRecord{}, &RevocationRecord{}
	roomRec, revRec := record.NewRecordWithData(RoomKey(loc), room), record.NewRecordWithData(RevocationKey(loc, r.UserID), rev)
	if err := tx.GetMulti(ctx, []record.Record{roomRec, revRec}); err != nil {
		return false, err
	}
	if revRec.Exists() {
		return false, nil
	}
	now := s.now()
	*rev = RevocationRecord{UserID: r.UserID, Reason: reason, RevokedAt: now}
	writes := []record.Record{revRec}
	if roomRec.Exists() && room.CurrentEpoch >= 1 {
		queued, err := s.prepareSweepTrigger(ctx, tx, loc, room.CurrentEpoch, now)
		if err != nil {
			return false, err
		}
		writes = append(writes, queued)
	}
	err := tx.SetMulti(ctx, writes)
	return err == nil, err
}

// Revoke implements c.RoomLifecycle: RevokeInTx in its own transaction, then
// a sweep of the room at once (best effort: a failed ban or readback is
// retried by Tick with backoff).
func (s *Service) Revoke(ctx context.Context, r c.Revocation) error {
	var added bool
	if err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		added, err = s.revokeInTx(ctx, tx, r)
		return err
	}); err != nil {
		return err
	}
	sub := c.Subject{Product: r.Product, SpaceID: r.SpaceID, MeetingID: r.MeetingID}
	if added {
		s.notifyStageInvalidation(ctx, sub)
	}
	if _, err := s.SweepRoom(ctx, subjectLocation(sub)); err != nil {
		logus.Warningf(ctx, "meetingus room: sweep after revocation failed (Tick retries): session=%s", r.MeetingID)
	}
	return nil
}

// revocation reads the person's revocation of the room through tx: its
// reason, or "" when the person is not revoked.
func revocation(ctx context.Context, tx dal.ReadSession, loc Location, userID string) (c.Reason, error) {
	rev := &RevocationRecord{}
	rec := record.NewRecordWithData(RevocationKey(loc, userID), rev)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return "", err
	}
	if !rec.Exists() {
		return "", nil
	}
	return revokedReason(rev.Reason), nil
}

// revokedReason is the refusal of a revoked person: the stored reason, or
// not_found for one no product may give (a tampered document grants nothing).
func revokedReason(r c.Reason) c.Reason {
	if rr, ok := c.RevocationReason(r); ok {
		return rr
	}
	return c.ReasonNotFound
}

// readRevocations reads the revocations of the gate's participants that have
// no ejection yet (one read per participant, through tx).
func readRevocations(ctx context.Context, tx dal.ReadSession, loc Location, g *GateRecord) ([]RevocationRecord, error) {
	var recs []record.Record
	for _, pe := range g.Participants {
		if g.ejectionOf(pe.UserID) < 0 {
			recs = append(recs, record.NewRecordWithData(RevocationKey(loc, pe.UserID), &RevocationRecord{}))
		}
	}
	if len(recs) == 0 {
		return nil, nil
	}
	if err := tx.GetMulti(ctx, recs); err != nil {
		return nil, err
	}
	var out []RevocationRecord
	for _, r := range recs {
		if r.Exists() {
			rv := *r.Data().(*RevocationRecord)
			rv.UserID = r.Key().ID.(string) // the key names the person, whatever the document says
			out = append(out, rv)
		}
	}
	return out, nil
}

func (g *GateRecord) ejectionOf(userID string) int {
	return slices.IndexFunc(g.Ejections, func(ej EjectionEntry) bool { return ej.UserID == userID })
}

// ejectionsDue returns the user ids whose ban is due now, and whether a
// banned one waits for a confirming readback that is due.
func (g *GateRecord) ejectionsDue(now time.Time) (bans []EjectionEntry, confirming bool) {
	for _, ej := range g.Ejections {
		switch {
		case ej.ConfirmedAt != nil || ej.NextAt.After(now):
		case ej.BannedAt == nil && ej.IdleAt == nil:
			bans = append(bans, ej)
		default:
			confirming = true
		}
	}
	return bans, confirming
}

// ban bans each due alias through the provider (every device slot). A 404
// means the provider hosts no call in the room right now (or has no room):
// nothing is banned and nothing is recorded, so the person is watched
// (idle), not counted as banned and not as a failure.
func (s *Service) ban(ctx context.Context, room string, due []EjectionEntry) providerWork {
	var work providerWork
	for _, ej := range due {
		alias, err := p.ParseAlias(ej.Alias)
		if err == nil {
			_, err = s.cf.transport.BanAlias(ctx, room, alias)
		}
		switch {
		case err == nil:
			work.banned = append(work.banned, ej.UserID)
		case errors.Is(err, p.ErrNotFound):
			work.idle = append(work.idle, ej.UserID)
		default:
			if work.banFailed == nil {
				work.banFailed = map[string]string{}
			}
			work.banFailed[ej.UserID] = string(p.KindOf(err))
			logus.Warningf(ctx, "meetingus room: ban of a revoked participant failed (retried): kind=%s", p.KindOf(err))
		}
	}
	work.bannedAt = s.now()
	return work
}

// usableUntil is when the person's last unretired credential stops being
// usable to join (its expiry plus the token skew). The provider checks a
// token's exp only at join (Daily, 2026-11-13: still in the call at
// exp+90s), so a person connected before it stays connected: presence, not
// expiry, says they are gone.
func (g GateRecord) usableUntil(userID string) time.Time {
	var at time.Time
	for _, cr := range g.Credentials {
		if cr.UserID == userID && cr.RetiredAt == nil {
			if t := cr.expiry().Add(p.TokenSkew); t.After(at) {
				at = t
			}
		}
	}
	return at
}

// applyEjections records an ejection for each newly revoked participant and
// applies the provider step. Presence lags departures by up to
// PresenceDepartureLag but shows joins at once, so:
//   - a ban done waits PresenceDepartureLag before a readback that still
//     shows the alias counts as a failed ban (then it bans again, backed off);
//   - a ban that found no call in progress (idle) is watched: banned as soon
//     as a readback shows the alias;
//   - a readback after the ban (or idle) that leaves the alias out confirms
//     the ejection once no credential of theirs can still be used to join
//     (their credentials retire); until then it is due again at that time;
//   - a confirmation due with no readback (throttled or failed) is re-dated
//     to the throttle wait or a backoff, never "now";
//   - a confirmed ejection whose alias a later readback shows again is
//     reopened (banned again).
func (s *Service) applyEjections(g *GateRecord, in lifecycleInput, now time.Time, ejected *int) bool {
	changed := false
	for _, rv := range in.revoked { // readRevocations read only those without an ejection
		pe, _ := g.participant(rv.UserID)
		g.Ejections = append(g.Ejections, EjectionEntry{UserID: rv.UserID, Alias: pe.Alias, Reason: revokedReason(rv.Reason),
			RevokedAt: rv.RevokedAt, NextAt: now})
		g.event(EventRevoked, string(revokedReason(rv.Reason)), rv.UserID, now)
		changed = true
	}
	w := in.work
	for i := range g.Ejections {
		if s.applyEjection(g, &g.Ejections[i], w, now, ejected) {
			changed = true
		}
	}
	return changed
}

func (s *Service) applyEjection(g *GateRecord, ej *EjectionEntry, w providerWork, now time.Time, ejected *int) bool {
	shown := w.snap != nil && (len(w.snap.shownSlots(ej.Alias)) > 0 || w.snap.Truncated)
	if ej.ConfirmedAt != nil {
		// a truncated listing names no one: it never reopens a confirmed
		// ejection (review 3 minor 3); only a listing of the person does
		if !shown || w.snap.Truncated || w.noRoom || !w.snap.At.After(*ej.ConfirmedAt) {
			return false
		}
		ej.ConfirmedAt, ej.BannedAt, ej.IdleAt, ej.NextAt = nil, nil, nil, now // seen again: ban again
		return true
	}
	_, failed := w.banFailed[ej.UserID]
	since := ej.BannedAt
	if since == nil {
		since = ej.IdleAt
	}
	switch {
	case w.noRoom:
		g.confirmEjection(ej, now)
		*ejected++
	case slices.Contains(w.banned, ej.UserID):
		at := w.bannedAt
		ej.BannedAt, ej.IdleAt, ej.Attempts, ej.NextAt = &at, nil, ej.Attempts+1, s.confirmAt(g, ej, at)
	case slices.Contains(w.idle, ej.UserID):
		at := w.bannedAt
		ej.IdleAt, ej.BannedAt, ej.Attempts = &at, nil, ej.Attempts+1
		ej.NextAt = s.confirmAt(g, ej, at)
	case failed:
		ej.Attempts++
		ej.NextAt = now.Add(cleanupBackoff(ej.Attempts))
	case since == nil || ej.NextAt.After(now):
		return false // the ban is not due yet, or nothing to confirm yet
	case !w.probed && !w.noRoom:
		return false // no provider step in this transaction
	case w.snap == nil: // the confirmation is due but no readback was taken
		wait := w.throttled
		if w.failed || wait == 0 {
			ej.Attempts++
			wait = cleanupBackoff(ej.Attempts)
		}
		ej.NextAt = now.Add(wait)
	case !w.snap.At.After(*since):
		ej.NextAt = now.Add(s.cf.readback)
	case shown && ej.BannedAt != nil && w.snap.At.Before(ej.BannedAt.Add(PresenceDepartureLag)):
		ej.NextAt = ej.BannedAt.Add(PresenceDepartureLag) // presence lags: not yet evidence the ban failed
	case shown: // still connected after the lag, or connected while idle: ban (again)
		next := now
		if ej.BannedAt != nil {
			next = now.Add(cleanupBackoff(ej.Attempts))
		}
		ej.BannedAt, ej.IdleAt, ej.NextAt = nil, nil, next
	case w.snap.At.Before(g.usableUntil(ej.UserID)):
		ej.NextAt = s.confirmAt(g, ej, now) // left out, but a credential could still join: watch until it cannot
	default:
		g.confirmEjection(ej, now)
		*ejected++
	}
	return true
}

// confirmAt is when an ejection is next checked: when the person's last
// credential stops being usable, but at least a readback interval later.
func (s *Service) confirmAt(g *GateRecord, ej *EjectionEntry, now time.Time) time.Time {
	at := g.usableUntil(ej.UserID)
	if floor := now.Add(s.cf.readback); at.Before(floor) {
		return floor
	}
	return at
}

// confirmEjection marks the ejection confirmed and retires the person's
// unretired credentials (RetiredBy revoked).
func (g *GateRecord) confirmEjection(ej *EjectionEntry, now time.Time) {
	at := now
	ej.ConfirmedAt = &at
	for i := range g.Credentials {
		if cr := &g.Credentials[i]; cr.UserID == ej.UserID && cr.RetiredAt == nil {
			cr.RetiredAt, cr.RetiredBy = &at, retiredRevoked
		}
	}
}
