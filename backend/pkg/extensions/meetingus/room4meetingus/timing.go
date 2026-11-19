// Copyright 2026 Sneat.co
package room4meetingus

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	p "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/provider4meetingus"
)

// RoomTimingOutcome confirms either an existing epoch's timing or genuine
// absence of an allocated room. Neither outcome creates a room or stream.
type RoomTimingOutcome struct {
	NoAllocatedRoom  bool
	Confirmed        bool
	Epoch            int
	EndsAt, ClosesAt time.Time
}

var ErrRoomTimingConflict = errors.New("room timing changed or cannot be reconciled")
var ErrRoomTimingParked = errors.New("room timing requires parked sweep recovery")

type timingSnapshot struct {
	room       *RoomRecord
	gate       *GateRecord
	gateRecord record.Record
	queue      record.Record
	schedule   c.Schedule
}

// ReconcileRoomTiming confirms canonical SAME-occurrence timing. expectedClose
// is a stale-command guard, never permission to extend a room. Cancellation and
// terminal cleanup use the lifecycle API instead. No creation claims or new
// durable intent are used. Hosts must coordinate local Start/End operations;
// remote late writes across replicas remain an activation gate. A provider
// success followed by a DB failure is unconfirmed and requires an explicit retry.
func (s *Service) ReconcileRoomTiming(ctx context.Context, sub c.Subject, expectedClose time.Time) (RoomTimingOutcome, error) {
	if err := ctx.Err(); err != nil {
		return RoomTimingOutcome{}, err
	}
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return RoomTimingOutcome{}, err
	}
	if s.cf.products[loc.Product].Room == RoomPrivateConversation || expectedClose.IsZero() || expectedClose.Nanosecond() != 0 {
		return RoomTimingOutcome{}, ErrInvalidRequest
	}
	var before timingSnapshot
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		before, err = s.readTiming(ctx, tx, loc, expectedClose)
		return err
	})
	if err != nil {
		return RoomTimingOutcome{}, err
	}
	if before.gate == nil {
		return RoomTimingOutcome{NoAllocatedRoom: true, EndsAt: before.schedule.EndsAt, ClosesAt: expectedClose}, nil
	}
	// One bounded provider request, outside either database transaction.
	pctx, cancel := context.WithTimeout(ctx, s.cf.settle)
	actual, err := s.cf.transport.SetRoomExpiry(pctx, before.gate.RoomName, expectedClose)
	providerContextErr := pctx.Err()
	cancel()
	if providerContextErr != nil {
		return RoomTimingOutcome{}, providerContextErr
	}
	if err != nil {
		return RoomTimingOutcome{}, err
	}
	if actual.Name != before.gate.RoomName || !actual.Profile.Equal(before.gate.roomProfile(s.cf.products[loc.Product].Room, expectedClose)) {
		return RoomTimingOutcome{}, errProvider
	}
	var out RoomTimingOutcome
	err = s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out = RoomTimingOutcome{}
		current, err := s.readTiming(ctx, tx, loc, expectedClose)
		if err != nil {
			return err
		}
		g := current.gate
		if g == nil || g.Epoch != before.gate.Epoch || g.RoomName != before.gate.RoomName || g.OccurrenceRevision != before.gate.OccurrenceRevision || !g.OpensAt.Equal(before.gate.OpensAt) || !g.StartsAt.Equal(before.gate.StartsAt) || !g.EndsAt.Equal(before.gate.EndsAt) || !g.ClosesAt.Equal(before.gate.ClosesAt) || !current.schedule.EndsAt.Equal(before.schedule.EndsAt) {
			return ErrRoomTimingConflict
		}
		g.EndsAt, g.ClosesAt = current.schedule.EndsAt, expectedClose
		if s.now().Before(g.EndsAt) {
			g.EmptySince = nil
		}
		due := g.dueAt(s.now(), &s.cf)
		if s.cf.products[loc.Product].TurnExpiry != nil && current.room.Stage != nil && current.room.Stage.Turn != nil {
			due = earlierDue(due, current.room.Stage.Turn.EndsAt)
		}
		if current.queue.Exists() {
			q := current.queue.Data().(*SweepRecord)
			q.DueAt = earlierDue(q.DueAt, due)
			q.Due = dueKey(q.Product, q.DueAt, sweepID(loc, g.Epoch))
		} else {
			current.queue = sweepRecord(loc, g.Epoch, due)
		}
		writes := (&gateWrite{gate: g, rec: current.gateRecord}).records(loc, s.now())
		writes = append(writes, current.queue)
		if err := tx.SetMulti(ctx, writes); err != nil {
			return err
		}
		out = RoomTimingOutcome{Confirmed: true, Epoch: g.Epoch, EndsAt: g.EndsAt, ClosesAt: g.ClosesAt}
		return nil
	})
	if err != nil {
		return RoomTimingOutcome{}, err
	}
	return out, nil
}

