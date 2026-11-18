package room4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.RoomStageAttendeePreparer = (*Service)(nil)

// PrepareStageAndAttendeeChangesInTx is the single queue owner when stage and
// attendee plans compose. Suppression is internal only; callers cannot create
// an unqueued standalone safety mutation through a bypass flag.
func (s *Service) PrepareStageAndAttendeeChangesInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.StageAttendeeChange) (c.StageWrite, error) {
	if tx == nil {
		return c.StageWrite{}, ErrInvalidRequest
	}
	if (ch.Attendee.Consent != nil && ch.Attendee.Consent.Subject != ch.Stage.Subject) || (ch.Attendee.Removal != nil && ch.Attendee.Removal.Subject != ch.Stage.Subject) {
		return c.StageWrite{}, ErrInvalidRequest
	}
	sw, err := s.prepareStageInTx(ctx, tx, ch.Stage, false)
	if err != nil {
		return c.StageWrite{}, err
	}
	aw, err := s.prepareAttendeeChangesInTx(ctx, tx, ch.Attendee, false)
	if err != nil {
		return c.StageWrite{}, err
	}
	loc := subjectLocation(ch.Stage.Subject)
	room := &RoomRecord{}
	if err = tx.GetMulti(ctx, []record.Record{record.NewRecordWithData(RoomKey(loc), room)}); err != nil {
		return c.StageWrite{}, err
	}
	turnQueue := s.cf.products[loc.Product].TurnExpiry != nil && sw.Stage.Turn != nil
	if turnQueue && room.CurrentEpoch < 1 {
		return c.StageWrite{}, ErrInvalidRequest
	}
	var queued record.Record
	if room.CurrentEpoch >= 1 && (turnQueue || ch.Attendee.Removal != nil) {
		queued, err = s.prepareSweepTrigger(ctx, tx, loc, room.CurrentEpoch, s.now())
		if err != nil {
			return c.StageWrite{}, err
		}
	}
	return c.NewStageWrite(sw.Stage, func(ctx context.Context) error {
		if err := sw.Apply(ctx); err != nil {
			return err
		}
		if err := aw.Apply(ctx, tx); err != nil {
			return err
		}
		if queued != nil {
			return tx.Set(ctx, queued)
		}
		return nil
	}), nil
}
