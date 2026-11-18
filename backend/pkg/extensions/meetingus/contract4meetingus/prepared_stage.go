// Copyright (c) 2026 Sneat.co
package contract4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"sync"
)

// NewStageWrite constructs a plan for implementations and fakes. The callback
// must only write through its captured transaction, with no reads or side effects.
func NewStageWrite(stage Stage, apply func(context.Context) error) StageWrite {
	if apply == nil {
		return StageWrite{Stage: stage}
	}
	var once sync.Once
	var err error
	return StageWrite{Stage: stage, Apply: func(ctx context.Context) error {
		once.Do(func() { err = apply(ctx) })
		return err
	}}
}

func (w StageWrite) HasApply() bool { return w.Apply != nil }

// RoomStagePreparer is additive so existing RoomStage implementations remain
// source compatible. Preparation uses the same validation, clock and revision
// policy as SetStageInTx but performs no writes. Apply is bound to tx.
type RoomStagePreparer interface {
	PrepareStageInTx(context.Context, dal.ReadwriteTransaction, StageChange) (StageWrite, error)
}
