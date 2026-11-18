package room4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"reflect"
	"slices"
	"time"
)

func earlierDue(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// prepareTurnQueue requests immediate work, not a future deadline. A stage and
// attendee mutation sharing a queue must use PrepareStageAndAttendeeChangesInTx;
// independently prepared queue-owning plans cannot be composed in one epoch.
// Each captured trigger is eligible by commit, rather than a future deadline.
// This preserves operational eligibility, not identical timestamps across plans.
// advance alone consumes triggers and computes future gate/turn deadlines.
// Nil consumers never enqueue otherwise unconsumed turns.
func (s *Service) prepareTurnQueue(ctx context.Context, tx dal.ReadwriteTransaction, loc Location, room *RoomRecord) (record.Record, error) {
	if s.cf.products[loc.Product].TurnExpiry == nil || room.Stage.Turn == nil {
		return nil, nil
	}
	if room.CurrentEpoch < 1 {
		return nil, ErrInvalidRequest
	}
	row := &SweepRecord{}
	rec := record.NewRecordWithData(SweepKey(loc, room.CurrentEpoch), row)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return nil, err
	}
	due := s.now()
	if rec.Exists() {
		if !row.DueAt.IsZero() && !due.Before(row.DueAt) {
			return nil, nil
		}
		// Preserve retry metadata; a new deadline does not claim successful cleanup.
		row.DueAt = due
		row.Due = dueKey(row.Product, due, sweepID(loc, room.CurrentEpoch))
		return rec, nil
	}
	return sweepRecord(loc, room.CurrentEpoch, due), nil
}

func cloneExpiryStage(st c.Stage) c.Stage {
	st.OnAir = slices.Clone(st.OnAir)
	if st.Prompt != nil {
		p := *st.Prompt
		p.ExtendedAt = clonePromptTime(p.ExtendedAt)
		st.Prompt = &p
	}
	if st.Turn != nil {
		t := *st.Turn
		st.Turn = &t
	}
	return st
}

// prepareDueTurn reads the current room even when its gate is closed/missing.
// An old epoch can never clean a replacement epoch's turn.
func (s *Service) prepareDueTurn(ctx context.Context, tx dal.ReadwriteTransaction, b ProductBinding, loc Location, epoch int, now time.Time) (due time.Time, plan c.TurnExpiryPlan, expired bool, err error) {
	if b.TurnExpiry == nil {
		return
	}
	room := &RoomRecord{}
	rec := record.NewRecordWithData(RoomKey(loc), room)
	if err = tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return
	}
	if !rec.Exists() || room.CurrentEpoch != epoch || room.Stage == nil || room.Stage.Turn == nil {
		return
	}
	old := cloneExpiryStage(*room.Stage)
	due = old.Turn.EndsAt
	if due.After(now) {
		return
	}
	plan, err = b.TurnExpiry.PrepareTurnExpiryInTx(ctx, tx, c.Subject{Product: loc.Product, SpaceID: loc.SpaceID, MeetingID: loc.MeetingID}, cloneExpiryStage(old), now)
	if err != nil {
		return
	}
	wantOnAir := slices.DeleteFunc(slices.Clone(old.OnAir), func(uid string) bool { return uid == old.Turn.UserID })
	after := plan.Write.Stage
	if !plan.Write.HasApply() || after.Rev != old.Rev+1 || after.Turn != nil || !reflect.DeepEqual(after.Prompt, old.Prompt) || !slices.Equal(after.OnAir, wantOnAir) || after.By != string(loc.Product) || after.At.IsZero() {
		err = ErrInvalidRequest
		return
	}
	return time.Time{}, plan, true, nil
}

// prepareSweepTrigger merges immediate lifecycle triggers with any earlier
// turn/lifecycle work. It preserves retry evidence until a successful sweep.
func (s *Service) prepareSweepTrigger(ctx context.Context, tx dal.ReadwriteTransaction, loc Location, epoch int, at time.Time) (record.Record, error) {
	if s.cf.products[loc.Product].TurnExpiry == nil {
		return sweepRecord(loc, epoch, at), nil
	}
	row := &SweepRecord{}
	rec := record.NewRecordWithData(SweepKey(loc, epoch), row)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return nil, err
	}
	if !rec.Exists() {
		return sweepRecord(loc, epoch, at), nil
	}
	row.DueAt = earlierDue(row.DueAt, at)
	row.Due = dueKey(row.Product, row.DueAt, sweepID(loc, epoch))
	return rec, nil
}
