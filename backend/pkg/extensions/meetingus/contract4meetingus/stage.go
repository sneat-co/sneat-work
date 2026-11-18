package contract4meetingus

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
)

// Stage bounds (AskStage storage sheet C, backstage
// docs/askstage/STORAGE_SHEETS.md, owner decisions 4 and 7, 2026-11-14).
const (
	// MaxOnAir is the most people on air at once (C1).
	MaxOnAir = 6
	// PromptTTL is how long a "come on air" prompt waits for an answer.
	PromptTTL = 30 * time.Second
	// MaxTurn bounds a caller's turn when it starts: its end must be after
	// the change time and at most MaxTurn later. A sanity window, not a
	// product setting (the show's callerSeconds is far shorter).
	MaxTurn = 4 * time.Hour
)

var (
	// ErrStageConflict: the stage changed since the caller read it (Rev).
	ErrStageConflict = errors.New("meetingus: stage changed since it was read")
	// ErrNoRoom: the meeting has no room record yet (nobody has entered).
	ErrNoRoom = errors.New("meetingus: no room for this meeting")
	// ErrStageTransition: the change does not follow from the stored stage
	// (a turn that is not the acceptance of the open prompt, a prompt id
	// reused for another person or question, a running turn moved).
	ErrStageTransition = errors.New("meetingus: stage change does not follow from the stored stage")
)

// Stage is the room's stage (sheet C "stage"): who is on air, the open
// "come on air" prompt and the caller's turn. Rev counts its changes; By and
// At name the last one. It is stored on the room record and written only by
// RoomStage, which CommittedMe never calls.
type Stage struct {
	OnAir  []string     `json:"onAir" firestore:"onAir"`
	Prompt *StagePrompt `json:"prompt,omitempty" firestore:"prompt,omitempty"`
	Turn   *StageTurn   `json:"turn,omitempty" firestore:"turn,omitempty"`
	Rev    int          `json:"rev" firestore:"rev"`
	By     string       `json:"by" firestore:"by"`
	At     time.Time    `json:"at" firestore:"at"`
}

// StagePrompt is the one open "come on air" prompt. ExpiresAt is set by the
// room (the change time plus PromptTTL) and kept while the same PromptID is
// sent again; an expired prompt is simply ignored by its readers.
type StagePrompt struct {
	PromptID   string    `json:"promptID" firestore:"promptID"`
	UserID     string    `json:"userID" firestore:"userID"`
	QuestionID string    `json:"questionID" firestore:"questionID"`
	ExpiresAt  time.Time `json:"expiresAt" firestore:"expiresAt"`
	// ExtendedAt is the server time of the one approved 30-second extension.
	ExtendedAt *time.Time `json:"extendedAt,omitempty" firestore:"extendedAt,omitempty"`
}

// StageTurn is the caller's turn on air, ending at EndsAt.
type StageTurn struct {
	UserID   string    `json:"userID" firestore:"userID"`
	PromptID string    `json:"promptID" firestore:"promptID"`
	EndsAt   time.Time `json:"endsAt" firestore:"endsAt"`
}

// StageChange replaces the room's stage as a whole. Rev is the stage
// revision the caller read (0 before the first change); a stage that moved
// on since is refused with ErrStageConflict and nothing is written. The
// prompt's ExpiresAt is ignored (the room sets it). Who may change the stage
// is the product's decision (sheet C3); the room checks the shape and the
// transition from the stored stage:
//   - Turn.UserID must be in OnAir, so taking the turn's person off air
//     (T10) clears the turn in the same change.
//   - A turn starts only as the acceptance of the open, unexpired prompt for
//     the same person and PromptID (T9); that change clears the prompt, and
//     EndsAt must be after the change time and at most MaxTurn later. The
//     running turn is then sent again unchanged until it is cleared.
//   - A PromptID names one invitation. Sent with another person or question
//     while it is the stored prompt, or sent at all while the turn it started
//     is stored, it is refused. Otherwise (after a "no", an expiry and clear,
//     a replacement, or once its turn is cleared) the room keeps no memory of
//     it and does not refuse it: the product must use a new PromptID for
//     every invitation, including a second try after expiry (sheet D25).
//   - A new prompt may replace an unexpired prompt for someone else at room
//     level; AskStage step T8 enforces no-unexpired-prompt before calling.
//
// A product combining this change with attendee removal can prepare both
// plans before either write and apply them in the same transaction.
type StageChange struct {
	Subject
	Rev    int
	By     string
	OnAir  []string
	Prompt *StagePrompt
	Turn   *StageTurn
}

// RoomStage is the product's port to the room's stage. Product commands
// call it; the provider is told who is on air by the product's own queue.
type RoomStage interface {
	// SetStageInTx applies ch through the caller's transaction, BEFORE any
	// write in tx (it reads the room record first), and returns the stored
	// stage. ErrNoRoom when nobody entered the room yet.
	SetStageInTx(ctx context.Context, tx dal.ReadwriteTransaction, ch StageChange) (Stage, error)
	// SetStage is SetStageInTx in its own transaction.
	SetStage(ctx context.Context, ch StageChange) (Stage, error)
	// Stage reads the room's stage: nil before the first change.
	Stage(ctx context.Context, s Subject) (*Stage, error)
}

// RoomStageTransactions supports stage reads and a single prepared stage change
// within the product's own transaction. Rebuild the plan on every retry.
type RoomStageTransactions interface {
	ReadStageInTx(context.Context, dal.ReadSession, Subject) (*Stage, error)
	PrepareStageInTx(context.Context, dal.ReadwriteTransaction, StageChange) (StageWrite, error)
}

// StageWrite contains the detached result and a write-only operation bound
// to the transaction that prepared it. Apply after all reads of that attempt.
type StageWrite struct {
	Stage Stage
	Apply func(context.Context) error
}
