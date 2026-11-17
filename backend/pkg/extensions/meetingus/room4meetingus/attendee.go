package room4meetingus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.RoomAttendees = (*Service)(nil)

// attendeeRead is the person's attendee record as read in a transaction.
type attendeeRead struct {
	rec  record.Record
	data *AttendeeRecord
}

func newAttendeeRead(loc Location, userID string) attendeeRead {
	data := &AttendeeRecord{}
	return attendeeRead{rec: record.NewRecordWithData(AttendeeKey(loc, userID), data), data: data}
}

// stored is the record as read: nil when there is none.
func (a attendeeRead) stored() *c.Attendee {
	if !a.rec.Exists() {
		return nil
	}
	cp := *a.data
	return &cp
}

// write stores after: the whole record when there was none (it is created
// only now that there is something to record), else only the given fields.
func (a attendeeRead) write(ctx context.Context, tx dal.ReadwriteTransaction, after c.Attendee, fields []update.Update) error {
	if !a.rec.Exists() {
		return tx.Set(ctx, record.NewRecordWithData(a.rec.Key(), &after))
	}
	return tx.Update(ctx, a.rec.Key(), fields)
}

// PrepareRemovalInTx implements c.RoomAttendees.
func (s *Service) PrepareRemovalInTx(ctx context.Context, tx dal.ReadwriteTransaction, r c.Removal) (c.AttendeeWrite, error) {
	loc := subjectLocation(r.Subject)
	if err := s.bound(loc); err != nil {
		return c.AttendeeWrite{}, err
	}
	reason, ok := c.RevocationReason(r.Reason)
	if !ok || !validIDs(r.UserID, r.By) {
		return c.AttendeeWrite{}, ErrInvalidRequest
	}
	room, rev := &RoomRecord{}, &RevocationRecord{}
	roomRec, revRec := record.NewRecordWithData(RoomKey(loc), room), record.NewRecordWithData(RevocationKey(loc, r.UserID), rev)
	at := newAttendeeRead(loc, r.UserID)
	if err := tx.GetMulti(ctx, []record.Record{roomRec, revRec, at.rec}); err != nil {
		return c.AttendeeWrite{}, err
	}
	stored := at.stored()
	if stored != nil && stored.Removed != nil && revRec.Exists() {
		return c.NewAttendeeWrite(stored, stored, nil), nil // the first removal is kept
	}
	var writes []record.Record
	if !revRec.Exists() { // exactly RevokeInTx's writes
		*rev = RevocationRecord{UserID: r.UserID, Reason: reason, RevokedAt: s.now()}
		writes = append(writes, revRec)
		if roomRec.Exists() && room.CurrentEpoch >= 1 {
			writes = append(writes, sweepRecord(loc, room.CurrentEpoch, rev.RevokedAt))
		}
	}
	after := c.Attendee{}
	if stored != nil {
		after = *stored
	}
	writeAttendee := after.Removed == nil
	if writeAttendee {
		after.Removed = &c.AttendeeRemoval{At: rev.RevokedAt, By: r.By, Reason: revokedReason(rev.Reason)}
	}
	return c.NewAttendeeWrite(stored, &after, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if len(writes) > 0 {
			if err := tx.SetMulti(ctx, writes); err != nil {
				return err
			}
		}
		if !writeAttendee {
			return nil
		}
		return at.write(ctx, tx, after, []update.Update{update.ByFieldName("removed", after.Removed)})
	}), nil
}

// Remove implements c.RoomAttendees.
func (s *Service) Remove(ctx context.Context, r c.Removal) (c.Attendee, error) {
	var w c.AttendeeWrite
	if err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if w, err = s.PrepareRemovalInTx(ctx, tx, r); err != nil {
			return err
		}
		return w.Apply(ctx, tx)
	}); err != nil {
		return c.Attendee{}, err
	}
	if _, err := s.SweepRoom(ctx, subjectLocation(r.Subject)); err != nil {
		logus.Warningf(ctx, "meetingus room: sweep after removal failed (Tick retries): session=%s", r.MeetingID)
	}
	return *w.Attendee, nil
}

