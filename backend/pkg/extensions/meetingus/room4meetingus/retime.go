package room4meetingus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.RoomTiming = (*Service)(nil)

// openGate reads the room record and its current gate through tx. A room
// without a record, an epoch or a gate is c.ErrNoRoom; one whose gate is
// not live at now is c.ErrRoomNotOpen.
func openGate(ctx context.Context, tx dal.ReadSession, loc Location, now time.Time) (*GateRecord, record.Record, error) {
	room := &RoomRecord{}
	roomRec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{roomRec}); err != nil {
		return nil, nil, err
	}
	if !roomRec.Exists() || room.CurrentEpoch < 1 {
		return nil, nil, c.ErrNoRoom
	}
	gate := &GateRecord{}
	gateRec := record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), gate)
	if err := tx.GetMulti(ctx, []record.Record{gateRec}); err != nil {
		return nil, nil, err
	}
	if !gateRec.Exists() {
		return nil, nil, c.ErrNoRoom
	}
	if !gate.liveAt(now) {
		return nil, nil, c.ErrRoomNotOpen
	}
	return gate, gateRec, nil
}

// Retime implements c.RoomTiming. The provider room's expiry moves first
// (SetRoomExpiry reads it back and fails closed); only then are the epoch's
// close and end stored, with a sweep due now. A failure after the provider
// call stores nothing, and retrying the same absolute value is safe.
func (s *Service) Retime(ctx context.Context, r c.Retime) (time.Time, error) {
	loc := subjectLocation(r.Subject)
	if err := s.bound(loc); err != nil {
		return time.Time{}, err
	}
	if !s.cf.products[loc.Product].Retime {
		return time.Time{}, c.ErrRetimeNotAllowed
	}
	now := s.now()
	if r.Validate() != nil || !r.ClosesAt.After(now) || r.ClosesAt.Sub(now) > c.MaxRetimeAhead {
		return time.Time{}, c.ErrInvalidRetime
	}
	closesAt := r.ClosesAt.UTC()
	var gate *GateRecord
	if err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
		gate, _, err = openGate(ctx, tx, loc, now)
		return err
	}); err != nil {
		return time.Time{}, err
	}
	if gate.ClosesAt.Equal(closesAt) {
		return closesAt, nil
	}
	if _, err := s.cf.transport.SetRoomExpiry(ctx, gate.RoomName, closesAt); err != nil {
		return time.Time{}, err
	}
	epoch := gate.Epoch
	err := s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := s.now()
		g, rec, err := openGate(ctx, tx, loc, now)
		if err != nil {
			return err
		}
		if g.Epoch != epoch {
			return c.ErrRoomNotOpen // a new epoch is a new provider room
		}
		g.ClosesAt, g.EndsAt = closesAt, closesAt
		g.Seq++
		return tx.SetMulti(ctx, []record.Record{rec, sweepRecord(loc, epoch, now)})
	})
	if err != nil {
		return time.Time{}, err
	}
	return closesAt, nil
}
