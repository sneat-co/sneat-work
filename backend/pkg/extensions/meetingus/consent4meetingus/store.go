package consent4meetingus

import (
	"context"
	"errors"
	"fmt"
)

// MaxBlockingAttempts bounds Submit's retries of a blocking command on
// ErrSequenceConflict.
const MaxBlockingAttempts = 5

// StreamKey addresses one user's consent stream. It deliberately has no
// disclosure hash or version: all disclosures of a series share one stream,
// so an old consent can never be re-read as current. The plan path is
// spaces/{Space}/ext/meetingus/recordingConsents/{digest(Product,Series,User)}.
type StreamKey struct {
	Space   string
	Product string
	Series  string
	User    UserID
}

// ReadWriter is the access an implementation gives inside one transaction.
// A Firestore implementation satisfies it with a transaction handle.
//
// Contract:
//   - Every stream has a HEAD (its last Seq, 0 if empty) stored in a head
//     document that every Append writes in the SAME atomic operation as the
//     events.
//   - Head and Load are served inside the transaction, and the transaction
//     commits only if every stream it read (Head or Load) or appended to is
//     unchanged: a concurrent Append makes the commit fail with
//     ErrSequenceConflict.
//   - Append adds events whose Seq run expectedSeq+1, expectedSeq+2, ... and
//     fails with ErrSequenceConflict unless expectedSeq equals the head, with
//     ErrInvalidAppend for an empty batch, a negative expectedSeq or a second
//     Append to the same stream in one transaction, and with ErrSequenceGap
//     for a non-contiguous batch.
//   - Every read comes before every write (Firestore's rule): a Head or Load
//     after any Append in the transaction fails with ErrReadAfterWrite. An
//     Append to a stream not read yet in the transaction reads its head
//     first, so it too fails with ErrReadAfterWrite after another Append.
//   - Every instant is stored and returned in UTC at microsecond precision
//     (Normalize): Load returns exactly what Apply built.
type ReadWriter interface {
	Head(ctx context.Context, key StreamKey) (int, error)
	Load(ctx context.Context, key StreamKey) ([]Event, error)
	Append(ctx context.Context, key StreamKey, expectedSeq int, events []Event) error
}

// Store runs functions in transactions.
//
// RECORDING INTERLOCK: the recording gate (start/continue command) MUST read
// the stream (Head and Load, see LoadStreams) of EVERY member of the safety
// set inside the same transaction that writes the recording command (the
// room gate document). A withdrawal that appends to any of those streams
// then conflicts with that transaction, so recording can never start on the
// strength of a consent that was withdrawn concurrently.
type Store interface {
	// RunTx runs fn atomically. It returns fn's error, or ErrSequenceConflict
	// if a stream fn read or wrote changed before commit. It does not retry.
	RunTx(ctx context.Context, fn func(ctx context.Context, rw ReadWriter) error) error
}

// LoadStreams reads the stream head and events of each user (the gate's
// read side). Call it inside the transaction that writes the recording
// command, then pass the result to MayRecord.
func LoadStreams(ctx context.Context, rw ReadWriter, base StreamKey, users []UserID) (map[UserID][]Event, error) {
	out := make(map[UserID][]Event, len(users))
	for _, u := range users {
		k := base
		k.User = u
		if _, err := rw.Head(ctx, k); err != nil {
			return nil, err
		}
		evs, err := rw.Load(ctx, k)
		if err != nil {
			return nil, err
		}
		out[u] = evs
	}
	return out, nil
}

// Submit applies cmd to the user's stream in a transaction. A replayed
// command appends nothing and returns the original event. For a non-blocking
// command a concurrent writer gives ErrSequenceConflict (the caller retries
// with fresh state).
//
// A blocking command (withdrawal or "no") is retried up to
// MaxBlockingAttempts times on ErrSequenceConflict. If it is still not
// persisted, or fails for any reason, Submit returns an error wrapping
// ErrBlockingNotPersisted: the caller MUST then treat the person's consent
// state as UNKNOWN: stop any recording and forbid starting one until the
// command is persisted.
func Submit(ctx context.Context, s Store, key StreamKey, cmd Command) ([]Event, error) {
	blocking := cmd.Blocking()
	fail := func(err error) ([]Event, error) {
		if blocking {
			return nil, fmt.Errorf("%w: %w", ErrBlockingNotPersisted, err)
		}
		return nil, err
	}
	if cmd.User != key.User {
		return fail(ErrUserMismatch)
	}
	attempts := 1
	if blocking {
		attempts = MaxBlockingAttempts
	}
	var err error
	for i := 0; i < attempts; i++ {
		var applied []Event
		err = s.RunTx(ctx, func(ctx context.Context, rw ReadWriter) error {
			existing, err := rw.Load(ctx, key)
			if err != nil {
				return err
			}
			if applied, err = Apply(existing, cmd); err != nil {
				return err
			}
			if Replayed(existing, applied) {
				return nil
			}
			return rw.Append(ctx, key, len(existing), applied)
		})
		if err == nil {
			return applied, nil
		}
		if !errors.Is(err, ErrSequenceConflict) {
			break
		}
	}
	return fail(err)
}
