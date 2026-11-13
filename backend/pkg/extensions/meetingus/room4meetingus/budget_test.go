package room4meetingus

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"

	c "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/contract4meetingus"
)

// retryDB runs every read-write transaction body twice: the first attempt is
// rolled back (as a Firestore contention retry would be) and the second commits.
type retryDB struct {
	*recDB
	attempts atomic.Int32
}

var errRetryAttempt = errors.New("simulated contention retry")

func (d *retryDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, o ...dal.TransactionOption) error {
	err := d.recDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		d.attempts.Add(1)
		if err := f(ctx, tx); err != nil {
			return err
		}
		return errRetryAttempt
	}, o...)
	if !errors.Is(err, errRetryAttempt) {
		return err
	}
	return d.recDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		d.attempts.Add(1)
		return f(ctx, tx)
	}, o...)
}

// countingLimiter allows everything and counts per-room charges.
type countingLimiter struct {
	room   atomic.Int32
	spent  bool
	waited time.Duration
}

func (*countingLimiter) AllowUser(context.Context, Op, string) (bool, time.Duration) { return true, 0 }
func (l *countingLimiter) AllowRoom(context.Context, Op, Location) (bool, time.Duration) {
	l.room.Add(1)
	return !l.spent, l.waited
}

// Carry-over (a): the per-room budget is charged ONCE per request, even when
// tx1 (where it is consulted) is retried by the database.
func TestRoomBudgetChargedOncePerRequestAcrossTx1Retries(t *testing.T) {
	for _, spent := range []bool{false, true} {
		lim := &countingLimiter{spent: spent, waited: 7 * time.Second}
		e := newEnv(t, WithRateLimiter(lim))
		db := &retryDB{recDB: e.db}
		e.ctx = facade.WithSneatDB(context.Background(), db)
		r := e.enter("u1", 1)
		if lim.room.Load() != 1 || db.attempts.Load() < 4 {
			t.Fatalf("spent=%v: room charges %d, tx attempts %d", spent, lim.room.Load(), db.attempts.Load())
		}
		switch {
		case !spent && r.Outcome != OutcomeAdmitted:
			t.Fatalf("%+v", r)
		case spent && (r.Reason != c.ReasonRateLimited || r.Class != c.ClassRetry || r.RetryAfter != 7*time.Second ||
			e.attempt("u1", 1).State != AttemptRefusedRetry || !e.attempt("u1", 1).ReviewExcluded):
			t.Fatalf("%+v", r)
		}
	}
}

// Carry-over (b): rate_limited is a retry-class refusal, distinct from
// room_busy (gate full, a service refusal that does count toward review).
func TestRateLimitedIsNotRoomBusy(t *testing.T) {
	if c.ReasonRateLimited.Class() != c.ClassRetry || c.ReasonRoomBusy.Class() != c.ClassService ||
		attemptStateFor(c.ReasonRateLimited) != AttemptRefusedRetry || attemptStateFor(c.ReasonRoomBusy) != AttemptRefusedService {
		t.Fatal("classes")
	}
}
