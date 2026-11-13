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

// ScheduleChangedInTx implements c.RoomLifecycle: it queues the room's
// current epoch for an immediate sweep through the caller's transaction.
// Call it BEFORE any write in tx: it reads the room record. A room nobody
// entered is nothing to poke (no write).
func (s *Service) ScheduleChangedInTx(ctx context.Context, tx dal.ReadwriteTransaction, sub c.Subject) error {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return err
	}
	room := &RoomRecord{}
	rec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return err
	}
	if !rec.Exists() || room.CurrentEpoch < 1 {
		return nil
	}
	return tx.Set(ctx, sweepRecord(loc, room.CurrentEpoch, s.now()))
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
	loc := Location{Product: r.Product, SpaceID: r.SpaceID, MeetingID: r.MeetingID}
	if err := s.bound(loc); err != nil {
		return err
	}
	reason, ok := c.RevocationReason(r.Reason)
	if !ok || !idPattern.MatchString(r.UserID) {
		return ErrInvalidRequest
	}
	room, rev := &RoomRecord{}, &RevocationRecord{}
	roomRec, revRec := record.NewRecordWithData(RoomKey(loc), room), record.NewRecordWithData(RevocationKey(loc, r.UserID), rev)
	if err := tx.GetMulti(ctx, []record.Record{roomRec, revRec}); err != nil {
		return err
	}
	if revRec.Exists() {
		return nil
	}
	now := s.now()
	*rev = RevocationRecord{UserID: r.UserID, Reason: reason, RevokedAt: now}
	writes := []record.Record{revRec}
	if roomRec.Exists() && room.CurrentEpoch >= 1 {
		writes = append(writes, sweepRecord(loc, room.CurrentEpoch, now))
	}
	return tx.SetMulti(ctx, writes)
}

// Revoke implements c.RoomLifecycle: RevokeInTx in its own transaction, then
// a sweep of the room at once (best effort: a failed ban or readback is
// retried by Tick with backoff).
func (s *Service) Revoke(ctx context.Context, r c.Revocation) error {
	if err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return s.RevokeInTx(ctx, tx, r)
	}); err != nil {
		return err
	}
	if _, err := s.SweepRoom(ctx, Location{Product: r.Product, SpaceID: r.SpaceID, MeetingID: r.MeetingID}); err != nil {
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
		case ej.BannedAt == nil:
			bans = append(bans, ej)
		default:
			confirming = true
		}
	}
	return bans, confirming
}

// ban bans each due alias through the provider (every device slot). A room
// the provider no longer has counts as banned: nobody can join it.
func (s *Service) ban(ctx context.Context, room string, due []EjectionEntry) providerWork {
	var work providerWork
	for _, ej := range due {
		alias, err := p.ParseAlias(ej.Alias)
		if err == nil {
			_, err = s.cf.transport.BanAlias(ctx, room, alias)
		}
		switch {
		case err == nil, errors.Is(err, p.ErrNotFound):
			work.banned = append(work.banned, ej.UserID)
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

// applyEjections records an ejection for each newly revoked participant and
// applies the provider step: a ban done (wait for a readback after it), a
// ban failed (back off), and a readback taken after the ban that no longer
// shows the alias (confirmed: the person's credentials retire). A readback
// that still shows them bans again after a backoff.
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
		ej := &g.Ejections[i]
		if ej.ConfirmedAt != nil {
			continue
		}
		_, failed := w.banFailed[ej.UserID]
		switch {
		case w.noRoom:
			g.confirmEjection(ej, now)
			*ejected++
		case slices.Contains(w.banned, ej.UserID):
			at := w.bannedAt
			ej.BannedAt, ej.Attempts, ej.NextAt = &at, ej.Attempts+1, at.Add(s.cf.readback)
		case failed:
			ej.Attempts++
			ej.NextAt = now.Add(cleanupBackoff(ej.Attempts))
		case ej.BannedAt != nil && w.snap != nil && w.snap.At.After(*ej.BannedAt):
			if len(w.snap.shownSlots(ej.Alias)) > 0 { // still connected after the ban: ban again
				ej.BannedAt, ej.NextAt = nil, now.Add(cleanupBackoff(ej.Attempts))
				break
			}
			g.confirmEjection(ej, now)
			*ejected++
		default:
			continue
		}
		changed = true
	}
	return changed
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
