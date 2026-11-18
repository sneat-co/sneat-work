package room4meetingus

import (
	"context"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/strongo/logus"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

var _ c.RoomStage = (*Service)(nil)
var _ c.RoomStageTransactions = (*Service)(nil)
var _ c.RoomStagePreparer = (*Service)(nil)

// validStageChange checks the shape of ch (sheet C): valid ids, at most
// c.MaxOnAir distinct people on air, complete prompt and turn, and the turn's
// person on air.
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
	if tu := ch.Turn; tu != nil && (!allIDs(tu.UserID, tu.PromptID) || tu.EndsAt.IsZero() || !slices.Contains(ch.OnAir, tu.UserID)) {
		return false
	}
	return true
}

// stageTransition checks that ch follows from the stored stage prev at now:
//   - a promptID names one invitation: while it is the stored prompt it keeps
//     its person and question, and while the turn it started is stored it is
//     refused; otherwise nothing remembers it, so reuse is not refused (the
//     product must use a new promptID each time);
//   - a new prompt may replace an unexpired prompt for someone else: AskStage
//     step T8 enforces no-unexpired-prompt before calling;
//   - the running turn (same promptID) is carried unchanged;
//   - a new turn is the acceptance of the open, unexpired prompt for the same
//     person (T9): the prompt is cleared in that change, and the turn ends
//     after now and at most c.MaxTurn later (else ErrInvalidRequest).
func stageTransition(prev c.Stage, ch c.StageChange, now time.Time) error {
	if pr := ch.Prompt; pr != nil {
		if old := prev.Prompt; old != nil && old.PromptID == pr.PromptID && (old.UserID != pr.UserID || old.QuestionID != pr.QuestionID) {
			return c.ErrStageTransition
		}
		if prev.Turn != nil && prev.Turn.PromptID == pr.PromptID {
			return c.ErrStageTransition
		}
	}
	tu := ch.Turn
	if tu == nil {
		return nil
	}
	if old := prev.Turn; old != nil && old.PromptID == tu.PromptID {
		if old.UserID != tu.UserID || !old.EndsAt.Equal(tu.EndsAt) {
			return c.ErrStageTransition
		}
		return nil
	}
	if pr := prev.Prompt; pr == nil || pr.PromptID != tu.PromptID || pr.UserID != tu.UserID || now.After(pr.ExpiresAt) || ch.Prompt != nil {
		return c.ErrStageTransition
	}
	if !tu.EndsAt.After(now) || tu.EndsAt.After(now.Add(c.MaxTurn)) {
		return ErrInvalidRequest
	}
	return nil
}

func allIDs(ids ...string) bool {
	for _, id := range ids {
		if !idPattern.MatchString(id) {
			return false
		}
	}
	return true
}

// SetStageInTx prepares and applies the room stage in the caller's transaction.
func (s *Service) SetStageInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.StageChange) (c.Stage, error) {
	w, err := s.PrepareStageInTx(ctx, tx, ch)
	if err != nil {
		return c.Stage{}, err
	}
	return w.Stage, w.Apply(ctx)
}

// PrepareStageInTx reads and validates a whole-room stage change, then returns
// a write-only plan bound to tx. It does not notify observers before commit.
func (s *Service) PrepareStageInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.StageChange) (c.StageWrite, error) {
	return s.prepareStageInTx(ctx, tx, ch, true)
}

func (s *Service) prepareStageInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.StageChange, queue bool) (c.StageWrite, error) {
	loc := subjectLocation(ch.Subject)
	if err := s.bound(loc); err != nil {
		return c.StageWrite{}, err
	}
	if s.cf.products[loc.Product].Room == RoomPrivateConversation || !validStageChange(ch) {
		return c.StageWrite{}, ErrInvalidRequest
	}
	room := &RoomRecord{}
	rec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return c.StageWrite{}, err
	}
	if !rec.Exists() {
		return c.StageWrite{}, c.ErrNoRoom
	}
	var prev c.Stage
	if room.Stage != nil {
		prev = *room.Stage
	}
	if ch.Rev != prev.Rev {
		return c.StageWrite{}, c.ErrStageConflict
	}
	now := s.now()
	if err := stageTransition(prev, ch, now); err != nil {
		return c.StageWrite{}, err
	}
	st := c.Stage{OnAir: append([]string{}, ch.OnAir...), Rev: prev.Rev + 1, By: ch.By, At: now}
	if ch.Prompt != nil {
		pr := *ch.Prompt
		pr.ExpiresAt = now.Add(c.PromptTTL)
		pr.ExtendedAt = nil // clients cannot fabricate an extension on a new prompt
		if prev.Prompt != nil && prev.Prompt.PromptID == pr.PromptID {
			pr.ExpiresAt = prev.Prompt.ExpiresAt // the same prompt keeps its deadline
			pr.ExtendedAt = clonePromptTime(prev.Prompt.ExtendedAt)
		}
		st.Prompt = &pr
	}
	if ch.Turn != nil {
		tu := *ch.Turn
		tu.EndsAt = tu.EndsAt.UTC()
		st.Turn = &tu
	}
	room.Stage = &st
	// Keep the result detached from the room captured by the write closure.
	result := st
	result.OnAir = append([]string{}, st.OnAir...)
	if st.Prompt != nil {
		pr := *st.Prompt
		pr.ExtendedAt = clonePromptTime(st.Prompt.ExtendedAt)
		result.Prompt = &pr
	}
	if st.Turn != nil {
		tu := *st.Turn
		result.Turn = &tu
	}
	var queued record.Record
	if queue {
		var err error
		queued, err = s.prepareTurnQueue(ctx, tx, loc, room)
		if err != nil {
			return c.StageWrite{}, err
		}
	}
	return c.NewStageWrite(result, func(ctx context.Context) error {
		if err := tx.Update(ctx, rec.Key(), []update.Update{update.ByFieldName("stage", st)}); err != nil {
			return err
		}
		if queued != nil {
			return tx.Set(ctx, queued)
		}
		return nil
	}), nil
}

// SetStage implements c.RoomStage.
func (s *Service) SetStage(ctx context.Context, ch c.StageChange) (st c.Stage, err error) {
	err = s.rw(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		st, err = s.SetStageInTx(ctx, tx, ch)
		return err
	})
	if err == nil {
		s.notifyStageInvalidation(ctx, ch.Subject)
	}
	return st, err
}

func (s *Service) notifyStageInvalidation(ctx context.Context, sub c.Subject) {
	if s.cf.invalidate == nil {
		return
	}
	defer func() {
		if recover() != nil {
			logus.Warningf(ctx, "meetingus room: stage invalidation observer panicked")
		}
	}()
	s.cf.invalidate(ctx, sub)
}

// Stage implements c.RoomStage.
func (s *Service) Stage(ctx context.Context, sub c.Subject) (*c.Stage, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return nil, err
	}
	var out *c.Stage
	err := s.ro(ctx, func(ctx context.Context, tx dal.ReadTransaction) (err error) {
		out, err = readStage(ctx, tx, loc)
		return err
	})
	return out, err
}

func (s *Service) ReadStageInTx(ctx context.Context, tx dal.ReadSession, sub c.Subject) (*c.Stage, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return nil, err
	}
	return readStage(ctx, tx, loc)
}

func readStage(ctx context.Context, tx dal.ReadSession, loc Location) (*c.Stage, error) {
	room := &RoomRecord{}
	if err := tx.GetMulti(ctx, []record.Record{record.NewRecordWithData(RoomKey(loc), room)}); err != nil {
		return nil, err
	}
	return room.Stage, nil
}
