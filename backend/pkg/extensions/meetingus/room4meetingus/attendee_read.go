// Copyright (c) 2026 Sneat.co
package room4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.RoomAttendeeSnapshotReader = (*Service)(nil)

// AttendeeInTx reads both private facts through the caller's transaction.
// Presence of a canonical revocation is authoritative regardless of its reason
// or whether the optional attendee removal mirror has been written.
func (s *Service) AttendeeInTx(ctx context.Context, tx dal.ReadSession, sub c.Subject, userID string) (c.AttendeeSnapshot, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return c.AttendeeSnapshot{}, err
	}
	if tx == nil || !idPattern.MatchString(userID) {
		return c.AttendeeSnapshot{}, ErrInvalidRequest
	}
	at := newAttendeeRead(loc, userID)
	rev := record.NewRecordWithData(RevocationKey(loc, userID), new(RevocationRecord))
	if err := tx.GetMulti(ctx, []record.Record{at.rec, rev}); err != nil {
		return c.AttendeeSnapshot{}, err
	}
	return c.AttendeeSnapshot{Attendee: at.stored(), Revoked: rev.Exists()}, nil
}