// PrepareConsentInTx implements c.RoomAttendees.
func (s *Service) PrepareConsentInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.ConsentChange) (c.AttendeeWrite, error) {
	loc := subjectLocation(ch.Subject)
	if err := s.bound(loc); err != nil {
		return c.AttendeeWrite{}, err
	}
	switch ch.Answer {
	case c.ConsentYes, c.ConsentWithdrawn, c.ConsentDeclined:
	default:
		return c.AttendeeWrite{}, ErrInvalidRequest
	}
	if !validIDs(ch.UserID, ch.Wording) {
		return c.AttendeeWrite{}, ErrInvalidRequest
	}
	at := newAttendeeRead(loc, ch.UserID)
	if err := tx.GetMulti(ctx, []record.Record{at.rec}); err != nil {
		return c.AttendeeWrite{}, err
	}
	stored := at.stored()
	var cur *c.Consent
	if stored != nil && stored.Consents != nil {
		cur = stored.Consents.Broadcast
	}
	switch {
	case ch.Answer == c.ConsentDeclined, // never stored (sheet C)
		ch.Answer == c.ConsentWithdrawn && cur == nil,                      // nothing given, nothing to withdraw
		cur != nil && cur.Answer == ch.Answer && cur.Wording == ch.Wording: // the stored answer again
		return c.NewAttendeeWrite(stored, stored, nil), nil
	}
	now := s.now()
	after := c.Attendee{}
	if stored != nil {
		after = *stored
	}
	consent := &c.Consent{Answer: ch.Answer, At: now, Wording: ch.Wording}
	after.Consents = &c.AttendeeConsents{Broadcast: consent}
	after.ConsentLog = appendConsentLog(after.ConsentLog,
		c.ConsentLogEntry{Purpose: c.ConsentPurposeBroadcast, Answer: ch.Answer, At: now, Wording: ch.Wording})
	return c.NewAttendeeWrite(stored, &after, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return at.write(ctx, tx, after, []update.Update{
			update.ByFieldPath(update.FieldPath{"consents", "broadcast"}, consent),
			update.ByFieldName("consentLog", after.ConsentLog),
		})
	}), nil
}

// SetConsent implements c.RoomAttendees.
func (s *Service) SetConsent(ctx context.Context, ch c.ConsentChange) (*c.Attendee, error) {
	var w c.AttendeeWrite
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if w, err = s.PrepareConsentInTx(ctx, tx, ch); err != nil {
			return err
		}
		return w.Apply(ctx, tx)
	})
	return w.Attendee, err
}

// Attendee implements c.RoomAttendees.
func (s *Service) Attendee(ctx context.Context, sub c.Subject, userID string) (*c.Attendee, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(userID) {
		return nil, ErrInvalidRequest
	}
	at := newAttendeeRead(loc, userID)
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return tx.GetMulti(ctx, []record.Record{at.rec})
	})
	if err != nil {
		return nil, err
	}
	return at.stored(), nil
}

// appendConsentLog returns log with e appended, a new slice. Past
// c.MaxConsentLog entries it keeps the FIRST entry and the newest
// c.MaxConsentLog-1, dropping from the middle (owner, 2026-11-15); a change
// is never refused for the bound.
func appendConsentLog(log []c.ConsentLogEntry, e c.ConsentLogEntry) []c.ConsentLogEntry {
	out := append(append(make([]c.ConsentLogEntry, 0, len(log)+1), log...), e)
	if len(out) <= c.MaxConsentLog {
		return out
	}
	return append([]c.ConsentLogEntry{out[0]}, out[len(out)-(c.MaxConsentLog-1):]...)
}

// validIDs: every id matches idPattern.
func validIDs(ids ...string) bool {
	for _, id := range ids {
		if !idPattern.MatchString(id) {
			return false
		}
	}
	return true
}
