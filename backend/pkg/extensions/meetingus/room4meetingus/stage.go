package room4meetingus

import (
	"context"
	"slices"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.RoomStage = (*Service)(nil)

// validStageChange checks the shape of ch (sheet C): valid ids, at most
// c.MaxOnAir distinct people on air, complete prompt and turn.
func validStageChange(ch c.StageChange) bool {
	if ch.Rev < 0 || !idPattern.MatchString(ch.By) || len(ch.OnAir) > c.MaxOnAir {
		return false
	}
	for i, id := range ch.OnAir {
		if !idPattern.MatchString(id) || slices.Contains(ch.OnAir[:i], id) {
			return false
		}
	}
	if pr := ch.Prompt; pr != nil && !allIDs(pr.PromptID, pr.UserID, pr.QuestionID) {
		return false
	}
	if tu := ch.Turn; tu != nil && (!allIDs(tu.UserID, tu.PromptID) || tu.EndsAt.IsZero()) {
		return false
	}
	return true
}

func allIDs(ids ...string) bool {
	for _, id := range ids {
		if !idPattern.MatchString(id) {
			return false
		}
	}
	return true
}

// SetStageInTx implements c.RoomStage. The room record is rewritten whole
// from its type, so every other field (and a CommittedMe room, which never
// has a stage) is stored exactly as it was.
func (s *Service) SetStageInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.StageChange) (c.Stage, error) {
	loc := subjectLocation(ch.Subject)
	if err := s.bound(loc); err != nil {
		return c.Stage{}, err
	}
	if !validStageChange(ch) {
		return c.Stage{}, ErrInvalidRequest
	}
	room := &RoomRecord{}
	rec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return c.Stage{}, err
	}
	if !rec.Exists() {
		return c.Stage{}, c.ErrNoRoom
	}
	var prev c.Stage
	if room.Stage != nil {
		prev = *room.Stage
	}
	if ch.Rev != prev.Rev {
		return c.Stage{}, c.ErrStageConflict
	}
	now := s.now()
	st := c.Stage{OnAir: append([]string{}, ch.OnAir...), Rev: prev.Rev + 1, By: ch.By, At: now}
	if ch.Prompt != nil {
		pr := *ch.Prompt
		pr.ExpiresAt = now.Add(c.PromptTTL)
		if prev.Prompt != nil && prev.Prompt.PromptID == pr.PromptID {
			pr.ExpiresAt = prev.Prompt.ExpiresAt // the same prompt keeps its deadline
		}
		st.Prompt = &pr
	}
	if ch.Turn != nil {
		tu := *ch.Turn
		tu.EndsAt = tu.EndsAt.UTC()
		st.Turn = &tu
	}
	room.Stage = &st
	return st, tx.Set(ctx, rec)
}

// SetStage implements c.RoomStage.
func (s *Service) SetStage(ctx context.Context, ch c.StageChange) (st c.Stage, err error) {
	err = s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st, err = s.SetStageInTx(ctx, tx, ch)
		return err
	})
	return st, err
}

// Stage implements c.RoomStage.
func (s *Service) Stage(ctx context.Context, sub c.Subject) (*c.Stage, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return nil, err
	}
	room := &RoomRecord{}
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return tx.GetMulti(ctx, []record.Record{record.NewRecordWithData(RoomKey(loc), room)})
	})
	return room.Stage, err
}
