// Copyright (c) 2026 Sneat.co
package contract4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"sync"
)

// StageWrite is a stage change prepared in a caller transaction. Stage is a
// detached result snapshot; changing it does not change the pending write.
// A plan must be applied only within the transaction attempt that prepared it.
// Prepare at most one whole-room writer per attempt: independently prepared
// room writes must not overwrite each other's snapshots. For stage plus
// attendee changes with a shared sweep trigger use RoomStageAttendeePreparer;
// independently prepared queue-owning plans cannot be composed for one epoch.
type StageWrite struct {
	Stage Stage
	apply func(context.Context) error
}

// NewStageWrite constructs a plan for implementations and fakes. The callback
// must only write through its captured transaction, with no reads or side effects.
func NewStageWrite(stage Stage, apply func(context.Context) error) StageWrite {
	if apply == nil {
		return StageWrite{Stage: stage}
	}
	var once sync.Once
	var err error
	return StageWrite{Stage: stage, apply: func(ctx context.Context) error {
		once.Do(func() { err = apply(ctx) })
		return err
	}}
}

// Apply performs the prepared write after all transaction reads are complete.
// Apply writes at most once; copies of the plan share that result, including
// any error. Repeated calls never repeat a write. Changing ctx cannot select
// another transaction. Never retain a plan across
// transaction retries or apply it after another whole-room writer.
// It neither commits the transaction nor invokes stage invalidation. A zero
// plan writes nothing. The transaction owner arranges notification after commit.
func (w StageWrite) Apply(ctx context.Context) error {
	if w.apply == nil {
		return nil
	}
	return w.apply(ctx)
}

// RoomStagePreparer is additive so existing RoomStage implementations remain
// source compatible. Preparation uses the same validation, clock and revision
// policy as SetStageInTx but performs no writes. Apply is bound to tx.
type RoomStagePreparer interface {
	PrepareStageInTx(context.Context, dal.ReadwriteTransaction, StageChange) (StageWrite, error)
}

// HasApply reports whether a plan has a captured callback. This does not prove
// that an arbitrary callback writes; the implementation remains trusted. It lets
// consumers reject a zero/no-callback plan without changing zero-plan Apply.
func (w StageWrite) HasApply() bool { return w.apply != nil }
