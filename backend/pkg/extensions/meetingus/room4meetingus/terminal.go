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

type TerminalRoomState string

const (
	TerminalNoAllocatedRoom    TerminalRoomState = "no_allocated_room"
	TerminalCleanupPending     TerminalRoomState = "cleanup_pending"
	TerminalCurrentEpochClosed TerminalRoomState = "current_epoch_closed"
)

// TerminalRoomOutcome concerns only the current epoch's provider-room lifecycle.
// Absence proves only that the owning Room record was absent, not fleet absence.
// Closed never claims historical epochs, streams or all participant disconnections
// are resolved. CleanupPending reports this invocation's product role-cleanup fact;
// no durable pending-role correlation is implied. NextDueAt schedules nothing.
type TerminalRoomOutcome struct {
	State                                           TerminalRoomState
	Epoch                                           int
	NextDueAt                                       time.Time
	ProviderFailed, AccountMismatch, CleanupPending bool
}

var ErrTerminalRoomConflict = errors.New("room is not canonically terminal or its epoch changed")

type terminalSnapshot struct {
	gate     *GateRecord
	revision string
}

// ReconcileTerminalRoom requires canonical cancellation; callers cannot supply
// an arbitrary close deadline. It performs one existing SweepRoom operation,
// then freshly verifies canonical cancellation and the same reciprocal epoch.
// Provider failures/ongoing cleanup are explicit pending outcomes; read errors
// and cancellation return zero outcome plus error, even if effects already ran.
// Local coordination and cross-replica late-provider-call gates remain external.
func (s *Service) ReconcileTerminalRoom(ctx context.Context, sub c.Subject) (TerminalRoomOutcome, error) {
	if err := ctx.Err(); err != nil {
		return TerminalRoomOutcome{}, err
	}
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return TerminalRoomOutcome{}, err
	}
	if s.cf.products[loc.Product].Room == RoomPrivateConversation {
		return TerminalRoomOutcome{}, ErrInvalidRequest
	}
	ctx, cancel := context.WithTimeout(ctx, s.cf.work)
	defer cancel()
	var before terminalSnapshot
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		before, err = s.readTerminalRoom(ctx, tx, loc)
		return err
	})
	if err != nil {
		return TerminalRoomOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return TerminalRoomOutcome{}, err
	}
	if before.gate == nil {
		return TerminalRoomOutcome{State: TerminalNoAllocatedRoom}, nil
	}
	swept, err := s.SweepRoom(ctx, loc)
	if err != nil {
		return TerminalRoomOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return TerminalRoomOutcome{}, err
	}
	var after terminalSnapshot
	err = s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		after, err = s.readTerminalRoom(ctx, tx, loc)
		return err
	})
	if err != nil {
		return TerminalRoomOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return TerminalRoomOutcome{}, err
	}
	if after.gate == nil || after.gate.Epoch != before.gate.Epoch || after.gate.RoomName != before.gate.RoomName || after.revision != before.revision || swept.Epoch != before.gate.Epoch {
		return TerminalRoomOutcome{}, ErrTerminalRoomConflict
	}
	out := TerminalRoomOutcome{State: TerminalCleanupPending, Epoch: swept.Epoch, NextDueAt: swept.NextDue, ProviderFailed: swept.Failed, AccountMismatch: swept.AccountMismatch, CleanupPending: swept.CleanupPending}
	if swept.State == GateClosed && after.gate.State == GateClosed && !swept.Failed && !swept.AccountMismatch && !swept.CleanupPending {
		out.State = TerminalCurrentEpochClosed
	}
	return out, nil
}

func (s *Service) readTerminalRoom(ctx context.Context, tx dal.ReadTransaction, loc Location) (terminalSnapshot, error) {
	var z terminalSnapshot
	b := s.cf.products[loc.Product]
	sched, err := b.Schedule.Schedule(ctx, readOnly{tx: tx}, c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID})
	if err != nil {
		return z, err
	}
	if !validSchedule(sched, loc, b.Room) || !sched.Cancelled {
		return z, ErrTerminalRoomConflict
	}
	r := &RoomRecord{}
	rr := record.NewRecordWithData(RoomKey(loc), r)
	if err := tx.GetMulti(ctx, []record.Record{rr}); err != nil {
		return z, err
	}
	if !rr.Exists() {
		return z, nil
	}
	key := dbo4meetingus.NewMeetingKey(loc.SpaceID, b.Meetings.ExtensionID(), loc.MeetingID).String()
	if r.Product != string(loc.Product) || r.SpaceID != string(loc.SpaceID) || r.MeetingID != loc.MeetingID || r.MeetingKey != key || r.CurrentEpoch < 1 || r.CurrentEpoch > MaxEpochs {
		return z, ErrInvalidRequest
	}
	g := &GateRecord{}
	gr := record.NewRecordWithData(EpochKey(loc, r.CurrentEpoch), g)
	if err := tx.GetMulti(ctx, []record.Record{gr}); err != nil {
		return z, err
	}
	if !gr.Exists() {
		return z, c.ErrNoRoom
	}
	if g.Epoch != r.CurrentEpoch || g.Product != r.Product || g.SpaceID != r.SpaceID || g.MeetingID != r.MeetingID || g.MeetingKey != key {
		return z, ErrInvalidRequest
	}
	mode, ok := p.ParseGroupRoomName(g.RoomName)
	if !ok || mode != s.cf.mode || g.Mode != string(s.cf.mode) || g.Account != s.cf.account {
		return z, errProvider
	}
	if g.State != GateOpen && g.State != GateClosing && g.State != GateClosed {
		return z, ErrInvalidRequest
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
	return terminalSnapshot{gate: g, revision: sched.OccurrenceRevision}, nil
}
