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
var _ c.RoomAttendeeReader = (*Service)(nil)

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
// Insert requires absence, so stale independent creations cannot overwrite it.
func (a attendeeRead) write(ctx context.Context, tx dal.ReadwriteTransaction, after c.Attendee, fields []update.Update) error {
	if !a.rec.Exists() {
		return tx.Insert(ctx, record.NewRecordWithData(a.rec.Key(), &after))
	}
	return tx.Update(ctx, a.rec.Key(), fields)
}

// PrepareRemovalInTx implements c.RoomAttendees.
func (s *Service) PrepareRemovalInTx(ctx context.Context, tx dal.ReadwriteTransaction, r c.Removal) (c.AttendeeWrite, error) {
	return s.PrepareAttendeeChangesInTx(ctx, tx, c.AttendeeChanges{Removal: &r})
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
	return s.PrepareAttendeeChangesInTx(ctx, tx, c.AttendeeChanges{Consent: &ch})
}

// PrepareAttendeeChangesInTx reads once and plans one attendee write. Even
// when the record is initially absent, consent and removal cannot overwrite
// each other. All validation and reads precede every write.
func (s *Service) PrepareAttendeeChangesInTx(ctx context.Context, tx dal.ReadwriteTransaction, changes c.AttendeeChanges) (c.AttendeeWrite, error) {
	return s.prepareAttendeeChangesInTx(ctx, tx, changes, true)
}

func (s *Service) prepareAttendeeChangesInTx(ctx context.Context, tx dal.ReadwriteTransaction, changes c.AttendeeChanges, queue bool) (c.AttendeeWrite, error) {
	ch, r := changes.Consent, changes.Removal
	if ch == nil && r == nil {
		return c.AttendeeWrite{}, ErrInvalidRequest
	}
	var sub c.Subject
	var userID string
	if ch != nil {
		sub, userID = ch.Subject, ch.UserID
		switch ch.Answer {
		case c.ConsentYes, c.ConsentWithdrawn, c.ConsentDeclined:
		default:
			return c.AttendeeWrite{}, ErrInvalidRequest
		}
		if !validIDs(ch.UserID, ch.Wording) {
			return c.AttendeeWrite{}, ErrInvalidRequest
		}
	}
	var reason c.Reason
	if r != nil {
		if ch != nil && (ch.Subject != r.Subject || ch.UserID != r.UserID) {
			return c.AttendeeWrite{}, ErrInvalidRequest
		}
		sub, userID = r.Subject, r.UserID
		var ok bool
		if reason, ok = c.RevocationReason(r.Reason); !ok || !validIDs(r.UserID, r.By) {
			return c.AttendeeWrite{}, ErrInvalidRequest
		}
	}
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return c.AttendeeWrite{}, err
	}
	at := newAttendeeRead(loc, userID)
	room, rev := &RoomRecord{}, &RevocationRecord{}
	roomRec, revRec := record.NewRecordWithData(RoomKey(loc), room), record.NewRecordWithData(RevocationKey(loc, userID), rev)
	reads := []record.Record{at.rec}
	if r != nil {
		reads = append(reads, roomRec, revRec)
	}
	if err := tx.GetMulti(ctx, reads); err != nil {
		return c.AttendeeWrite{}, err
	}
	stored := at.stored()
	after := c.Attendee{}
	if stored != nil {
		after = *stored
	}
	var writes []record.Record
	var fields []update.Update
	if r != nil {
		if !revRec.Exists() {
			*rev = RevocationRecord{UserID: userID, Reason: reason, RevokedAt: s.now()}
			writes = append(writes, revRec)
			if queue && roomRec.Exists() && room.CurrentEpoch >= 1 {
				queued, err := s.prepareSweepTrigger(ctx, tx, loc, room.CurrentEpoch, rev.RevokedAt)
				if err != nil {
					return c.AttendeeWrite{}, err
				}
				writes = append(writes, queued)
			}
		}
		if after.Removed == nil {
			after.Removed = &c.AttendeeRemoval{At: rev.RevokedAt, By: r.By, Reason: revokedReason(rev.Reason)}
			fields = append(fields, update.ByFieldName("removed", after.Removed))
		}
	}
	if ch != nil {
		var cur *c.Consent
		if after.Consents != nil {
			cur = after.Consents.Broadcast
		}
		change := ch.Answer != c.ConsentDeclined &&
			(ch.Answer != c.ConsentWithdrawn || cur != nil) &&
			(cur == nil || cur.Answer != ch.Answer || cur.Wording != ch.Wording)
		if change {
			now := s.now()
			consent := &c.Consent{Answer: ch.Answer, At: now, Wording: ch.Wording}
			after.Consents = &c.AttendeeConsents{Broadcast: consent}
			after.ConsentLog = appendConsentLog(after.ConsentLog,
				c.ConsentLogEntry{Purpose: c.ConsentPurposeBroadcast, Answer: ch.Answer, At: now, Wording: ch.Wording})
			fields = append(fields, update.ByFieldPath(update.FieldPath{"consents", "broadcast"}, consent),
				update.ByFieldName("consentLog", after.ConsentLog))
		}
	}
	if len(writes) == 0 && len(fields) == 0 {
		return c.NewAttendeeWrite(stored, stored, nil), nil
	}
	return c.NewAttendeeWrite(stored, &after, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if len(writes) > 0 {
			if err := tx.SetMulti(ctx, writes); err != nil {
				return err
			}
		}
		if len(fields) == 0 {
			return nil
		}
		return at.write(ctx, tx, after, fields)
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
	if err == nil {
		// Like SetStage, successful no-op/replay operations also emit a hint.
		// Prepared writes leave postcommit notification to their outer owner.
		s.notifyStageInvalidation(ctx, ch.Subject)
	}
	return w.Attendee, err
}

// Attendee implements c.RoomAttendees.
func (s *Service) Attendee(ctx context.Context, sub c.Subject, userID string) (*c.Attendee, error) {
	loc := subjectLocation(sub)
	if err := s.validateAttendeeRead(loc, userID); err != nil {
		return nil, err
	}
	var out *c.Attendee
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
		out, err = readAttendee(ctx, tx, loc, userID)
		return err
	})
	return out, err
}

func (s *Service) validateAttendeeRead(loc Location, userID string) error {
	if err := s.bound(loc); err != nil {
		return err
	}
	if !idPattern.MatchString(userID) {
		return ErrInvalidRequest
	}
	return nil
}

func (s *Service) ReadAttendeeInTx(ctx context.Context, tx dal.ReadSession, sub c.Subject, userID string) (*c.Attendee, error) {
	loc := subjectLocation(sub)
	if err := s.validateAttendeeRead(loc, userID); err != nil {
		return nil, err
	}
	return readAttendee(ctx, tx, loc, userID)
}

func readAttendee(ctx context.Context, tx dal.ReadSession, loc Location, userID string) (*c.Attendee, error) {
	at := newAttendeeRead(loc, userID)
	if err := tx.GetMulti(ctx, []record.Record{at.rec}); err != nil {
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
