package room4meetingus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// AdmittedPeople counts the distinct people (user ids) admitted to the
// meeting's room across all of its epochs: everyone whose credential was
// revealed (GateRecord.Participants not Pending), whether or not they then
// joined. A person admitted in several epochs, or with several kinds (a
// viewer later called on as a speaker), counts once. A meeting without a
// room is 0. One read transaction; it writes nothing and calls no provider.
// AskStage's host adapter uses it for RoomParticipants.AdmittedPeople (a
// demo's participants count).
func (s *Service) AdmittedPeople(ctx context.Context, sub c.Subject) (int, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return 0, err
	}
	n := 0
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		n = 0
		room := &RoomRecord{}
		rr := record.NewRecordWithData(RoomKey(loc), room)
		if err := tx.GetMulti(ctx, []record.Record{rr}); err != nil {
			return err
		}
		if !rr.Exists() {
			return nil
		}
		if room.CurrentEpoch < 1 || room.CurrentEpoch > MaxEpochs {
			return ErrInvalidRequest
		}
		gates := make([]*GateRecord, room.CurrentEpoch)
		recs := make([]record.Record, room.CurrentEpoch)
		for i := range gates {
			gates[i] = &GateRecord{}
			recs[i] = record.NewRecordWithData(EpochKey(loc, i+1), gates[i])
		}
		if err := tx.GetMulti(ctx, recs); err != nil {
			return err
		}
		seen := map[string]bool{}
		for i, g := range gates {
			if !recs[i].Exists() {
				continue
			}
			for _, pe := range g.Participants {
				if !pe.Pending && !seen[pe.UserID] {
					seen[pe.UserID], n = true, n+1
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
