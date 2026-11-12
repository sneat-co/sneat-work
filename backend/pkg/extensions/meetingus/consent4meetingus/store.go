package consent4meetingus

import "context"

// StreamKey addresses one user's consent stream within a product's series.
type StreamKey struct {
	Product string
	Series  string
	User    UserID
}

// Store persists append-only consent streams. Implementations must make
// Append atomic and reject it with ErrSequenceConflict unless expectedSeq
// equals the stream's current last Seq (optimistic concurrency), and with
// ErrInvalidAppend or ErrSequenceGap for an empty or non-contiguous batch.
type Store interface {
	// Load returns the stream ordered by Seq (nil if none).
	Load(ctx context.Context, key StreamKey) ([]Event, error)
	// Append adds events whose Seq run expectedSeq+1, expectedSeq+2, ...
	Append(ctx context.Context, key StreamKey, expectedSeq int, events []Event) error
}

// Submit loads the stream, applies cmd and appends the result with the
// expected sequence. A replayed command appends nothing and returns the
// original event. A concurrent writer yields ErrSequenceConflict; the caller
// retries with a fresh load.
func Submit(ctx context.Context, s Store, key StreamKey, cmd Command) ([]Event, error) {
	if cmd.User != key.User {
		return nil, ErrUserMismatch
	}
	existing, err := s.Load(ctx, key)
	if err != nil {
		return nil, err
	}
	applied, err := Apply(existing, cmd)
	if err != nil {
		return nil, err
	}
	if Replayed(existing, applied) {
		return applied, nil
	}
	if err := s.Append(ctx, key, len(existing), applied); err != nil {
		return nil, err
	}
	return applied, nil
}
