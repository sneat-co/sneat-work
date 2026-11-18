package room4meetingus

import (
	"context"
	"errors"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// StreamRecovery describes cleanup of a known location, not fleet discovery.
// Stopped counts successful stop confirmations, not previously active streams.
// Pending counts tracked candidates, not unknown candidates after a failed read.
type StreamRecovery struct{ Epochs, Candidates, Stopped, Pending int }

// Stop stops all streams tracked by this object for a bound location. It does
// not discover streams from an earlier process. A prior recovery failure stays
// a failure until RecoverKnownLocation succeeds, even if all tracked stops do.
// Like Start, callers must authorize any public request before invoking Stop.
func (x *StageStream) Stop(ctx context.Context, sub c.Subject) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	loc := subjectLocation(sub)
	if err := x.room.bound(loc); err != nil {
		return err
	}
	if x.room.cf.products[loc.Product].Room == RoomPrivateConversation {
		return ErrInvalidRequest
	}
	x.requireStops(loc)
	err := x.stop(ctx, loc, "", nil)
	if cause, required := x.recovery[loc]; required {
		return errors.Join(ErrStreamNotCleared, cause, err)
	}
	return err
}

// RecoverKnownLocation validates existing room, <=8 epoch and <=8 reciprocal
// locator records in one read transaction, then stops every candidate stream.
// All reads complete before any provider call. It never starts streams, stores
// targets, disconnects participants or closes provider rooms. It serializes
// only with this object's operations, not other processes or replicas.
//
// Every failure retains a process-local barrier against Start/Sync until an
// explicit RecoverKnownLocation succeeds. Missing records are not proof of
// absence. Fresh-process recovery still needs the host to discover all relevant
// locations and exclude concurrent writers; this method supplies neither.
func (x *StageStream) RecoverKnownLocation(ctx context.Context, sub c.Subject) (StreamRecovery, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	loc := subjectLocation(sub)
	if err := x.room.bound(loc); err != nil {
		return StreamRecovery{}, err
	}
	if x.room.cf.products[loc.Product].Room != RoomShow {
		return StreamRecovery{}, ErrInvalidRequest
	}
	if x.recovery == nil {
		x.recovery = map[Location]error{}
	}
	x.recovery[loc] = ErrStreamNotCleared
	names, err := x.room.streamRecoveryRooms(ctx, loc)
	if err != nil {
		x.recovery[loc] = err
		return StreamRecovery{Pending: len(x.live[loc])}, errors.Join(ErrStreamNotCleared, err)
	}
	for _, name := range names {
		x.track(loc, name)
	}
	x.requireStops(loc)
	res := StreamRecovery{Epochs: len(names), Candidates: len(x.live[loc])}
	err = x.stop(ctx, loc, "", nil)
	res.Pending = len(x.live[loc])
	res.Stopped = res.Candidates - res.Pending
	if err != nil {
		x.recovery[loc] = err
		return res, err
	}
	delete(x.recovery, loc)
	return res, nil
}

// requireStops registers the full known set before the first provider attempt.
// Existing failure causes remain available for subsequent attempts.
func (x *StageStream) requireStops(loc Location) {
	if x.pending == nil {
		x.pending = map[Location]map[string]error{}
	}
	if x.pending[loc] == nil {
		x.pending[loc] = map[string]error{}
	}
	for _, name := range x.live[loc] {
		if _, ok := x.pending[loc][name]; !ok {
			x.pending[loc][name] = nil
		}
	}
}

func (s *Service) streamRecoveryRooms(ctx context.Context, loc Location) ([]string, error) {
	var names []string
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		names = nil
		room := &RoomRecord{}
		rr := record.NewRecordWithData(RoomKey(loc), room)
		if err := tx.GetMulti(ctx, []record.Record{rr}); err != nil {
			return err
		}
		if !rr.Exists() {
			return c.ErrNoRoom
		}
		meetingKey := dbo4meetingus.NewMeetingKey(loc.SpaceID, s.cf.products[loc.Product].Meetings.ExtensionID(), loc.MeetingID).String()
		if room.Product != string(loc.Product) || room.SpaceID != string(loc.SpaceID) || room.MeetingID != loc.MeetingID || room.MeetingKey != meetingKey || room.CurrentEpoch < 1 || room.CurrentEpoch > MaxEpochs {
			return ErrInvalidRequest
		}
		gates := make([]record.Record, room.CurrentEpoch)
		for i := range gates {
			gates[i] = record.NewRecordWithData(EpochKey(loc, i+1), &GateRecord{})
		}
		if err := tx.GetMulti(ctx, gates); err != nil {
			return err
		}
		locators := make([]record.Record, len(gates))
		seen := map[string]bool{}
		for i, r := range gates {
			if !r.Exists() {
				return c.ErrNoRoom
			}
			g := r.Data().(*GateRecord)
			if g.Epoch != i+1 || g.Product != room.Product || g.SpaceID != room.SpaceID || g.MeetingID != room.MeetingID || g.MeetingKey != meetingKey {
				return ErrInvalidRequest
			}
			mode, valid := p.ParseGroupRoomName(g.RoomName)
			if !valid || mode != s.cf.mode || g.Account != s.cf.account || g.Mode != string(s.cf.mode) {
				return errProvider
			}
			if seen[g.RoomName] {
				return ErrInvalidRequest
			}
			seen[g.RoomName] = true
			locators[i] = record.NewRecordWithData(LocatorKey(g.Account, g.Mode, g.RoomName), &LocatorRecord{})
			names = append(names, g.RoomName)
		}
		if err := tx.GetMulti(ctx, locators); err != nil {
			return err
		}
		for i, r := range locators {
			if !r.Exists() {
				return c.ErrNoRoom
			}
			l := r.Data().(*LocatorRecord)
			if l.Account != s.cf.account || l.Mode != string(s.cf.mode) || l.RoomName != names[i] || l.Product != room.Product || l.SpaceID != room.SpaceID || l.MeetingID != room.MeetingID || l.Epoch != i+1 {
				return ErrInvalidRequest
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return names, nil
}