func (s *Service) readTiming(ctx context.Context, tx dal.ReadTransaction, loc Location, expected time.Time) (timingSnapshot, error) {
	var z timingSnapshot
	b := s.cf.products[loc.Product]
	sched, err := b.Schedule.Schedule(ctx, readOnly{tx: tx}, c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	if err != nil {
		return z, err
	}
	if !validSchedule(sched, loc, b.Room) || sched.Cancelled || sched.EndsAt.Nanosecond() != 0 || !closesAt(sched).Equal(expected) || !sched.EndsAt.After(s.now()) {
		return z, ErrRoomTimingConflict
	}
	if err := p.ValidateExpiryAt(expected, s.now()); err != nil {
		return z, err
	}
	room := &RoomRecord{}
	rr := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rr}); err != nil {
		return z, err
	}
	if !rr.Exists() {
		return timingSnapshot{schedule: sched}, nil
	}
	key := dbo4meetingus.NewMeetingKey(loc.SpaceID, b.Meetings.ExtensionID(), loc.MeetingID).String()
	if room.Product != string(loc.Product) || room.SpaceID != string(loc.SpaceID) || room.MeetingID != loc.MeetingID || room.MeetingKey != key || room.CurrentEpoch < 1 || room.CurrentEpoch > MaxEpochs {
		return z, ErrInvalidRequest
	}
	g := &GateRecord{}
	gr := record.NewRecordWithData(EpochKey(loc, room.CurrentEpoch), g)
	queue := record.NewRecordWithData(SweepKey(loc, room.CurrentEpoch), &SweepRecord{})
	parked := record.NewRecordWithData(ParkedSweepKey(sweepID(loc, room.CurrentEpoch)), &SweepRecord{})
	if err := tx.GetMulti(ctx, []record.Record{gr, queue, parked}); err != nil {
		return z, err
	}
	if !gr.Exists() {
		return z, c.ErrNoRoom
	}
	if parked.Exists() {
		return z, ErrRoomTimingParked
	}
	if g.Epoch != room.CurrentEpoch || g.Product != room.Product || g.SpaceID != room.SpaceID || g.MeetingID != room.MeetingID || g.MeetingKey != key {
		return z, ErrInvalidRequest
	}
	mode, valid := p.ParseGroupRoomName(g.RoomName)
	if !valid || mode != s.cf.mode || g.Account != s.cf.account || g.Mode != string(s.cf.mode) {
		return z, errProvider
	}
	if g.State != GateOpen || !g.ClosesAt.After(s.now()) || g.Provider.State != ProviderReady || g.OccurrenceRevision != sched.OccurrenceRevision || !g.OpensAt.Equal(sched.OpensAt) || !g.StartsAt.Equal(sched.StartsAt) {
		return z, ErrRoomTimingConflict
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
	if queue.Exists() {
		q := queue.Data().(*SweepRecord)
		if q.Product != g.Product || q.SpaceID != g.SpaceID || q.MeetingID != g.MeetingID || q.Epoch != g.Epoch || q.DueAt.IsZero() || q.Due != dueKey(q.Product, q.DueAt, sweepID(loc, g.Epoch)) || q.ParkedAt != nil {
			return z, ErrInvalidRequest
		}
	}
	return timingSnapshot{room: room, gate: g, gateRecord: gr, queue: queue, schedule: sched}, nil
}
