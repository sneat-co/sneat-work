package room4meetingus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

var _ c.RoomBroadcastGateReader = (*Service)(nil)

// BroadcastGateInTx checks native room facts using only the supplied transaction.
// Missing room/gate/locator returns ErrNoRoom; invalid stored linkage returns
// ErrInvalidRequest; provider mismatch returns errProvider; a gate outside its
// open ready interval returns ErrRoomClosing. Self mapping/ejection/revocation
// refusal, a view-only participant (c.KindViewer) and a person no
// credential of whom was revealed yet, return
// ErrBroadcastGateDenied. Read errors propagate unchanged.
func (s *Service) BroadcastGateInTx(ctx context.Context, tx dal.ReadTransaction, sub c.Subject, userID string) (c.BroadcastGateState, error) {
	var z c.BroadcastGateState
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return z, err
	}
	if s.cf.products[loc.Product].Room != RoomShow || tx == nil || !validIDs(userID) {
		return z, ErrInvalidRequest
	}
	room := &RoomRecord{}
	rr := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rr}); err != nil {
		return z, err
	}
	if !rr.Exists() {
		return z, c.ErrNoRoom
	}
	key := dbo4meetingus.NewMeetingKey(loc.SpaceID, s.cf.products[loc.Product].Meetings.ExtensionID(), loc.MeetingID).String()
	if room.Product != string(loc.Product) || room.SpaceID != string(loc.SpaceID) || room.MeetingID != loc.MeetingID || room.MeetingKey != key || room.CurrentEpoch < 1 || room.CurrentEpoch > MaxEpochs {
		return z, ErrInvalidRequest
	}
	g := &GateRecord{}
	gr := record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), g)
	rev := record.NewRecordWithData(RevocationKey(loc, userID), &RevocationRecord{})
	if err := tx.GetMulti(ctx, []record.Record{gr, rev}); err != nil {
		return z, err
	}
	if !gr.Exists() {
		return z, c.ErrNoRoom
	}
	if g.Epoch != room.CurrentEpoch || g.Product != room.Product || g.SpaceID != room.SpaceID || g.MeetingID != room.MeetingID || g.MeetingKey != key {
		return z, ErrInvalidRequest
	}
	mode, valid := p.ParseGroupRoomName(g.RoomName)
	if !valid || mode != s.cf.mode || g.Account != s.cf.account || g.Mode != string(s.cf.mode) {
		return z, errProvider
	}
	if g.OpensAt.IsZero() || g.StartsAt.Before(g.OpensAt) || !g.EndsAt.After(g.StartsAt) || g.ClosesAt.Before(wholeSecond(g.EndsAt)) {
		return z, ErrInvalidRequest
	}
	sched, err := s.cf.products[loc.Product].Schedule.Schedule(ctx, readOnly{tx: tx}, sub)
	if err != nil {
		return z, err
	}
	if !validSchedule(sched, loc, s.cf.products[loc.Product].Room) {
		return z, ErrInvalidRequest
	}
	now := s.now()
	// This new action requires the current owning occurrence, not the old
	// window retained by general pending-revision rollover semantics.
	if sched.Cancelled || now.Before(sched.OpensAt) || !now.Before(closesAt(sched)) ||
		g.OccurrenceRevision != sched.OccurrenceRevision || !g.OpensAt.Equal(sched.OpensAt) ||
		!g.StartsAt.Equal(sched.StartsAt) || !g.EndsAt.Equal(sched.EndsAt) || !g.ClosesAt.Equal(closesAt(sched)) {
		return z, ErrRoomClosing
	}
	if g.State != GateOpen || g.Provider.State != ProviderReady || now.Before(g.OpensAt) || !now.Before(g.ClosesAt) {
		return z, ErrRoomClosing
	}
	if rev.Exists() || g.ejectionOf(userID) >= 0 {
		return z, c.ErrBroadcastGateDenied
	}
	pe, ok := g.participant(userID)
	// A viewer is view-only: never a broadcaster, whatever the product asks.
	if !ok || pe.Pending || !validIDs(pe.ContactID) || pe.currentKind().ViewOnly() {
		return z, c.ErrBroadcastGateDenied
	}
	if _, err := p.ParseAlias(pe.Alias); err != nil {
		return z, c.ErrBroadcastGateDenied
	}
	count := 0
	for _, entry := range g.Participants {
		if entry.UserID == userID {
			count++
		}
	}
	if count != 1 || g.aliasTaken(pe.Alias, userID) {
		return z, c.ErrBroadcastGateDenied
	}
	l := &LocatorRecord{}
	lr := record.NewRecordWithData(LocatorKey(g.Account, g.Mode, g.RoomName), l)
	if err := tx.GetMulti(ctx, []record.Record{lr}); err != nil {
		return z, err
	}
	if !lr.Exists() {
		return z, c.ErrNoRoom
	}
	if l.Account != g.Account || l.Mode != g.Mode || l.RoomName != g.RoomName || l.Product != g.Product || l.SpaceID != g.SpaceID || l.MeetingID != g.MeetingID || l.Epoch != g.Epoch {
		return z, ErrInvalidRequest
	}
	return c.BroadcastGateState{Epoch: g.Epoch, ContactID: pe.ContactID}, nil
}
