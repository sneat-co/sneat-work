// Copyright (c) 2026 Sneat.co
package room4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
	"time"
)

var _ c.RoomStageReader = (*Service)(nil)
var _ c.RoomPromptExtender = (*Service)(nil)

func clonePromptTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}
func (s *Service) readStageRoom(ctx context.Context, tx dal.ReadSession, sub c.Subject) (*RoomRecord, record.Record, error) {
	loc := subjectLocation(sub)
	if err := s.bound(loc); err != nil {
		return nil, nil, err
	}
	if tx == nil || s.cf.products[loc.Product].Room == RoomPrivateConversation {
		return nil, nil, ErrInvalidRequest
	}
	room := new(RoomRecord)
	rec := record.NewRecordWithData(RoomKey(loc), room)
	if err := tx.GetMulti(ctx, []record.Record{rec}); err != nil {
		return nil, nil, err
	}
	if !rec.Exists() {
		return nil, nil, c.ErrNoRoom
	}
	return room, rec, nil
}
func (s *Service) StageInTx(ctx context.Context, tx dal.ReadSession, sub c.Subject) (*c.Stage, error) {
	room, _, err := s.readStageRoom(ctx, tx, sub)
	if err != nil {
		return nil, err
	}
	return room.Stage, nil
}
func (s *Service) ExtendPromptInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch c.PromptExtension) (c.Stage, error) {
	if ch.Rev < 0 || !allIDs(ch.PromptID, ch.UserID, ch.QuestionID, ch.By) || ch.By != ch.UserID {
		return c.Stage{}, ErrInvalidRequest
	}
	room, rec, err := s.readStageRoom(ctx, tx, ch.Subject)
	if err != nil {
		return c.Stage{}, err
	}
	if room.Stage == nil || room.Stage.Prompt == nil {
		return c.Stage{}, c.ErrStageTransition
	}
	st := room.Stage
	pr := st.Prompt
	if pr.PromptID != ch.PromptID || pr.UserID != ch.UserID || pr.QuestionID != ch.QuestionID {
		return c.Stage{}, c.ErrStageTransition
	}
	if pr.ExtendedAt != nil {
		return *st, nil
	}
	if st.Rev != ch.Rev {
		return c.Stage{}, c.ErrStageConflict
	}
	now := s.now()
	if now.After(pr.ExpiresAt) {
		return c.Stage{}, c.ErrStageTransition
	}
	// Preserve the pre-existing equality boundary of stageTransition: equality
	// is still live. The deadline grows from its stored value, never from now.
	pr.ExpiresAt = pr.ExpiresAt.Add(c.PromptTTL)
	pr.ExtendedAt = &now
	st.Rev++
	st.By = ch.By
	st.At = now
	return *st, tx.Update(ctx, rec.Key(), []update.Update{update.ByFieldName("stage", *st)})
}
