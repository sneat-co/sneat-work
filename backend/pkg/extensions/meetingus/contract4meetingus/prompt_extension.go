// Copyright (c) 2026 Sneat.co
package contract4meetingus

import (
	"context"
	"github.com/dal-go/dalgo/dal"
)

// RoomStageReader reads through the product's transaction, without allocating a room.
// ErrNoRoom distinguishes an absent room from an existing room with nil stage.
type RoomStageReader interface {
	StageInTx(context.Context, dal.ReadSession, Subject) (*Stage, error)
}

// PromptExtension identifies one existing caller invitation. The product checks
// caller authority and consent before applying it; no deadline is client supplied.
type PromptExtension struct {
	Subject
	Rev                              int
	PromptID, UserID, QuestionID, By string
}

// RoomPromptExtender is separate from RoomStage to preserve existing implementers.
// A matching already-extended prompt is returned unchanged, even with stale Rev
// or an expired deadline. A first extension requires current Rev and now<=expiry.
// It adds exactly PromptTTL once and preserves OnAir and Turn. Product safety and
// its person mirror must be checked/updated in the same transaction.
type RoomPromptExtender interface {
	ExtendPromptInTx(context.Context, dal.ReadwriteTransaction, PromptExtension) (Stage, error)
}
