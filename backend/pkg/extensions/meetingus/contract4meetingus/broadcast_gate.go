package contract4meetingus

import (
	"context"
	"errors"

	"github.com/dal-go/dalgo/dal"
)

// ErrBroadcastGateDenied means the existing epoch has no eligible, unambiguous
// participant mapping for this user, or the user was ejected or revoked.
var ErrBroadcastGateDenied = errors.New("meetingus: broadcast gate denied")

// BroadcastGateState is existing room admission evidence, not host authority,
// broadcast consent or provider presence. The product must compare ContactID to
// its current canonical authority in the same transaction before using it.
type BroadcastGateState struct {
	Epoch     int
	ContactID string
}

// RoomBroadcastGateReader checks existing native room eligibility in the caller's
// transaction. It neither writes storage nor allocates a room, issues a token or
// calls a provider. Current product authority, lifecycle and consent remain the
// caller's responsibility. No alias or provider room identifier is exposed.
type RoomBroadcastGateReader interface {
	BroadcastGateInTx(context.Context, dal.ReadTransaction, Subject, string) (BroadcastGateState, error)
}
